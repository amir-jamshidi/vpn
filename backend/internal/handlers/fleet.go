package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	PinnedAtlasVersion  = "2.1.0-atlas"
	PinnedAgentVersion  = "2.1.0-atlas"
	PinnedHelperVersion = "2.1.0-atlas"
	PinnedXrayVersion   = "25.3.6"
)

func hashEnrollmentToken(raw string) string {
	sum := sha256.Sum256([]byte("atlas-fleet-grant-v1:" + strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func (h *Handler) ListFleetGrants(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, expected_host, role, region, node_name, expires_at, used_at, revoked_at, enrolled_node_id, created_at
		FROM fleet_enrollment_grants
		ORDER BY created_at DESC LIMIT 50
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	grants := []models.FleetEnrollmentGrant{}
	for rows.Next() {
		var g models.FleetEnrollmentGrant
		if rows.Scan(&g.ID, &g.ExpectedHost, &g.Role, &g.Region, &g.NodeName,
			&g.ExpiresAt, &g.UsedAt, &g.RevokedAt, &g.EnrolledNodeID, &g.CreatedAt) == nil {
			grants = append(grants, g)
		}
	}
	writeJSON(w, http.StatusOK, grants)
}

// CreateFleetGrant issues a short-lived single-use enrollment grant bound to expected host & role
// and returns the raw token once. Only its hash is stored.
func (h *Handler) CreateFleetGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExpectedHost string `json:"expected_host"`
		Role         string `json:"role"`
		Region       string `json:"region"`
		NodeName     string `json:"node_name"`
		TTLMinutes   int    `json:"ttl_minutes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ExpectedHost) == "" || strings.TrimSpace(req.NodeName) == "" ||
		(req.Role != "iran_edge" && req.Role != "foreign_exit") {
		writeError(w, http.StatusBadRequest, "expected_host, node_name, and valid role (iran_edge | foreign_exit) are required")
		return
	}
	expected := net.ParseIP(strings.TrimSpace(req.ExpectedHost))
	if expected == nil || !expected.IsGlobalUnicast() {
		writeError(w, http.StatusBadRequest, "expected_host must be a unicast IP address")
		return
	}
	req.ExpectedHost = expected.String()
	if req.TTLMinutes <= 0 || req.TTLMinutes > 60 {
		req.TTLMinutes = 15
	}

	rawTok, err := auth.GenerateSecureToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "token generation failed")
		return
	}
	tokHash := hashEnrollmentToken(rawTok)
	expiresAt := time.Now().UTC().Add(time.Duration(req.TTLMinutes) * time.Minute)

	var adminID *uuid.UUID
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.AdminID != uuid.Nil {
		id := claims.AdminID
		adminID = &id
	}

	var id uuid.UUID
	err = h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO fleet_enrollment_grants (token_hash, expected_host, role, region, node_name, expires_at, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id
	`, tokHash, strings.TrimSpace(req.ExpectedHost), req.Role, strings.TrimSpace(req.Region),
		strings.TrimSpace(req.NodeName), expiresAt, adminID).Scan(&id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "fleet_grant_created", "fleet_grant", id.String(), map[string]any{
		"expected_host": req.ExpectedHost,
		"role":          req.Role,
		"node_name":     req.NodeName,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"grant_id":         id,
		"enrollment_token": rawTok, // Shown ONCE; stored only as SHA-256 hash
		"expected_host":    req.ExpectedHost,
		"role":             req.Role,
		"expires_at":       expiresAt,
		"pinned_versions": map[string]string{
			"agent":  PinnedAgentVersion,
			"helper": PinnedHelperVersion,
			"xray":   PinnedXrayVersion,
		},
	})
}

func (h *Handler) RevokeFleetGrant(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid grant id")
		return
	}
	_, err = h.DB.Pool.Exec(r.Context(), `UPDATE fleet_enrollment_grants SET revoked_at = NOW() WHERE id = $1 AND used_at IS NULL`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "fleet_grant_revoked", "fleet_grant", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// RedeemFleetEnrollment redeems a single-use enrollment grant bound to expected_host and role,
// recording the node's local host_fingerprint and issuing a dedicated agent token.
func (h *Handler) RedeemFleetEnrollment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token           string                   `json:"token"`
		PublicIP        string                   `json:"public_ip"`
		HostFingerprint string                   `json:"host_fingerprint"`
		AgentPort       int                      `json:"agent_port"`
		Capabilities    models.AgentCapabilities `json:"capabilities"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Token) == "" || strings.TrimSpace(req.PublicIP) == "" || strings.TrimSpace(req.HostFingerprint) == "" {
		writeError(w, http.StatusBadRequest, "token, public_ip, and host_fingerprint are required")
		return
	}
	ip := net.ParseIP(strings.TrimSpace(req.PublicIP))
	if ip == nil || !ip.IsGlobalUnicast() || req.AgentPort < 0 || req.AgentPort > 65535 {
		writeError(w, http.StatusBadRequest, "invalid agent IP or port")
		return
	}
	req.PublicIP = ip.String()
	if req.AgentPort == 0 {
		req.AgentPort = 8443
	}

	tokHash := hashEnrollmentToken(req.Token)
	var nodeID uuid.UUID
	var agentToken string

	err := pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var grantID uuid.UUID
		var expectedHost, role, region, nodeName string
		var expiresAt time.Time
		var usedAt, revokedAt *time.Time

		err := tx.QueryRow(r.Context(), `
			SELECT id, expected_host, role, region, node_name, expires_at, used_at, revoked_at
			FROM fleet_enrollment_grants WHERE token_hash = $1 FOR UPDATE
		`, tokHash).Scan(&grantID, &expectedHost, &role, &region, &nodeName, &expiresAt, &usedAt, &revokedAt)
		if err != nil {
			return fmt.Errorf("invalid enrollment grant")
		}
		if usedAt != nil || revokedAt != nil || time.Now().UTC().After(expiresAt) {
			return fmt.Errorf("enrollment grant expired, revoked, or already used")
		}
		if !strings.EqualFold(strings.TrimSpace(expectedHost), strings.TrimSpace(req.PublicIP)) {
			return fmt.Errorf("host mismatch: grant bound to %s", expectedHost)
		}

		tok, err := auth.GenerateSecureToken(24)
		if err != nil {
			return err
		}
		agentToken = tok

		keys, err := xray.GenerateRealityKeys()
		if err != nil {
			return err
		}
		rc := models.RealityConfig{
			PrivateKey: keys.PrivateKey, PublicKey: keys.PublicKey, ShortID: keys.ShortID,
			SNI: "www.microsoft.com", Dest: "www.microsoft.com:443", Fingerprint: "chrome", Flow: "xtls-rprx-vision",
		}
		bridgeSecret := ""
		if role == "foreign_exit" {
			bs, err := auth.GenerateSecureToken(32)
			if err != nil {
				return err
			}
			bridgeSecret = bs
			rc.BridgeUUID = bs
		}
		cfgJSON, _ := json.Marshal(rc)
		capsJSON, _ := json.Marshal(req.Capabilities)

		err = tx.QueryRow(r.Context(), `
			INSERT INTO nodes (
				name, role, region, public_ip, listen_bind_ip, agent_port, agent_token, bridge_secret,
				xray_port, protocol, protocol_config, traffic_multiplier,
				agent_version, xray_version, capabilities_json, host_fingerprint
			) VALUES ($1,$2,$3,$4,'0.0.0.0',$5,$6,$7,443,'vless_reality',$8,1.0,$9,$10,$11,$12)
			RETURNING id
		`, nodeName, role, region, req.PublicIP, req.AgentPort, agentToken, bridgeSecret,
			cfgJSON, req.Capabilities.AgentVersion, req.Capabilities.XrayVersion, capsJSON, req.HostFingerprint).Scan(&nodeID)
		if err != nil {
			return err
		}

		_, err = tx.Exec(r.Context(), `
			UPDATE fleet_enrollment_grants SET used_at = NOW(), enrolled_node_id = $2 WHERE id = $1
		`, grantID, nodeID)
		return err
	})
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"node_id":     nodeID,
		"agent_token": agentToken,
		"status":      "enrolled",
	})
}

func (h *Handler) ListFleetJobs(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, node_id, grant_id, kind, current_step, steps_json, target_version, previous_version,
		       manifest_digest, proposed_address, dry_run, status, last_error, created_at, updated_at
		FROM fleet_install_jobs ORDER BY created_at DESC LIMIT 50
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	jobs := []models.FleetInstallJob{}
	for rows.Next() {
		var j models.FleetInstallJob
		if rows.Scan(&j.ID, &j.NodeID, &j.GrantID, &j.Kind, &j.CurrentStep, &j.StepsJSON,
			&j.TargetVersion, &j.PreviousVersion, &j.ManifestDigest, &j.ProposedAddress,
			&j.DryRun, &j.Status, &j.LastError, &j.CreatedAt, &j.UpdatedAt) == nil {
			jobs = append(jobs, j)
		}
	}
	writeJSON(w, http.StatusOK, jobs)
}

// CreateFleetJob creates a resumable, step-tracked fleet job (install, update, readdress, uninstall).
// For address changes ("readdress"), verifies the existing node's host_fingerprint at the proposed address
// before mutating links or retiring the old IP.
func (h *Handler) CreateFleetJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeID          *uuid.UUID `json:"node_id,omitempty"`
		Kind            string     `json:"kind"` // install | update | readdress | uninstall
		TargetVersion   string     `json:"target_version,omitempty"`
		ManifestDigest  string     `json:"manifest_digest,omitempty"`
		ProposedAddress string     `json:"proposed_address,omitempty"`
		DryRun          bool       `json:"dry_run"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch req.Kind {
	case "install", "update", "readdress", "uninstall":
	default:
		writeError(w, http.StatusBadRequest, "kind must be install, update, readdress, or uninstall")
		return
	}

	var prevVersion string
	var steps []map[string]any
	status := "pending"
	lastErr := ""

	switch req.Kind {
	case "install":
		if req.TargetVersion == "" {
			req.TargetVersion = PinnedAgentVersion
		}
		steps = []map[string]any{
			{"id": "inventory", "status": "pending"},
			{"id": "prerequisites", "status": "pending"},
			{"id": "artifact_fetch", "status": "pending"},
			{"id": "digest_verify", "status": "pending"},
			{"id": "install", "status": "pending"},
			{"id": "enroll", "status": "pending"},
			{"id": "health_check", "status": "pending"},
			{"id": "benchmark", "status": "pending"},
		}
	case "update":
		if req.NodeID == nil {
			writeError(w, http.StatusBadRequest, "node_id is required for update")
			return
		}
		if strings.TrimSpace(req.ManifestDigest) == "" {
			writeError(w, http.StatusBadRequest, "signed manifest_digest (sha256:...) is required for canary updates")
			return
		}
		if n, err := h.VPN.GetNodeByID(r.Context(), *req.NodeID); err == nil {
			prevVersion = n.AgentVersion
		}
		if req.TargetVersion == "" {
			req.TargetVersion = PinnedAgentVersion
		}
		steps = []map[string]any{
			{"id": "verify_manifest_signature", "status": "pending"},
			{"id": "snapshot_previous_release", "status": "pending"},
			{"id": "stage_canary_binary", "status": "pending"},
			{"id": "health_gate_probe", "status": "pending"},
			{"id": "finalize_or_rollback", "status": "pending"},
		}
	case "readdress":
		if req.NodeID == nil || strings.TrimSpace(req.ProposedAddress) == "" {
			writeError(w, http.StatusBadRequest, "node_id and proposed_address are required for readdress")
			return
		}
		node, err := h.VPN.GetNodeByID(r.Context(), *req.NodeID)
		if err != nil {
			writeError(w, http.StatusNotFound, "node not found")
			return
		}
		ip := net.ParseIP(strings.TrimSpace(req.ProposedAddress))
		if ip == nil || !ip.IsGlobalUnicast() {
			writeError(w, http.StatusBadRequest, "a unicast IP address is required")
			return
		}
		req.ProposedAddress = ip.String()
		identityStatus := "done"
		if err := h.VPN.Agent.VerifyReaddress(r.Context(), node, req.ProposedAddress); err != nil {
			if !req.DryRun {
				writeError(w, http.StatusConflict, "cannot verify node identity at proposed address: "+err.Error())
				return
			}
			lastErr = "dry-run warning: " + err.Error()
			identityStatus = "failed"
		}
		steps = []map[string]any{
			{"id": "verify_host_identity", "status": identityStatus},
			{"id": "stage_replacement_sans", "status": "pending"},
			{"id": "stage_firewall_rules", "status": "pending"},
			{"id": "rebuild_affected_links", "status": "pending"},
			{"id": "verify_egress", "status": "pending"},
			{"id": "retire_old_address", "status": "pending"},
		}
	case "uninstall":
		if req.NodeID == nil {
			writeError(w, http.StatusBadRequest, "node_id is required for uninstall")
			return
		}
		steps = []map[string]any{
			{"id": "drain_links", "status": "pending"},
			{"id": "revoke_node_certs", "status": "pending"},
			{"id": "scoped_uninstall", "status": "pending"},
		}
	}

	if req.DryRun {
		status = "completed"
	}
	stepsJSON, _ := json.Marshal(steps)
	var adminID *uuid.UUID
	if claims := auth.GetClaims(r.Context()); claims != nil && claims.AdminID != uuid.Nil {
		id := claims.AdminID
		adminID = &id
	}

	var id uuid.UUID
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO fleet_install_jobs (
			node_id, kind, current_step, steps_json, target_version, previous_version,
			manifest_digest, proposed_address, dry_run, status, last_error, created_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id
	`, req.NodeID, req.Kind, steps[0]["id"], stepsJSON, req.TargetVersion, prevVersion,
		req.ManifestDigest, req.ProposedAddress, req.DryRun, status, lastErr, adminID).Scan(&id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "fleet_job_"+req.Kind, "fleet_job", id.String(), map[string]any{
		"dry_run":          req.DryRun,
		"target_version":   req.TargetVersion,
		"proposed_address": req.ProposedAddress,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":               id,
		"kind":             req.Kind,
		"dry_run":          req.DryRun,
		"status":           status,
		"steps":            steps,
		"previous_version": prevVersion,
	})
}

func (h *Handler) CancelFleetJob(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid job id")
		return
	}
	_, err = h.DB.Pool.Exec(r.Context(), `
		UPDATE fleet_install_jobs SET status = 'cancelled', updated_at = NOW()
		WHERE id = $1 AND status IN ('pending', 'running')
	`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "fleet_job_cancelled", "fleet_job", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (h *Handler) ListBenchmarks(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, source_node_id, target_node_id, link_id, kind, direction, transport, region,
		       auth_ms, ttfb_ms, upload_mbps, download_mbps, loss_percent, cpu_percent, mem_mb,
		       sample_count, status, error_message, details_json, created_at
		FROM path_benchmarks ORDER BY created_at DESC LIMIT 50
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []models.PathBenchmark{}
	for rows.Next() {
		var b models.PathBenchmark
		if rows.Scan(&b.ID, &b.SourceNodeID, &b.TargetNodeID, &b.LinkID, &b.Kind, &b.Direction, &b.Transport,
			&b.Region, &b.AuthMs, &b.TTFBMs, &b.UploadMbps, &b.DownloadMbps, &b.LossPercent, &b.CPUPercent,
			&b.MemMB, &b.SampleCount, &b.Status, &b.ErrorMessage, &b.DetailsJSON, &b.CreatedAt) == nil {
			out = append(out, b)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) RunNodeBenchmark(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceNodeID uuid.UUID  `json:"source_node_id"`
		TargetNodeID *uuid.UUID `json:"target_node_id,omitempty"`
		LinkID       *uuid.UUID `json:"link_id,omitempty"`
		Kind         string     `json:"kind"` // "host" | "path"
		Direction    string     `json:"direction,omitempty"`
		Transport    string     `json:"transport,omitempty"`
		Samples      int        `json:"samples,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.SourceNodeID == uuid.Nil || (req.Kind != "host" && req.Kind != "path") {
		writeError(w, http.StatusBadRequest, "source_node_id and kind (host | path) are required")
		return
	}
	if req.Samples <= 0 || req.Samples > 5 {
		req.Samples = 3
	}

	srcNode, err := h.VPN.GetNodeByID(r.Context(), req.SourceNodeID)
	if err != nil {
		writeError(w, http.StatusNotFound, "source node not found")
		return
	}

	var res map[string]any
	var runErr error
	region := srcNode.Region
	if req.Kind == "host" {
		res, runErr = h.VPN.Agent.RunHostBenchmark(r.Context(), srcNode)
	} else {
		if req.TargetNodeID == nil {
			writeError(w, http.StatusBadRequest, "target_node_id is required for path benchmark")
			return
		}
		targetNode, terr := h.VPN.GetNodeByID(r.Context(), *req.TargetNodeID)
		if terr != nil {
			writeError(w, http.StatusNotFound, "target node not found")
			return
		}
		region = targetNode.Region
		targetAddr := fmt.Sprintf("%s:%d", targetNode.PublicIP, targetNode.AgentPort)
		res, runErr = h.VPN.Agent.RunPathBenchmark(r.Context(), srcNode, targetAddr, req.Samples)
	}

	status := "completed"
	errMsg := ""
	var authMs, ttfbMs int
	var lossPct, cpuPct, memMB float64
	if runErr != nil {
		status = "failed"
		errMsg = runErr.Error()
	} else if res != nil {
		if v, ok := res["auth_ms"].(float64); ok {
			authMs = int(v)
		}
		if v, ok := res["ttfb_ms"].(float64); ok {
			ttfbMs = int(v)
		}
		if v, ok := res["loss_percent"].(float64); ok {
			lossPct = v
		}
		if v, ok := res["cpu_percent"].(float64); ok {
			cpuPct = v
		}
		if v, ok := res["mem_mb"].(float64); ok {
			memMB = v
		}
	}
	detailsJSON, _ := json.Marshal(res)

	var id uuid.UUID
	_ = h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO path_benchmarks (
			source_node_id, target_node_id, link_id, kind, direction, transport, region,
			auth_ms, ttfb_ms, loss_percent, cpu_percent, mem_mb, sample_count, status, error_message, details_json
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		RETURNING id
	`, req.SourceNodeID, req.TargetNodeID, req.LinkID, req.Kind, req.Direction, req.Transport, region,
		authMs, ttfbMs, lossPct, cpuPct, memMB, req.Samples, status, errMsg, detailsJSON).Scan(&id)

	if req.Kind == "host" && status == "completed" {
		_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE nodes SET last_benchmark_json = $1 WHERE id = $2`, detailsJSON, req.SourceNodeID)
	}
	h.RecordAudit(r.Context(), "benchmark_"+req.Kind, "node", req.SourceNodeID.String(), map[string]any{"status": status})
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "kind": req.Kind, "status": status, "error": errMsg, "result": res,
	})
}

func (h *Handler) CheckReleases(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"atlas_control_plane": PinnedAtlasVersion,
		"agent":               PinnedAgentVersion,
		"kernel_helper":       PinnedHelperVersion,
		"xray_core":           PinnedXrayVersion,
		"transports":          services.TransportRegistry,
	})
}
