package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/agentclient"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrStaleRevision = errors.New("stale revision precondition failed")
	ErrPlanExpired   = errors.New("tunnel plan has expired or already been applied")
)

// TunnelMutationRequest is the input for planning/creating/updating a tunnel link.
type TunnelMutationRequest struct {
	LinkID             *uuid.UUID              `json:"link_id,omitempty"`
	Action             string                  `json:"action,omitempty"` // "create" | "update" | "drain" | "rollback" | "delete"
	Name               string                  `json:"name"`
	EdgeNodeID         uuid.UUID               `json:"edge_node_id"`
	ExitNodeID         uuid.UUID               `json:"exit_node_id"`
	Mode               string                  `json:"mode"` // "forward" | "reverse" | "automatic" | "kernel"
	Preset             string                  `json:"preset"`
	CarrierCount       int                     `json:"carrier_count"`
	KernelMode         *string                 `json:"kernel_mode,omitempty"`
	LoopbackPort       int                     `json:"loopback_port"`
	Enabled            bool                    `json:"enabled"`
	ConfigOptions      json.RawMessage         `json:"config_options,omitempty"`
	MonthlyBudgetBytes int64                   `json:"monthly_budget_bytes"`
	BudgetStopOnCap    bool                    `json:"budget_stop_on_cap"`
	BudgetWarnPercent  int                     `json:"budget_warn_percent"`
	BudgetResetDay     int                     `json:"budget_reset_day"`
	Endpoints          []models.TunnelEndpoint `json:"endpoints"`
}

// GetTunnelFeatureFlags merges environment defaults with persisted system_settings flags (disabled by default).
func (s *VPNService) GetTunnelFeatureFlags(ctx context.Context) models.TunnelFeatureFlags {
	flags := models.TunnelFeatureFlags{}
	if s.Cfg != nil {
		flags.TunnelsEnabled = s.Cfg.EnableTunnelLinks
		flags.AutomaticModeEnabled = s.Cfg.EnableAutomaticTunnels
		flags.ExperimentalTransportsEnabled = s.Cfg.EnableExperimentalTransports
		flags.KernelLinksEnabled = s.Cfg.EnableKernelLinks
		flags.ProxyProtocolV2Enabled = s.Cfg.EnableProxyProtoV2
	}
	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'tunnel_feature_flags'`).Scan(&raw); err == nil {
		var dbFlags models.TunnelFeatureFlags
		if json.Unmarshal(raw, &dbFlags) == nil {
			flags.TunnelsEnabled = flags.TunnelsEnabled || dbFlags.TunnelsEnabled
			flags.AutomaticModeEnabled = flags.AutomaticModeEnabled || dbFlags.AutomaticModeEnabled
			flags.ExperimentalTransportsEnabled = flags.ExperimentalTransportsEnabled || dbFlags.ExperimentalTransportsEnabled
			flags.KernelLinksEnabled = flags.KernelLinksEnabled || dbFlags.KernelLinksEnabled
			flags.ProxyProtocolV2Enabled = flags.ProxyProtocolV2Enabled || dbFlags.ProxyProtocolV2Enabled
		}
	}
	return flags
}

// ListTunnelLinks loads all tunnel links with their ordered directional endpoints and attached routes.
func (s *VPNService) ListTunnelLinks(ctx context.Context) ([]models.TunnelLink, error) {
	rows, err := s.DB.Pool.Query(ctx, `
		SELECT l.id, l.name, l.edge_node_id, COALESCE(e.name, ''), COALESCE(e.public_ip, ''),
		       l.exit_node_id, COALESCE(x.name, ''), COALESCE(x.public_ip, ''), COALESCE(x.region, ''),
		       l.mode, l.preset, l.carrier_count, l.kernel_mode, l.loopback_port, l.enabled,
		       l.revision, l.state, l.observed_active_direction, l.last_switch_at,
		       l.last_switch_reason, l.switch_count, l.config_options,
		       l.monthly_budget_bytes, l.monthly_used_bytes, l.budget_stop_on_cap,
		       l.budget_warn_percent, l.budget_reset_day, l.budget_epoch_month,
		       l.budget_warned_at, l.budget_stopped_at, l.last_health_json,
		       l.created_at, l.updated_at
		FROM tunnel_links l
		LEFT JOIN nodes e ON e.id = l.edge_node_id
		LEFT JOIN nodes x ON x.id = l.exit_node_id
		WHERE l.state <> 'removed'
		ORDER BY l.created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var links []models.TunnelLink
	index := map[uuid.UUID]int{}
	for rows.Next() {
		var lk models.TunnelLink
		var healthRaw []byte
		if err := rows.Scan(
			&lk.ID, &lk.Name, &lk.EdgeNodeID, &lk.EdgeNodeName, &lk.EdgePublicIP,
			&lk.ExitNodeID, &lk.ExitNodeName, &lk.ExitPublicIP, &lk.ExitRegion,
			&lk.Mode, &lk.Preset, &lk.CarrierCount, &lk.KernelMode, &lk.LoopbackPort, &lk.Enabled,
			&lk.Revision, &lk.State, &lk.ObservedActiveDirection, &lk.LastSwitchAt,
			&lk.LastSwitchReason, &lk.SwitchCount, &lk.ConfigOptions,
			&lk.MonthlyBudgetBytes, &lk.MonthlyUsedBytes, &lk.BudgetStopOnCap,
			&lk.BudgetWarnPercent, &lk.BudgetResetDay, &lk.BudgetEpochMonth,
			&lk.BudgetWarnedAt, &lk.BudgetStoppedAt, &healthRaw,
			&lk.CreatedAt, &lk.UpdatedAt,
		); err != nil {
			return nil, err
		}
		lk.ForwardSlots, lk.ReverseSlots = models.ComputeSlotAllocation(lk.Mode, lk.CarrierCount)
		if len(healthRaw) > 0 {
			_ = json.Unmarshal(healthRaw, &lk.LastHealth)
		}
		lk.Endpoints = []models.TunnelEndpoint{}
		lk.AttachedRouteIDs = []uuid.UUID{}
		index[lk.ID] = len(links)
		links = append(links, lk)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(links) == 0 {
		return []models.TunnelLink{}, nil
	}

	epRows, err := s.DB.Pool.Query(ctx, `
		SELECT id, link_id, direction, position, peer_address, port, transport, options, credential_ref, is_active, created_at, updated_at
		FROM tunnel_endpoints ORDER BY direction ASC, position ASC
	`)
	if err != nil {
		return nil, err
	}
	defer epRows.Close()
	for epRows.Next() {
		var ep models.TunnelEndpoint
		if err := epRows.Scan(&ep.ID, &ep.LinkID, &ep.Direction, &ep.Position, &ep.PeerAddress, &ep.Port,
			&ep.Transport, &ep.Options, &ep.CredentialRef, &ep.IsActive, &ep.CreatedAt, &ep.UpdatedAt); err != nil {
			return nil, err
		}
		if idx, ok := index[ep.LinkID]; ok {
			links[idx].Endpoints = append(links[idx].Endpoints, ep)
		}
	}
	if err := epRows.Err(); err != nil {
		return nil, err
	}

	rtRows, err := s.DB.Pool.Query(ctx, `SELECT id, link_id FROM node_routes WHERE link_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rtRows.Close()
	for rtRows.Next() {
		var rtID, lkID uuid.UUID
		if err := rtRows.Scan(&rtID, &lkID); err != nil {
			return nil, err
		}
		if idx, ok := index[lkID]; ok {
			links[idx].AttachedRouteIDs = append(links[idx].AttachedRouteIDs, rtID)
		}
	}
	if err := rtRows.Err(); err != nil {
		return nil, err
	}

	return links, nil
}

func (s *VPNService) GetTunnelLinkByID(ctx context.Context, id uuid.UUID) (*models.TunnelLink, error) {
	links, err := s.ListTunnelLinks(ctx)
	if err != nil {
		return nil, err
	}
	for i := range links {
		if links[i].ID == id {
			return &links[i], nil
		}
	}
	return nil, pgx.ErrNoRows
}

// CollectNodeSocketReservations enumerates all existing sockets (Xray, Agent, Routes, Links) on target nodes.
func (s *VPNService) CollectNodeSocketReservations(ctx context.Context, nodeIDs []uuid.UUID, excludeLinkID *uuid.UUID) ([]SocketReservation, error) {
	var out []SocketReservation
	nodes, err := s.ListNodes(ctx, false)
	if err != nil {
		return nil, err
	}
	wanted := map[uuid.UUID]bool{}
	for _, id := range nodeIDs {
		wanted[id] = true
	}
	for _, n := range nodes {
		if !wanted[n.ID] {
			continue
		}
		out = append(out,
			SocketReservation{NodeID: n.ID, Protocol: "tcp", BindIP: "0.0.0.0", Port: n.AgentPort, Owner: "node_agent:" + n.Name},
			SocketReservation{NodeID: n.ID, Protocol: "tcp", BindIP: n.ListenBindIP, Port: n.XrayPort, Owner: "node_xray:" + n.Name},
		)
	}
	routes, err := s.ListRoutes(ctx, false)
	if err != nil {
		return nil, err
	}
	for _, rt := range routes {
		if wanted[rt.IranNodeID] {
			out = append(out, SocketReservation{NodeID: rt.IranNodeID, Protocol: "tcp", BindIP: "0.0.0.0", Port: rt.ListenPort, Owner: "route:" + rt.Name})
		}
	}
	links, err := s.ListTunnelLinks(ctx)
	if err != nil {
		return nil, err
	}
	for _, lk := range links {
		if excludeLinkID != nil && lk.ID == *excludeLinkID {
			continue
		}
		var opts models.TunnelConfigOptions
		if err := json.Unmarshal(lk.ConfigOptions, &opts); err != nil {
			return nil, err
		}
		if wanted[lk.EdgeNodeID] {
			out = append(out, SocketReservation{NodeID: lk.EdgeNodeID, Protocol: "tcp", BindIP: "127.0.0.1", Port: lk.LoopbackPort, Owner: "tunnel_loopback:" + lk.Name})
			for _, sm := range opts.ServiceMaps {
				end := max(sm.LocalPort, sm.LocalEnd)
				if end > 65535 || sm.LocalPort < 1024 || end-sm.LocalPort > 64 {
					return nil, errors.New("invalid reserved service map range")
				}
				for port := sm.LocalPort; port <= end; port++ {
					out = append(out, SocketReservation{NodeID: lk.EdgeNodeID, Protocol: sm.Protocol, BindIP: "127.0.0.1", Port: port, Owner: "service_map:" + sm.Name})
				}
			}
		}
		for _, ep := range lk.Endpoints {
			targetNode := lk.ExitNodeID
			if ep.Direction == models.TunnelModeReverse {
				targetNode = lk.EdgeNodeID
			}
			if wanted[targetNode] {
				proto := "tcp"
				if spec, ok := TransportRegistry[ep.Transport]; ok && spec.Protocol != "icmp" {
					proto = spec.Protocol
				}
				out = append(out, SocketReservation{NodeID: targetNode, Protocol: proto, BindIP: "0.0.0.0", Port: ep.Port, Owner: "tunnel_ep:" + lk.Name})
			}
		}
	}
	return out, nil
}

// PlanTunnelChange validates all invariants and produces a preview plan with revision precondition.
func (s *VPNService) PlanTunnelChange(ctx context.Context, adminID *uuid.UUID, req TunnelMutationRequest) (*models.TunnelPlanPreview, error) {
	action := req.Action
	if action == "" {
		if req.LinkID == nil {
			action = "create"
		} else {
			action = "update"
		}
	}

	switch action {
	case "create":
		if req.LinkID != nil {
			return nil, errors.New("create cannot specify a link_id")
		}
	case "update", "drain", "delete", "rollback":
		if req.LinkID == nil {
			return nil, errors.New("existing link_id required")
		}
	default:
		return nil, errors.New("unsupported tunnel action")
	}
	var baseRev int64
	var existing *models.TunnelLink
	if req.LinkID != nil {
		lk, err := s.GetTunnelLinkByID(ctx, *req.LinkID)
		if err != nil {
			return nil, fmt.Errorf("tunnel link not found: %w", err)
		}
		if lk.State == "removed" {
			return nil, errors.New("tunnel link has already been removed")
		}
		if action == "delete" && len(lk.AttachedRouteIDs) != 0 {
			return nil, errors.New("detach routes before deleting their tunnel")
		}
		if action == "rollback" {
			// Restore the last successfully activated configuration preceding this revision.
			var raw []byte
			if err := s.DB.Pool.QueryRow(ctx, `
				SELECT plan_json FROM tunnel_jobs WHERE link_id=$1 AND state='active'
				AND action IN ('apply','rollback') AND target_revision < $2
				ORDER BY target_revision DESC LIMIT 1`, lk.ID, lk.Revision).Scan(&raw); err != nil {
				return nil, fmt.Errorf("no previous active tunnel revision: %w", err)
			}
			var previous TunnelMutationRequest
			if err := json.Unmarshal(raw, &previous); err != nil {
				return nil, err
			}
			previous.LinkID, previous.Action = &lk.ID, action
			req = previous
		}
		if action == "delete" || action == "drain" {
			// Lifecycle calls contain only a link ID. Preserve settings, including
			// non-null JSON and budget constraints, and ignore caller overrides.
			req = TunnelMutationRequest{LinkID: &lk.ID, Action: action, KernelMode: lk.KernelMode,
				ConfigOptions: lk.ConfigOptions, MonthlyBudgetBytes: lk.MonthlyBudgetBytes,
				BudgetStopOnCap: lk.BudgetStopOnCap, BudgetResetDay: lk.BudgetResetDay, BudgetWarnPercent: lk.BudgetWarnPercent}
		}
		existing = lk
		baseRev = lk.Revision
		if req.EdgeNodeID == uuid.Nil {
			req.EdgeNodeID = lk.EdgeNodeID
		}
		if req.ExitNodeID == uuid.Nil {
			req.ExitNodeID = lk.ExitNodeID
		}
		if req.Name == "" {
			req.Name = lk.Name
		}
		if req.Mode == "" {
			req.Mode = lk.Mode
		}
		if req.Preset == "" {
			req.Preset = lk.Preset
		}
		if req.CarrierCount == 0 {
			req.CarrierCount = lk.CarrierCount
		}
		if req.LoopbackPort == 0 {
			req.LoopbackPort = lk.LoopbackPort
		}
		if len(req.Endpoints) == 0 {
			req.Endpoints = lk.Endpoints
		}
	}

	if existing != nil && (req.EdgeNodeID != existing.EdgeNodeID || req.ExitNodeID != existing.ExitNodeID) {
		return nil, errors.New("create a replacement link and move its routes before changing peers")
	}
	edge, err := s.GetNodeByID(ctx, req.EdgeNodeID)
	if err != nil {
		return nil, fmt.Errorf("edge node not found: %w", err)
	}
	exit, err := s.GetNodeByID(ctx, req.ExitNodeID)
	if err != nil {
		return nil, fmt.Errorf("exit node not found: %w", err)
	}

	if action == "create" || action == "update" || action == "rollback" {
		if req.Preset == "" {
			req.Preset = models.TunnelPresetBalanced
		}
		if req.CarrierCount == 0 {
			req.CarrierCount = 2
		}
		if req.BudgetWarnPercent <= 0 {
			req.BudgetWarnPercent = 80
		}
		if req.BudgetResetDay <= 0 || req.BudgetResetDay > 28 {
			req.BudgetResetDay = 1
		}
		if len(req.ConfigOptions) == 0 {
			req.ConfigOptions = json.RawMessage(`{}`)
		}
		// A staged generation opens its own listeners before the previous one drains.
		exclude := req.LinkID
		if existing != nil && existing.State == "active" && req.Enabled {
			exclude = nil
		}
		reservations, err := s.CollectNodeSocketReservations(ctx, []uuid.UUID{edge.ID, exit.ID}, exclude)
		if err != nil {
			return nil, err
		}
		flags := s.GetTunnelFeatureFlags(ctx)
		if req.Mode == models.TunnelModeKernel {
			return nil, errors.New("kernel helper provisioning is not connected to the tunnel worker")
		}
		candidate := models.TunnelLink{
			Name: req.Name, EdgeNodeID: edge.ID, ExitNodeID: exit.ID,
			Mode: req.Mode, Preset: req.Preset, CarrierCount: req.CarrierCount,
			KernelMode: req.KernelMode, LoopbackPort: req.LoopbackPort,
			Enabled: req.Enabled, ConfigOptions: req.ConfigOptions,
		}
		if err := ValidateTunnelLink(TunnelValidationInput{
			Link: candidate, Endpoints: req.Endpoints, EdgeNode: edge, ExitNode: exit,
			Flags: flags, ExistingPorts: reservations, RequireCaps: true,
		}); err != nil {
			if existing != nil && exclude == nil && strings.Contains(err.Error(), "socket conflict") {
				return nil, fmt.Errorf("staging requires unused ports. Disable or drain the current link before reusing its ports: %w", err)
			}
			return nil, err
		}
	}

	fwdSlots, revSlots := models.ComputeSlotAllocation(req.Mode, req.CarrierCount)
	var portChanges, creds, warnings []string
	fwChanges := []string{}
	portChanges = append(portChanges, fmt.Sprintf("Edge %s local loopback tcp 127.0.0.1:%d", edge.Name, req.LoopbackPort))

	for _, ep := range req.Endpoints {
		proto := "tcp"
		if sp, ok := TransportRegistry[ep.Transport]; ok {
			proto = sp.Protocol
		}
		if ep.Direction == models.TunnelModeForward {
			portChanges = append(portChanges, fmt.Sprintf("Exit %s listener %s/%d (%s)", exit.Name, proto, ep.Port, ep.Transport))
			fwChanges = append(fwChanges, fmt.Sprintf("Allow %s -> %s %s/%d (exit peer-restricted)", edge.PublicIP, exit.PublicIP, proto, ep.Port))
		} else {
			portChanges = append(portChanges, fmt.Sprintf("Edge %s reverse listener %s/%d (%s)", edge.Name, proto, ep.Port, ep.Transport))
			fwChanges = append(fwChanges, fmt.Sprintf("Allow %s -> %s %s/%d (edge peer-restricted)", exit.PublicIP, edge.PublicIP, proto, ep.Port))
		}
	}
	if req.Mode == models.TunnelModeKernel && req.KernelMode != nil {
		portChanges = append(portChanges, fmt.Sprintf("Linux kernel %s interface + /30 tunnel subnet on %s and %s", *req.KernelMode, edge.Name, exit.Name))
		if *req.KernelMode == models.KernelModeGRE || *req.KernelMode == models.KernelModeFOU {
			warnings = append(warnings, "Bare GRE/FOU provides no link confidentiality; inner Trojan/TLS 1.3 bridge remains mandatory.")
		}
	}
	creds = append(creds, "Dedicated link CA trust bundle (/etc/atlasvpn/certs/link/link-ca.crt)", "Scoped peer leaf certs (edge + exit)", "Per-link HMAC handshake secret (derived server-side)")

	affIDs, affNames := []string{}, []string{}
	if existing != nil {
		routes, err := s.ListRoutes(ctx, false)
		if err != nil {
			return nil, err
		}
		for _, rt := range routes {
			if rt.LinkID != nil && *rt.LinkID == existing.ID {
				affIDs = append(affIDs, rt.ID.String())
				affNames = append(affNames, rt.Name)
			}
		}
	}

	interruption := "Route availability depends on successful verification and edge configuration sync."
	if action == "drain" {
		interruption = "Active streams will drain before teardown."
	} else if action == "delete" || !req.Enabled {
		interruption = "Active streams will be disconnected and attached routes will become unavailable."
	}

	targetRev := baseRev + 1
	expiresAt := time.Now().UTC().Add(15 * time.Minute)
	preview := models.TunnelPlanPreview{
		LinkID:               req.LinkID,
		Action:               action,
		BaseRevision:         baseRev,
		TargetRevision:       targetRev,
		EdgeHost:             fmt.Sprintf("%s (%s)", edge.Name, edge.PublicIP),
		ExitHost:             fmt.Sprintf("%s (%s)", exit.Name, exit.PublicIP),
		Mode:                 req.Mode,
		ForwardSlots:         fwdSlots,
		ReverseSlots:         revSlots,
		LoopbackTarget:       fmt.Sprintf("127.0.0.1:%d", req.LoopbackPort),
		PortChanges:          portChanges,
		FirewallChanges:      fwChanges,
		CredentialsRequired:  creds,
		AffectedRouteIDs:     affIDs,
		AffectedRouteNames:   affNames,
		ExpectedInterruption: interruption,
		RollbackSteps: []string{
			"Re-apply previous authorized link revision or restore direct bridge route at a newer revision",
			"Drain candidate pool and remove staged listeners on both edge and exit",
		},
		Warnings:  warnings,
		ExpiresAt: expiresAt,
	}

	payloadBytes, _ := json.Marshal(req)
	previewBytes, _ := json.Marshal(preview)

	var planID uuid.UUID
	err = s.DB.Pool.QueryRow(ctx, `
		INSERT INTO tunnel_plans (link_id, action, base_revision, target_revision, payload_json, preview_json, expires_at, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id
	`, req.LinkID, action, baseRev, targetRev, payloadBytes, previewBytes, expiresAt, adminID).Scan(&planID)
	if err != nil {
		return nil, err
	}
	preview.PlanID = planID
	return &preview, nil
}

// ApplyTunnelPlan applies an exact planned change with revision precondition (HTTP 409 on stale) and idempotency key.
func (s *VPNService) ApplyTunnelPlan(ctx context.Context, planID uuid.UUID, expectedRevision int64, idempotencyKey string) (*models.TunnelJob, error) {
	if strings.TrimSpace(idempotencyKey) == "" {
		idempotencyKey = planID.String()
	}

	// Idempotent lookup: return existing job if same idempotency_key was already submitted.
	if existingJob, err := s.GetTunnelJobByIdempotencyKey(ctx, idempotencyKey); err == nil {
		if existingJob.PlanID == nil || *existingJob.PlanID != planID || existingJob.TargetRevision != expectedRevision+1 {
			return nil, ErrStaleRevision
		}
		return existingJob, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	var job models.TunnelJob
	err := pgx.BeginFunc(ctx, s.DB.Pool, func(tx pgx.Tx) error {
		var linkID *uuid.UUID
		var action string
		var baseRev, targetRev int64
		var payloadBytes []byte
		var expiresAt time.Time
		var appliedAt *time.Time

		err := tx.QueryRow(ctx, `
			SELECT link_id, action, base_revision, target_revision, payload_json, expires_at, applied_at
			FROM tunnel_plans WHERE id = $1 FOR UPDATE
		`, planID).Scan(&linkID, &action, &baseRev, &targetRev, &payloadBytes, &expiresAt, &appliedAt)
		if err != nil {
			return err
		}
		if appliedAt != nil || time.Now().UTC().After(expiresAt) {
			return ErrPlanExpired
		}
		if expectedRevision != baseRev {
			return ErrStaleRevision
		}

		var req TunnelMutationRequest
		if err := json.Unmarshal(payloadBytes, &req); err != nil {
			return err
		}

		var finalLinkID uuid.UUID

		if linkID == nil {
			// Create new link row in state 'planned'
			if len(req.ConfigOptions) == 0 {
				req.ConfigOptions = json.RawMessage(`{}`)
			}
			if req.Preset == "" {
				req.Preset = models.TunnelPresetBalanced
			}
			if req.BudgetWarnPercent <= 0 {
				req.BudgetWarnPercent = 80
			}
			if req.BudgetResetDay <= 0 {
				req.BudgetResetDay = 1
			}
			err = tx.QueryRow(ctx, `
				INSERT INTO tunnel_links (
					name, edge_node_id, exit_node_id, mode, preset, carrier_count, kernel_mode,
					loopback_port, enabled, revision, state, config_options,
					monthly_budget_bytes, budget_stop_on_cap, budget_warn_percent, budget_reset_day
				) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'planned',$11,$12,$13,$14,$15)
				RETURNING id
			`, req.Name, req.EdgeNodeID, req.ExitNodeID, req.Mode, req.Preset, req.CarrierCount, req.KernelMode,
				req.LoopbackPort, req.Enabled, targetRev, req.ConfigOptions,
				req.MonthlyBudgetBytes, req.BudgetStopOnCap, req.BudgetWarnPercent, req.BudgetResetDay).Scan(&finalLinkID)
			if err != nil {
				return err
			}
		} else {
			finalLinkID = *linkID
			var curRev int64
			var oldEdge, oldExit uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT revision, edge_node_id, exit_node_id FROM tunnel_links WHERE id = $1 AND state <> 'removed' FOR UPDATE`, finalLinkID).Scan(&curRev, &oldEdge, &oldExit); err != nil {
				return err
			}
			if curRev != baseRev {
				return ErrStaleRevision
			}
			if oldEdge != req.EdgeNodeID || oldExit != req.ExitNodeID {
				return ErrStaleRevision
			}
			var busy bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tunnel_jobs WHERE link_id=$1 AND state IN ('planned','prepared','verifying','draining'))
				OR ($2 AND EXISTS (SELECT 1 FROM node_routes WHERE link_id=$1))`, finalLinkID, action == "delete").Scan(&busy); err != nil {
				return err
			}
			if busy {
				return ErrStaleRevision
			}

			nextState := "planned"
			if action == "drain" || action == "delete" {
				nextState = "draining"
			}
			if _, err := tx.Exec(ctx, `
				UPDATE tunnel_links
				SET name = $1, edge_node_id = $2, exit_node_id = $3, mode = $4, preset = $5,
				    carrier_count = $6, kernel_mode = $7, loopback_port = $8, enabled = $9,
				    revision = $10, state = $11, config_options = $12,
				    monthly_budget_bytes = $13, budget_stop_on_cap = $14, budget_warn_percent = $15,
				    budget_reset_day = $16, updated_at = NOW()
				WHERE id = $17
			`, req.Name, req.EdgeNodeID, req.ExitNodeID, req.Mode, req.Preset,
				req.CarrierCount, req.KernelMode, req.LoopbackPort, req.Enabled && action != "delete",
				targetRev, nextState, req.ConfigOptions,
				req.MonthlyBudgetBytes, req.BudgetStopOnCap, req.BudgetWarnPercent,
				req.BudgetResetDay, finalLinkID); err != nil {
				return err
			}
		}

		// Replace directional endpoints if creating/updating
		if action == "create" || action == "update" || action == "rollback" {
			if _, err := tx.Exec(ctx, `DELETE FROM tunnel_endpoints WHERE link_id = $1`, finalLinkID); err != nil {
				return err
			}
			for _, ep := range req.Endpoints {
				opts := ep.Options
				if len(opts) == 0 {
					opts = json.RawMessage(`{}`)
				}
				if _, err := tx.Exec(ctx, `
					INSERT INTO tunnel_endpoints (link_id, direction, position, peer_address, port, transport, options, credential_ref, is_active)
					VALUES ($1,$2,$3,$4,$5,$6,$7,$8,TRUE)
				`, finalLinkID, ep.Direction, ep.Position, ep.PeerAddress, ep.Port, ep.Transport, opts, ep.CredentialRef); err != nil {
					return err
				}
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE tunnel_plans SET applied_at = NOW(), link_id = $2 WHERE id = $1`, planID, finalLinkID); err != nil {
			return err
		}

		jobAction := "apply"
		if action == "drain" || action == "rollback" || action == "delete" {
			jobAction = action
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO tunnel_jobs (
				link_id, plan_id, idempotency_key, action, target_revision, state, plan_json,
				edge_node_id, exit_node_id, former_peer_node_id, former_peer_ack
			) VALUES ($1,$2,$3,$4,$5,'planned',$6,$7,$8,$9,$10)
			RETURNING id, link_id, plan_id, idempotency_key, action, target_revision, state,
			          edge_node_id, exit_node_id, former_peer_node_id, edge_ack_revision, exit_ack_revision,
			          edge_status, exit_status, former_peer_ack, attempts, max_attempts, due_at, last_error, created_at, updated_at
		`, finalLinkID, planID, idempotencyKey, jobAction, targetRev, payloadBytes,
			req.EdgeNodeID, req.ExitNodeID, nil, true).Scan(
			&job.ID, &job.LinkID, &job.PlanID, &job.IdempotencyKey, &job.Action, &job.TargetRevision, &job.State,
			&job.EdgeNodeID, &job.ExitNodeID, &job.FormerPeerNodeID, &job.EdgeAckRevision, &job.ExitAckRevision,
			&job.EdgeStatus, &job.ExitStatus, &job.FormerPeerAck, &job.Attempts, &job.MaxAttempts,
			&job.DueAt, &job.LastError, &job.CreatedAt, &job.UpdatedAt,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *VPNService) GetTunnelJobByIdempotencyKey(ctx context.Context, key string) (*models.TunnelJob, error) {
	var job models.TunnelJob
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT id, link_id, plan_id, idempotency_key, action, target_revision, state,
		       edge_node_id, exit_node_id, former_peer_node_id, edge_ack_revision, exit_ack_revision,
		       edge_status, exit_status, former_peer_ack, attempts, max_attempts, due_at, last_error, created_at, updated_at
		FROM tunnel_jobs WHERE idempotency_key = $1
	`, key).Scan(
		&job.ID, &job.LinkID, &job.PlanID, &job.IdempotencyKey, &job.Action, &job.TargetRevision, &job.State,
		&job.EdgeNodeID, &job.ExitNodeID, &job.FormerPeerNodeID, &job.EdgeAckRevision, &job.ExitAckRevision,
		&job.EdgeStatus, &job.ExitStatus, &job.FormerPeerAck, &job.Attempts, &job.MaxAttempts,
		&job.DueAt, &job.LastError, &job.CreatedAt, &job.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func deriveLinkSecret(linkID uuid.UUID, exitBridgeSecret string) string {
	sum := sha256.Sum256([]byte("atlas-tunnel-link-secret-v1:" + linkID.String() + ":" + exitBridgeSecret))
	return hex.EncodeToString(sum[:])
}

func (s *VPNService) verifyTunnelRevision(ctx context.Context, edge *models.Node, lk *models.TunnelLink) error {
	required := []string{lk.Mode}
	if lk.Mode == models.TunnelModeAutomatic {
		required = []string{models.TunnelModeForward, models.TunnelModeReverse}
	}
	// Dialing is asynchronous. Give fresh carriers a bounded startup window
	// without occupying the job lease for a full retry cycle.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		status, err := s.Agent.TestTunnelRevision(ctx, edge, lk.ID.String(), lk.Revision)
		if err != nil {
			return err
		}
		failed := ""
		for _, direction := range required {
			d := status[direction]
			if d.Direction != direction || !d.Healthy || d.LiveCarriers == 0 {
				failed = direction
				break
			}
		}
		if failed == "" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s path unverified: %w", failed, ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (s *VPNService) checkActivation(ctx context.Context, job *models.TunnelJob) error {
	var allowed bool
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM tunnel_links l JOIN nodes e ON e.id=l.edge_node_id JOIN nodes x ON x.id=l.exit_node_id
			WHERE l.id=$1 AND l.revision=$2 AND l.enabled AND l.budget_stopped_at IS NULL
			AND e.is_active AND x.is_active AND NOT e.is_killed AND NOT x.is_killed
			AND NOT EXISTS (SELECT 1 FROM system_settings WHERE key='global_kill_switch' AND (value->>'enabled')::boolean)
		)`, job.LinkID, job.TargetRevision).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return errors.New("tunnel activation is no longer authorized")
	}
	return nil
}

// Commit both records together so a completed drain cannot be leased again.
func (s *VPNService) finishTunnelJob(ctx context.Context, job *models.TunnelJob, linkState, jobState string) error {
	return pgx.BeginFunc(ctx, s.DB.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE tunnel_links SET state=$3, enabled=($3='active'), last_health_json='{}',
			observed_active_direction='', updated_at=NOW() WHERE id=$1 AND revision=$2
			AND ($3 <> 'active' OR (enabled AND budget_stopped_at IS NULL))`, job.LinkID, job.TargetRevision, linkState)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrStaleRevision
		}
		tag, err = tx.Exec(ctx, `UPDATE tunnel_jobs SET state=$3, edge_status=$3, exit_status=$3,
			last_error='', leased_until=NULL, lease_owner='', updated_at=NOW()
			WHERE id=$1 AND target_revision=$2 AND state IN ('planned','prepared','verifying','draining')`,
			job.ID, job.TargetRevision, jobState)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrStaleRevision
		}
		return nil
	})
}

// ExecuteTunnelJob drives the bounded two-peer state machine for a leased tunnel job:
// planned -> prepared -> verifying -> active (or draining -> removed).
// Enforces:
// - Kill or revocation during any step invalidates the plan and stops affected access.
// - Listener prepared before dialer; path verified before cutover; never acks subscription tombstones.
func (s *VPNService) ExecuteTunnelJob(ctx context.Context, job *models.TunnelJob) error {
	if s.GetGlobalKillSwitchState(ctx) {
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET state='failed', last_error='global kill switch active', updated_at=NOW() WHERE id=$1`, job.ID)
		return errors.New("global kill switch invalidated tunnel job")
	}

	lk, err := s.GetTunnelLinkByID(ctx, job.LinkID)
	if err != nil {
		return err
	}
	if job.TargetRevision != lk.Revision || job.EdgeNodeID != lk.EdgeNodeID || job.ExitNodeID != lk.ExitNodeID || lk.State == "removed" {
		return ErrStaleRevision
	}
	edge, err := s.GetNodeByID(ctx, lk.EdgeNodeID)
	if err != nil {
		return err
	}
	exit, err := s.GetNodeByID(ctx, lk.ExitNodeID)
	if err != nil {
		return err
	}
	if edge.IsKilled || exit.IsKilled {
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET state='failed', last_error='peer node is killed', updated_at=NOW() WHERE id=$1`, job.ID)
		return errors.New("peer node is killed; tunnel job aborted")
	}

	if job.Action == "delete" || job.Action == "drain" || !lk.Enabled {
		drain := job.Action == "drain"
		edgeErr := s.Agent.RemoveTunnel(ctx, edge, lk.ID.String(), drain)
		exitErr := s.Agent.RemoveTunnel(ctx, exit, lk.ID.String(), drain)

		edgeSt := "removed"
		if edgeErr != nil {
			edgeSt = "pending_offline_cleanup"
		}
		exitSt := "removed"
		if exitErr != nil {
			exitSt = "pending_offline_cleanup"
		}
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET edge_status=$2, exit_status=$3, updated_at=NOW() WHERE id=$1`, job.ID, edgeSt, exitSt)

		// Withdraw routing on edge immediately even if one peer is offline!
		_ = s.SyncNodeConfig(ctx, edge.ID)

		if edgeErr != nil || exitErr != nil {
			// Retain resource reservation until offline peer acknowledges deletion!
			return fmt.Errorf("partial cleanup awaiting offline peer ack (edge=%v, exit=%v)", edgeErr, exitErr)
		}
		finalState := "removed"
		if job.Action != "delete" {
			finalState = "draining"
		}
		// Draining is a link state, but it is a retryable worker state. Once
		// both agents acknowledge removal the job must become terminal.
		return s.finishTunnelJob(ctx, job, finalState, "removed")
	}

	// Build scoped agent LinkSpec payloads (kept strictly distinct from agent/bridge/sub tokens)
	if !edge.IsActive || !exit.IsActive || lk.BudgetStoppedAt != nil || exit.EffectiveBridgeSecret() == "" {
		return errors.New("tunnel peers are unavailable, capped or missing bridge credentials")
	}
	if err := ValidateTunnelLink(TunnelValidationInput{
		Link: *lk, Endpoints: lk.Endpoints, EdgeNode: edge, ExitNode: exit,
		Flags: s.GetTunnelFeatureFlags(ctx), RequireCaps: true,
	}); err != nil {
		return err
	}
	linkSecret := deriveLinkSecret(lk.ID, exit.EffectiveBridgeSecret())
	var cfgOpts models.TunnelConfigOptions
	_ = json.Unmarshal(lk.ConfigOptions, &cfgOpts)

	baseSpec := func(localRole, localNodeID, peerNodeID, bindIP string, loopbackPort int) map[string]any {
		return map[string]any{
			"link_id":         lk.ID.String(),
			"name":            lk.Name,
			"revision":        job.TargetRevision,
			"local_role":      localRole,
			"local_node_id":   localNodeID,
			"peer_node_id":    peerNodeID,
			"mode":            lk.Mode,
			"preset":          lk.Preset,
			"carrier_count":   lk.CarrierCount,
			"loopback_addr":   "127.0.0.1",
			"loopback_port":   loopbackPort,
			"backbone_target": fmt.Sprintf("127.0.0.1:%d", xray.BackbonePort),
			"bind_ip":         bindIP,
			"link_secret":     linkSecret,
			"endpoints":       lk.Endpoints,
			"tls_compat":      cfgOpts.TLSCompat,
			"service_maps":    cfgOpts.ServiceMaps,
			"lab_mode":        cfgOpts.LabMode,
		}
	}

	edgeSpec := baseSpec("iran_edge", edge.ID.String(), exit.ID.String(), edge.ListenBindIP, lk.LoopbackPort)
	exitSpec := baseSpec("foreign_exit", exit.ID.String(), edge.ID.String(), exit.ListenBindIP, 0)
	edgeSpec["peer_expected_cn"] = exit.PublicIP
	exitSpec["peer_expected_cn"] = edge.PublicIP

	// Step 1: Prepare listener BEFORE dialer!
	if lk.Mode == models.TunnelModeReverse {
		// Reverse: edge listens, exit dials
		if err := s.Agent.PrepareTunnel(ctx, edge, edgeSpec); err != nil {
			return fmt.Errorf("prepare edge listener: %w", err)
		}
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET edge_status='prepared', edge_ack_revision=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.TargetRevision)
		if err := s.Agent.PrepareTunnel(ctx, exit, exitSpec); err != nil {
			return fmt.Errorf("prepare exit dialer: %w", err)
		}
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET exit_status='prepared', exit_ack_revision=$2, state='prepared', updated_at=NOW() WHERE id=$1`, job.ID, job.TargetRevision)
	} else {
		// Forward / Automatic: prepare exit first, then edge
		if err := s.Agent.PrepareTunnel(ctx, exit, exitSpec); err != nil {
			return fmt.Errorf("prepare exit: %w", err)
		}
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET exit_status='prepared', exit_ack_revision=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.TargetRevision)
		if err := s.Agent.PrepareTunnel(ctx, edge, edgeSpec); err != nil {
			return fmt.Errorf("prepare edge: %w", err)
		}
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET edge_status='prepared', edge_ack_revision=$2, state='prepared', updated_at=NOW() WHERE id=$1`, job.ID, job.TargetRevision)
	}

	// Step 2: Verify path BEFORE switching route!
	_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET state='verifying', updated_at=NOW() WHERE id=$1`, job.ID)
	if err := s.verifyTunnelRevision(ctx, edge, lk); err != nil {
		return fmt.Errorf("path verification failed: %w", err)
	}
	if err := s.checkActivation(ctx, job); err != nil {
		return err
	}

	// Step 3: Activate both peers and sync edge Xray config (NEVER acking subscription tombstones here)
	if err := s.Agent.ActivateTunnel(ctx, exit, lk.ID.String(), job.TargetRevision); err != nil {
		return fmt.Errorf("activate exit: %w", err)
	}
	if err := s.checkActivation(ctx, job); err != nil {
		return err
	}
	if err := s.Agent.ActivateTunnel(ctx, edge, lk.ID.String(), job.TargetRevision); err != nil {
		return fmt.Errorf("activate edge: %w", err)
	}

	// Clean up former peer if exit node changed
	if job.FormerPeerNodeID != nil && !job.FormerPeerAck {
		if former, ferr := s.GetNodeByID(ctx, *job.FormerPeerNodeID); ferr == nil {
			if rerr := s.Agent.RemoveTunnel(ctx, former, lk.ID.String(), true); rerr == nil {
				_, _ = s.DB.Pool.Exec(ctx, `UPDATE tunnel_jobs SET former_peer_ack=TRUE, updated_at=NOW() WHERE id=$1`, job.ID)
			}
		}
	}

	if err := s.finishTunnelJob(ctx, job, "active", "active"); err != nil {
		return err
	}

	// Reconcile edge Xray config so linked routes point to the verified loopback port
	if syncErr := s.SyncNodeConfig(ctx, edge.ID); syncErr != nil {
		slog.Warn("Tunnel active but edge Xray sync deferred to durable queue", "link", lk.Name, "error", syncErr)
		eid := edge.ID
		_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &eid, nil, "full_sync")
	}
	return nil
}

// Only fail revisions already active before a complete inventory poll began.
// Explicitly stopped links are still present and must not trigger recovery.
func (s *VPNService) checkTunnelInventory(ctx context.Context, nodeID uuid.UUID, pollStarted time.Time, statuses []agentclient.AgentTunnelStatus) error {
	if statuses == nil {
		return nil
	}
	reported := map[string]int64{}
	for _, st := range statuses {
		if st.State != "staged" {
			reported[st.LinkID] = st.Revision
		}
	}
	raw, err := json.Marshal(reported)
	if err != nil {
		return err
	}
	_, err = s.DB.Pool.Exec(ctx, `
 WITH missing AS (
     UPDATE tunnel_links l
     SET state='failed',last_health_json=jsonb_build_object('revision',l.revision,'redundancy_state','down','last_failure_class','missing_revision'),updated_at=NOW()
     WHERE l.state='active' AND l.enabled AND l.budget_stopped_at IS NULL
       AND $1 IN (l.edge_node_id,l.exit_node_id)
       AND ($2::jsonb ->> l.id::text)::bigint IS DISTINCT FROM l.revision
       AND EXISTS (SELECT 1 FROM tunnel_jobs j WHERE j.link_id=l.id
                   AND j.target_revision=l.revision AND j.state='active' AND j.updated_at < $3)
     RETURNING l.id,l.revision
 )
 UPDATE tunnel_jobs j SET state='failed', last_error='active revision missing from peer inventory',updated_at=NOW()
 FROM missing m WHERE j.link_id=m.id AND j.target_revision=m.revision AND j.state='active'
 `, nodeID, raw, pollStarted)
	return err
}

// IngestAgentTunnelStatuses updates live link telemetry, audits automatic direction switches
// (without rewriting configured mode), and accounts monthly infrastructure budgets from ONE authoritative side (iran_edge).
func (s *VPNService) IngestAgentTunnelStatuses(ctx context.Context, node *models.Node, statuses []agentclient.AgentTunnelStatus) {
	if node == nil || node.Role != "iran_edge" {
		// Sample ONE authoritative side (iran_edge) to prevent double-counting link budgets!
		return
	}
	const monthFormat = "2006-01"

	for _, st := range statuses {
		linkID, err := uuid.Parse(st.LinkID)
		if err != nil {
			continue
		}
		health := models.TunnelLinkHealth{
			Revision:         st.Revision,
			RedundancyState:  st.RedundancyState,
			ActiveDirection:  st.ActiveDirection,
			DesiredCarriers:  st.DesiredCarriers,
			LiveCarriers:     st.LiveCarriers,
			ActiveStreams:    st.ActiveStreams,
			BytesSent:        st.BytesSent,
			BytesReceived:    st.BytesReceived,
			OverheadBytes:    st.OverheadBytes,
			Reconnects:       st.Reconnects,
			Stalls:           st.Stalls,
			AgeSeconds:       st.AgeSeconds,
			RTTMs:            st.RTTMs,
			Retransmits:      st.Retransmits,
			LastSuccessAt:    st.LastSuccessAt,
			LastFailureClass: st.LastFailureClass,
			CounterEpoch:     st.CounterEpoch,
			Directions:       st.Directions,
		}
		healthBytes, _ := json.Marshal(health)

		var prevDir, name, epochMonth string
		var budgetBytes, usedBytes int64
		var stopOnCap bool
		var warnPct, resetDay int
		var warn, stop, enforceStop bool
		var warnedAt, stoppedAt *time.Time

		if st.State == "staged" || st.BytesSent < 0 || st.BytesReceived < 0 || st.OverheadBytes < 0 {
			continue
		}
		err = pgx.BeginFunc(ctx, s.DB.Pool, func(tx pgx.Tx) error {
			// Lock the link before reading its checkpoint. The two updates must
			// commit together, including across duplicate and out-of-order polls.
			err := tx.QueryRow(ctx, `
				SELECT name, observed_active_direction, budget_epoch_month, monthly_budget_bytes,
				       monthly_used_bytes, budget_stop_on_cap, budget_warn_percent, budget_warned_at, budget_stopped_at, budget_reset_day
				FROM tunnel_links WHERE id=$1 AND edge_node_id=$2 AND revision=$3 AND enabled
				  AND (state='active' OR budget_stopped_at IS NOT NULL) FOR UPDATE
			`, linkID, node.ID, st.Revision).Scan(&name, &prevDir, &epochMonth, &budgetBytes, &usedBytes, &stopOnCap, &warnPct, &warnedAt, &stoppedAt, &resetDay)
			if err != nil {
				return err
			}
			period := time.Now().UTC().AddDate(0, 0, 1-resetDay).Format(monthFormat)
			if epochMonth != period {
				usedBytes, warnedAt, stoppedAt = 0, nil, nil
			}
			total := st.BytesSent + st.BytesReceived + st.OverheadBytes
			if st.CounterEpoch != "" && total > 0 {
				var previous int64
				err = tx.QueryRow(ctx, `SELECT last_bytes FROM tunnel_budget_checkpoints WHERE link_id=$1 AND counter_epoch=$2`,
					linkID, st.CounterEpoch).Scan(&previous)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if total < previous {
					return pgx.ErrNoRows
				}
				usedBytes += total - previous
				if _, err = tx.Exec(ctx, `INSERT INTO tunnel_budget_checkpoints (link_id,counter_epoch,last_bytes)
					VALUES ($1,$2,$3) ON CONFLICT (link_id,counter_epoch) DO UPDATE SET last_bytes=EXCLUDED.last_bytes,updated_at=NOW()`,
					linkID, st.CounterEpoch, total); err != nil {
					return err
				}
			}
			now := time.Now().UTC()
			threshold := budgetBytes/100*int64(warnPct) + (budgetBytes%100*int64(warnPct)+99)/100
			warn = budgetBytes > 0 && warnedAt == nil && usedBytes >= threshold
			stop = budgetBytes > 0 && stopOnCap && stoppedAt == nil && usedBytes >= budgetBytes
			if warn {
				warnedAt = &now
			}
			if stop {
				stoppedAt = &now
			}
			enforceStop = stoppedAt != nil && st.State == "active"
			_, err = tx.Exec(ctx, `
				UPDATE tunnel_links SET observed_active_direction=$2,
				    last_switch_at=COALESCE($3,last_switch_at),
				    last_switch_reason=CASE WHEN $4<>'' THEN $4 ELSE last_switch_reason END,
				    switch_count=GREATEST(switch_count,$5), monthly_used_bytes=$6, last_health_json=$7,
				    budget_epoch_month=$8,budget_warned_at=$9,budget_stopped_at=$10,
				    state=CASE WHEN $10::timestamptz IS NOT NULL THEN 'draining' ELSE state END,
				    updated_at=NOW() WHERE id=$1
			`, linkID, st.ActiveDirection, st.LastSwitchAt, st.LastSwitchReason, st.SwitchCount, usedBytes, healthBytes, period, warnedAt, stoppedAt)
			return err
		})
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				slog.Warn("Tunnel telemetry update failed", "link", linkID, "error", err)
			}
			continue
		}
		if enforceStop {
			if err := s.Agent.TunnelAction(ctx, node, linkID.String(), "stop", nil); err != nil {
				slog.Warn("Tunnel budget stop pending retry", "link", linkID, "error", err)
			}
		}

		// Audit automatic direction switch without rewriting configured mode
		if prevDir != "" && st.ActiveDirection != "" && prevDir != st.ActiveDirection {
			s.CreateAlert(ctx, "warning", "tunnel_direction_switched", &node.ID,
				fmt.Sprintf("لینک %s به‌صورت خودکار از مسیر %s به %s تغییر جهت داد (%s)", name, prevDir, st.ActiveDirection, st.LastSwitchReason))
		}

		// Budget warning and optional stop on cap
		if budgetBytes > 0 {
			if warn {
				s.CreateAlert(ctx, "warning", "tunnel_budget_warning", &node.ID,
					fmt.Sprintf("هشدار بودجه لینک %s: مصرف ماهانه به %d%% سقف رسید", name, warnPct))
			}
			if stop {
				s.CreateAlert(ctx, "critical", "tunnel_budget_exhausted", &node.ID,
					fmt.Sprintf("بودجه ماهانه لینک %s به اتمام رسید و لینک به‌صورت خودکار متوقف شد", name))
			}
		}
	}
}
