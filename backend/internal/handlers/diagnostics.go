package handlers

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/atlasvpn/backend/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type DiagnosticFinding struct {
	ID         string `json:"id"`
	Category   string `json:"category"` // version_drift | creds | cert_expiry | listener | budget | lease | kernel | stuck_job
	Severity   string `json:"severity"` // info | warning | critical
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	TargetName string `json:"target_name"`
	Summary    string `json:"summary"`
	Repairable bool   `json:"repairable"`
	RepairKind string `json:"repair_kind,omitempty"`
}

// GetDiagnosticsReport produces a read-only fleet and tunnel health report covering version drift,
// expiring certs, failed sync/tunnel jobs, exhausted budgets, lease state, and degraded redundancy.
func (h *Handler) GetDiagnosticsReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	findings := []DiagnosticFinding{}

	nodes, _ := h.VPN.ListNodes(ctx, false)
	for _, n := range nodes {
		if n.IsKilled {
			findings = append(findings, DiagnosticFinding{
				ID: "killed:" + n.ID.String(), Category: "lease", Severity: "warning",
				TargetType: "node", TargetID: n.ID.String(), TargetName: n.Name,
				Summary: "سرور در وضعیت خاموشی اضطراری (Kill Switch) قرار دارد — تعمیر خودکار روی سرور متوقف‌شده اعمال نمی‌شود.",
			})
			continue
		}
		if n.Status == "offline" {
			findings = append(findings, DiagnosticFinding{
				ID: "offline:" + n.ID.String(), Category: "listener", Severity: "critical",
				TargetType: "node", TargetID: n.ID.String(), TargetName: n.Name,
				Summary: "سرور از دسترس خارج است یا ارتباط mTLS کنترل‌پلین برقرار نیست.",
			})
		}
		if n.AgentVersion != "" && n.AgentVersion != PinnedAgentVersion {
			findings = append(findings, DiagnosticFinding{
				ID: "drift:" + n.ID.String(), Category: "version_drift", Severity: "warning",
				TargetType: "node", TargetID: n.ID.String(), TargetName: n.Name,
				Summary: fmt.Sprintf("اختلاف نسخه Agent: نصب‌شده %s / نسخه هدف %s", n.AgentVersion, PinnedAgentVersion),
			})
		}
		if n.DesiredRevision > n.AppliedRevision {
			findings = append(findings, DiagnosticFinding{
				ID: "revdrift:" + n.ID.String(), Category: "stuck_job", Severity: "warning",
				TargetType: "node", TargetID: n.ID.String(), TargetName: n.Name,
				Summary:    fmt.Sprintf("نسخه کانفیگ اعمال‌شده (%d) عقب‌تر از نسخه هدف (%d) است.", n.AppliedRevision, n.DesiredRevision),
				Repairable: true, RepairKind: "resync_node",
			})
		}
	}

	links, _ := h.VPN.ListTunnelLinks(ctx)
	for _, lk := range links {
		if lk.BudgetStoppedAt != nil {
			findings = append(findings, DiagnosticFinding{
				ID: "budget:" + lk.ID.String(), Category: "budget", Severity: "critical",
				TargetType: "tunnel_link", TargetID: lk.ID.String(), TargetName: lk.Name,
				Summary: "بودجه ماهانه لینک به اتمام رسیده و لینک متوقف شده است (بازنشانی دستی بودجه لازم است).",
			})
		}
		if lk.Enabled && lk.LastHealth.RedundancyState == "degraded_redundancy" {
			findings = append(findings, DiagnosticFinding{
				ID: "degraded:" + lk.ID.String(), Category: "listener", Severity: "warning",
				TargetType: "tunnel_link", TargetID: lk.ID.String(), TargetName: lk.Name,
				Summary:    fmt.Sprintf("حالت Automatic با افزونگی کاهش‌یافته: مسیر فعال %s برقرار است اما مسیر رزرو در دسترس نیست.", lk.ObservedActiveDirection),
				Repairable: true, RepairKind: "test_link",
			})
		}
		if lk.State == "active" && lk.Enabled && lk.LastHealth.RedundancyState == "down" {
			findings = append(findings, DiagnosticFinding{
				ID: "linkdown:" + lk.ID.String(), Category: "listener", Severity: "critical",
				TargetType: "tunnel_link", TargetID: lk.ID.String(), TargetName: lk.Name,
				Summary:    fmt.Sprintf("لینک تانل بدون کریر فعال است (خطا: %s).", lk.LastHealth.LastFailureClass),
				Repairable: true, RepairKind: "restart_link",
			})
		}
	}

	// Stuck/failed durable sync and tunnel jobs
	var failedSync, failedTunnel int
	_ = h.DB.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM node_sync_jobs WHERE status = 'failed'`).Scan(&failedSync)
	if failedSync > 0 {
		findings = append(findings, DiagnosticFinding{
			ID: "sync_failed", Category: "stuck_job", Severity: "critical",
			TargetType: "system", TargetID: "node_sync_jobs", TargetName: "صف همگام‌سازی",
			Summary:    fmt.Sprintf("%d عملیات همگام‌سازی ناموفق در صف پایدار وجود دارد.", failedSync),
			Repairable: true, RepairKind: "retry_failed_sync_jobs",
		})
	}
	_ = h.DB.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM tunnel_jobs WHERE state = 'failed'`).Scan(&failedTunnel)
	if failedTunnel > 0 {
		findings = append(findings, DiagnosticFinding{
			ID: "tunnel_failed", Category: "stuck_job", Severity: "critical",
			TargetType: "system", TargetID: "tunnel_jobs", TargetName: "صف تانل‌ها",
			Summary:    fmt.Sprintf("%d عملیات دوطرفه تانل در وضعیت ناموفق قرار دارد.", failedTunnel),
			Repairable: true, RepairKind: "retry_failed_tunnel_jobs",
		})
	}

	// Certificate expiry check (control plane certs)
	for _, certCheck := range h.inspectLocalCerts() {
		if certCheck.DaysRemaining >= 0 && certCheck.DaysRemaining < 15 {
			sev := "warning"
			if certCheck.DaysRemaining < 5 {
				sev = "critical"
			}
			findings = append(findings, DiagnosticFinding{
				ID: "cert:" + certCheck.Name, Category: "cert_expiry", Severity: sev,
				TargetType: "certificate", TargetID: certCheck.Name, TargetName: certCheck.Name,
				Summary: fmt.Sprintf("گواهی %s تا %d روز دیگر منقضی می‌شود.", certCheck.Name, certCheck.DaysRemaining),
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at":  time.Now().UTC(),
		"finding_count": len(findings),
		"findings":      findings,
	})
}

// ApplyDiagnosticRepair executes ONLY scoped, idempotent repairs with audit and respects kill switches / budget stops.
func (h *Handler) ApplyDiagnosticRepair(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepairKind string `json:"repair_kind"`
		TargetID   string `json:"target_id"`
		DryRun     bool   `json:"dry_run"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.VPN.GetGlobalKillSwitchState(r.Context()) {
		writeError(w, http.StatusConflict, "global kill switch is active; repairs are blocked")
		return
	}

	var preview string
	switch req.RepairKind {
	case "resync_node":
		nid, err := uuid.Parse(req.TargetID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid node target_id")
			return
		}
		n, err := h.VPN.GetNodeByID(r.Context(), nid)
		if err != nil {
			writeError(w, http.StatusNotFound, "node not found")
			return
		}
		if n.IsKilled {
			writeError(w, http.StatusConflict, "node is administratively killed; auto-repair forbidden")
			return
		}
		preview = "Re-sync authoritative Xray config to " + n.Name
		if !req.DryRun {
			if err := h.VPN.SyncNodeConfig(r.Context(), nid); err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
	case "restart_link", "test_link":
		lid, err := uuid.Parse(req.TargetID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid link target_id")
			return
		}
		lk, err := h.VPN.GetTunnelLinkByID(r.Context(), lid)
		if err != nil {
			writeError(w, http.StatusNotFound, "link not found")
			return
		}
		if !lk.Enabled || lk.State != "active" || lk.BudgetStoppedAt != nil {
			writeError(w, http.StatusConflict, "link is operator-stopped or budget-capped; auto-repair forbidden")
			return
		}
		edge, err := h.VPN.GetNodeByID(r.Context(), lk.EdgeNodeID)
		exit, exitErr := h.VPN.GetNodeByID(r.Context(), lk.ExitNodeID)
		if err != nil || exitErr != nil || !edge.IsActive || !exit.IsActive || edge.IsKilled || exit.IsKilled {
			writeError(w, http.StatusConflict, "tunnel peer unavailable or killed")
			return
		}
		act := "restart"
		if req.RepairKind == "test_link" {
			act = "test"
		}
		preview = fmt.Sprintf("Execute scoped '%s' on link %s via edge %s", act, lk.Name, edge.Name)
		if !req.DryRun {
			if err := h.VPN.Agent.TunnelAction(r.Context(), edge, lk.ID.String(), act, nil); err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
	case "retry_failed_sync_jobs":
		preview = "Requeue failed node_sync_jobs with attempts=0"
		if !req.DryRun {
			_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE node_sync_jobs SET status='pending', attempts=0, due_at=NOW(), leased_until=NULL, last_error='', updated_at=NOW() WHERE status='failed'`)
		}
	case "retry_failed_tunnel_jobs":
		preview = "Requeue failed tunnel_jobs with attempts=0"
		if !req.DryRun {
			if _, err := h.DB.Pool.Exec(r.Context(), `
 UPDATE tunnel_jobs j SET state='planned', attempts=0,due_at=NOW(),leased_until=NULL,last_error='',updated_at=NOW()
 FROM tunnel_links l WHERE l.id=j.link_id AND j.state='failed' AND l.state<>'removed'
 AND l.revision=j.target_revision AND l.budget_stopped_at IS NULL`); err != nil {
				writeError(w, http.StatusInternalServerError, "could not requeue failed tunnel jobs")
				return
			}
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported repair_kind")
		return
	}

	if !req.DryRun {
		h.RecordAudit(r.Context(), "diagnostic_repair_"+req.RepairKind, "diagnostics", req.TargetID, map[string]any{"preview": preview})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repair_kind": req.RepairKind,
		"dry_run":     req.DryRun,
		"preview":     preview,
		"status":      "ok",
	})
}

// IngestE2EProbeResult accepts authenticated, generation-keyed end-to-end synthetic probe verdicts.
func (h *Handler) IngestE2EProbeResult(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RouteID      uuid.UUID `json:"route_id"`
		OK           *bool     `json:"ok"`
		LatencyMs    int       `json:"latency_ms"`
		LinkRevision int64     `json:"link_revision"`
		Direction    string    `json:"direction"`
		ObservedExit string    `json:"observed_exit_ip"`
	}
	if err := decodeJSON(r, &req); err != nil || req.RouteID == uuid.Nil || req.OK == nil || req.LatencyMs < 0 || (*req.OK && net.ParseIP(req.ObservedExit) == nil) {
		writeError(w, http.StatusBadRequest, "valid route_id and E2E verdict required")
		return
	}
	if err := h.VPN.RecordSyntheticProbe(r.Context(), req.RouteID, *req.OK, req.LatencyMs, req.LinkRevision, req.Direction, req.ObservedExit); err != nil {
		if errors.Is(err, services.ErrStaleProbe) {
			writeError(w, http.StatusConflict, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, "could not save probe result")
		}
		return
	}
	h.RecordAudit(r.Context(), "e2e_probe_recorded", "route", req.RouteID.String(), map[string]any{
		"ok": *req.OK, "latency_ms": req.LatencyMs, "link_revision": req.LinkRevision, "direction": req.Direction,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

func (h *Handler) ListWebhooks(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, name, url, secret_ref, enabled, min_severity, last_status_code, last_error, failure_count, last_sent_at, created_at, updated_at
		FROM alert_webhooks ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []models.AlertWebhook{}
	for rows.Next() {
		var wh models.AlertWebhook
		if rows.Scan(&wh.ID, &wh.Name, &wh.URL, &wh.SecretRef, &wh.Enabled, &wh.MinSeverity,
			&wh.LastStatusCode, &wh.LastError, &wh.FailureCount, &wh.LastSentAt, &wh.CreatedAt, &wh.UpdatedAt) == nil {
			out = append(out, wh)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) CreateWebhook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		SecretRef   string `json:"secret_ref"`
		Enabled     bool   `json:"enabled"`
		MinSeverity string `json:"min_severity"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Name == "" || req.URL == "" {
		writeError(w, http.StatusBadRequest, "name and https url are required")
		return
	}
	if req.MinSeverity == "" {
		req.MinSeverity = "warning"
	}
	var allowlist []string
	if h.Cfg != nil {
		allowlist = h.Cfg.AllowedWebhookHosts
	}
	if err := worker.ValidateWebhookURL(req.URL, allowlist); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var id uuid.UUID
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO alert_webhooks (name, url, secret_ref, enabled, min_severity)
		VALUES ($1,$2,$3,$4,$5) RETURNING id
	`, req.Name, req.URL, req.SecretRef, req.Enabled, req.MinSeverity).Scan(&id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "webhook_created", "alert_webhook", id.String(), map[string]any{"name": req.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "status": "created"})
}

func (h *Handler) DeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid webhook id")
		return
	}
	_, _ = h.DB.Pool.Exec(r.Context(), `DELETE FROM alert_webhooks WHERE id = $1`, id)
	h.RecordAudit(r.Context(), "webhook_deleted", "alert_webhook", id.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

type CertStatusItem struct {
	Name          string     `json:"name"`
	Path          string     `json:"path"`
	Present       bool       `json:"present"`
	Subject       string     `json:"subject,omitempty"`
	NotAfter      *time.Time `json:"not_after,omitempty"`
	DaysRemaining int        `json:"days_remaining"`
}

func (h *Handler) inspectLocalCerts() []CertStatusItem {
	paths := []struct{ name, path string }{}
	if h.Cfg != nil {
		if h.Cfg.AgentCACertPath != "" {
			paths = append(paths, struct{ name, path string }{"internal_ca", h.Cfg.AgentCACertPath})
		}
		if h.Cfg.AgentClientCertPath != "" {
			paths = append(paths, struct{ name, path string }{"control_plane_client", h.Cfg.AgentClientCertPath})
		}
	}
	out := make([]CertStatusItem, 0, len(paths))
	for _, p := range paths {
		item := CertStatusItem{Name: p.name, Path: p.path, DaysRemaining: -1}
		raw, err := os.ReadFile(p.path)
		if err == nil {
			if block, _ := pem.Decode(raw); block != nil {
				if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
					item.Present = true
					item.Subject = cert.Subject.CommonName
					exp := cert.NotAfter.UTC()
					item.NotAfter = &exp
					item.DaysRemaining = int(time.Until(exp).Hours() / 24)
				}
			}
		}
		out = append(out, item)
	}
	return out
}

func (h *Handler) GetCertStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"certificates":     h.inspectLocalCerts(),
		"rotation_command": "./deploy/scripts/gen-certs.sh <FRANCE_IP> <IRAN_IP> --rotate",
		"acme_script":      "./deploy/scripts/setup-ip-https.sh",
	})
}
