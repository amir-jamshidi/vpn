package services

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/agentclient"
	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/google/uuid"
)

type VPNService struct {
	DB    *database.DB
	Agent *agentclient.Client
	Cfg   *config.Config
}

func NewVPNService(db *database.DB, agent *agentclient.Client, cfg *config.Config) *VPNService {
	return &VPNService{DB: db, Agent: agent, Cfg: cfg}
}

func (s *VPNService) GetTimeFreezeState(ctx context.Context) (bool, *time.Time) {
	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'time_freeze'`).Scan(&raw); err != nil {
		return false, nil
	}
	var v struct {
		Frozen   bool       `json:"frozen"`
		FrozenAt *time.Time `json:"frozen_at"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, nil
	}
	return v.Frozen, v.FrozenAt
}

func (s *VPNService) GetGlobalKillSwitchState(ctx context.Context) bool {
	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'global_kill_switch'`).Scan(&raw); err != nil {
		return false
	}
	var v struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	return v.Enabled
}

func (s *VPNService) GetSupportContact(ctx context.Context) models.SupportContact {
	var raw []byte
	var sc models.SupportContact
	if err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'support_contact'`).Scan(&raw); err == nil {
		_ = json.Unmarshal(raw, &sc)
	}
	return sc
}

func (s *VPNService) IsAutoFailoverEnabled(ctx context.Context) bool {
	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'auto_failover'`).Scan(&raw); err != nil {
		return true
	}
	var v struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return true
	}
	return v.Enabled
}

func (s *VPNService) GetGlobalMultiplier(ctx context.Context) float64 {
	var raw []byte
	err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'global_traffic_multiplier'`).Scan(&raw)
	if err != nil {
		return 1.0
	}
	var v struct {
		Multiplier float64 `json:"multiplier"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Multiplier <= 0 {
		return 1.0
	}
	return v.Multiplier
}

func (s *VPNService) GetSubSettings(ctx context.Context) (baseURL, brandName string, updateInterval int) {
	if s.Cfg != nil {
		baseURL = s.Cfg.PublicSubBaseURL
	}
	brandName = "AtlasVPN"
	updateInterval = 12

	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'subscription_config'`).Scan(&raw); err == nil {
		var v struct {
			PublicBaseURL       string `json:"public_base_url"`
			BrandName           string `json:"brand_name"`
			UpdateIntervalHours int    `json:"update_interval_hours"`
		}
		if json.Unmarshal(raw, &v) == nil {
			if v.PublicBaseURL != "" {
				baseURL = strings.TrimRight(v.PublicBaseURL, "/")
			}
			if v.BrandName != "" {
				brandName = v.BrandName
			}
			if v.UpdateIntervalHours > 0 {
				updateInterval = v.UpdateIntervalHours
			}
		}
	}
	return
}

// LoadEntitlementSnapshot captures a consistent snapshot of system state, nodes, routes, and tunnel links for EvaluateEntitlement.
func (s *VPNService) LoadEntitlementSnapshot(ctx context.Context) (EntitlementSnapshot, error) {
	nodes, err := s.ListNodes(ctx, false)
	if err != nil {
		return EntitlementSnapshot{}, err
	}
	routes, err := s.ListRoutes(ctx, false)
	if err != nil {
		return EntitlementSnapshot{}, err
	}
	links, err := s.ListTunnelLinks(ctx)
	if err != nil {
		// Withdraw only linked routes. Unrelated revocations still need to reach Xray.
		slog.Warn("Tunnel snapshot unavailable, withholding linked routes", "error", err)
		links = nil
	}
	frozen, frozenAt := s.GetTimeFreezeState(ctx)
	return EntitlementSnapshot{
		Now:              time.Now().UTC(),
		TimeFrozen:       frozen,
		TimeFrozenAt:     frozenAt,
		GlobalKillSwitch: s.GetGlobalKillSwitchState(ctx),
		AutoFailover:     s.IsAutoFailoverEnabled(ctx),
		Nodes:            nodes,
		Routes:           routes,
		TunnelLinks:      links,
	}, nil
}

// ListActiveSubscriptions loads all candidate active subscriptions including allowed_node_ids,
// ban state, and named installation profiles, and filters them through EvaluateEntitlement.
func (s *VPNService) ListActiveSubscriptions(ctx context.Context) ([]models.Subscription, error) {
	snap, err := s.LoadEntitlementSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return s.ListActiveSubscriptionsWithSnapshot(ctx, snap)
}

func (s *VPNService) ListActiveSubscriptionsWithSnapshot(ctx context.Context, snap EntitlementSnapshot) ([]models.Subscription, error) {
	rows, err := s.DB.Pool.Query(ctx, `
		SELECT s.id, s.user_id, u.is_banned, s.plan_id, s.name, s.sub_token, s.xray_uuid,
		       s.status, COALESCE(s.provisioning_state, 'ready'),
		       s.data_limit_bytes, s.raw_used_bytes, s.billed_used_bytes, s.traffic_multiplier,
		       s.expires_at, s.max_connections, s.iran_direct, COALESCE(s.is_trial, FALSE),
		       COALESCE(s.allowed_node_ids, '{}'), COALESCE(s.support_ref, ''), s.note, s.created_at, s.updated_at
		FROM subscriptions s
		JOIN users u ON u.id = s.user_id
		WHERE s.status = 'active' AND NOT u.is_banned
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []models.Subscription
	for rows.Next() {
		var sub models.Subscription
		if err := rows.Scan(
			&sub.ID, &sub.UserID, &sub.UserBanned, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID,
			&sub.Status, &sub.ProvisioningState,
			&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
			&sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.IsTrial,
			&sub.AllowedNodeIDs, &sub.SupportRef, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
		); err != nil {
			return nil, err
		}
		candidates = append(candidates, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Load active named profiles (if any) in one query
	profilesBySub := map[uuid.UUID][]models.SubscriptionProfile{}
	if prows, perr := s.DB.Pool.Query(ctx, `
		SELECT id, subscription_id, name, xray_uuid, sub_token, is_active, created_at, revoked_at
		FROM subscription_profiles WHERE is_active = TRUE
	`); perr == nil {
		for prows.Next() {
			var p models.SubscriptionProfile
			if prows.Scan(&p.ID, &p.SubscriptionID, &p.Name, &p.XrayUUID, &p.SubToken, &p.IsActive, &p.CreatedAt, &p.RevokedAt) == nil {
				profilesBySub[p.SubscriptionID] = append(profilesBySub[p.SubscriptionID], p)
			}
		}
		prows.Close()
	}

	var active []models.Subscription
	for _, sub := range candidates {
		if ps := profilesBySub[sub.ID]; len(ps) > 0 {
			sub.Profiles = ps
		}
		dec := EvaluateEntitlement(snap, sub, true)
		if dec.Allowed {
			active = append(active, sub)
		}
	}
	return active, nil
}

func (s *VPNService) GetNodeByID(ctx context.Context, id uuid.UUID) (*models.Node, error) {
	var n models.Node
	var capsRaw []byte
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT id, name, role, region, public_ip, domain, COALESCE(listen_bind_ip, '0.0.0.0'),
		       agent_port, agent_token, COALESCE(bridge_secret, ''),
		       xray_port, protocol, protocol_config, traffic_multiplier, upstream_node_id,
		       COALESCE(allow_direct_exit, FALSE),
		       is_active, is_killed, status,
		       COALESCE(desired_revision, 0), COALESCE(applied_revision, 0), last_sync_at, COALESCE(last_sync_error, ''),
		       last_seen_at, last_latency_ms,
		       cpu_percent, ram_percent, disk_percent, active_connections, total_traffic_bytes,
		       COALESCE(consecutive_failures, 0), COALESCE(consecutive_successes, 0), failover_cooldown_until,
		       COALESCE(agent_version, ''), COALESCE(xray_version, ''), COALESCE(capabilities_json, '{}'::jsonb),
		       COALESCE(host_fingerprint, ''), COALESCE(last_benchmark_json, '{}'::jsonb),
		       created_at, updated_at
		FROM nodes WHERE id = $1
	`, id).Scan(
		&n.ID, &n.Name, &n.Role, &n.Region, &n.PublicIP, &n.Domain, &n.ListenBindIP,
		&n.AgentPort, &n.AgentToken, &n.BridgeSecret,
		&n.XrayPort, &n.Protocol, &n.ProtocolConfig, &n.TrafficMultiplier, &n.UpstreamNodeID,
		&n.AllowDirectExit,
		&n.IsActive, &n.IsKilled, &n.Status,
		&n.DesiredRevision, &n.AppliedRevision, &n.LastSyncAt, &n.LastSyncError,
		&n.LastSeenAt, &n.LastLatencyMs,
		&n.CPUPercent, &n.RAMPercent, &n.DiskPercent, &n.ActiveConnections, &n.TotalTrafficBytes,
		&n.ConsecutiveFailures, &n.ConsecutiveSuccesses, &n.FailoverCooldownUntil,
		&n.AgentVersion, &n.XrayVersion, &capsRaw, &n.HostFingerprint, &n.LastBenchmark,
		&n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if len(capsRaw) > 0 {
		_ = json.Unmarshal(capsRaw, &n.Capabilities)
	}
	return &n, nil
}

func (s *VPNService) ListNodes(ctx context.Context, activeOnly bool) ([]models.Node, error) {
	q := `
		SELECT n.id, n.name, n.role, n.region, n.public_ip, n.domain, COALESCE(n.listen_bind_ip, '0.0.0.0'),
		       n.agent_port, n.agent_token, COALESCE(n.bridge_secret, ''),
		       n.xray_port, n.protocol, n.protocol_config, n.traffic_multiplier, n.upstream_node_id,
		       COALESCE(u.name, ''), COALESCE(n.allow_direct_exit, FALSE),
		       n.is_active, n.is_killed, n.status,
		       COALESCE(n.desired_revision, 0), COALESCE(n.applied_revision, 0), n.last_sync_at, COALESCE(n.last_sync_error, ''),
		       n.last_seen_at, n.last_latency_ms,
		       n.cpu_percent, n.ram_percent, n.disk_percent, n.active_connections, n.total_traffic_bytes,
		       COALESCE(n.consecutive_failures, 0), COALESCE(n.consecutive_successes, 0), n.failover_cooldown_until,
		       COALESCE(n.agent_version, ''), COALESCE(n.xray_version, ''), COALESCE(n.capabilities_json, '{}'::jsonb),
		       COALESCE(n.host_fingerprint, ''), COALESCE(n.last_benchmark_json, '{}'::jsonb),
		       n.created_at, n.updated_at
		FROM nodes n
		LEFT JOIN nodes u ON n.upstream_node_id = u.id
	`
	if activeOnly {
		q += ` WHERE n.is_active = TRUE`
	}
	q += ` ORDER BY n.role DESC, n.created_at ASC`

	rows, err := s.DB.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []models.Node
	for rows.Next() {
		var n models.Node
		var capsRaw []byte
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Role, &n.Region, &n.PublicIP, &n.Domain, &n.ListenBindIP,
			&n.AgentPort, &n.AgentToken, &n.BridgeSecret,
			&n.XrayPort, &n.Protocol, &n.ProtocolConfig, &n.TrafficMultiplier, &n.UpstreamNodeID,
			&n.UpstreamNodeName, &n.AllowDirectExit,
			&n.IsActive, &n.IsKilled, &n.Status,
			&n.DesiredRevision, &n.AppliedRevision, &n.LastSyncAt, &n.LastSyncError,
			&n.LastSeenAt, &n.LastLatencyMs,
			&n.CPUPercent, &n.RAMPercent, &n.DiskPercent, &n.ActiveConnections, &n.TotalTrafficBytes,
			&n.ConsecutiveFailures, &n.ConsecutiveSuccesses, &n.FailoverCooldownUntil,
			&n.AgentVersion, &n.XrayVersion, &capsRaw, &n.HostFingerprint, &n.LastBenchmark,
			&n.CreatedAt, &n.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(capsRaw) > 0 {
			_ = json.Unmarshal(capsRaw, &n.Capabilities)
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func (s *VPNService) ListRoutes(ctx context.Context, activeOnly bool) ([]models.NodeRoute, error) {
	q := `
		SELECT r.id, r.name, r.iran_node_id, ir.name, ir.public_ip,
		       r.foreign_node_id, fg.name, fg.region, fg.status,
		       r.listen_port, r.link_id, r.traffic_multiplier, r.is_active, r.priority,
		       r.last_latency_ms, r.last_checked_at,
		       COALESCE(r.consecutive_failures, 0), COALESCE(r.consecutive_successes, 0),
		       r.last_e2e_ok, r.last_e2e_checked_at, COALESCE(r.last_e2e_revision, 0), COALESCE(r.last_e2e_direction, ''),
		       r.failover_cooldown_until,
		       r.created_at, r.updated_at
		FROM node_routes r
		JOIN nodes ir ON r.iran_node_id = ir.id
		JOIN nodes fg ON r.foreign_node_id = fg.id
	`
	if activeOnly {
		q += ` WHERE r.is_active = TRUE AND ir.is_active = TRUE AND NOT ir.is_killed AND fg.is_active = TRUE AND NOT fg.is_killed`
	}
	q += ` ORDER BY r.priority ASC, r.listen_port ASC, r.id ASC`

	rows, err := s.DB.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var routes []models.NodeRoute
	for rows.Next() {
		var rt models.NodeRoute
		if err := rows.Scan(
			&rt.ID, &rt.Name, &rt.IranNodeID, &rt.IranNodeName, &rt.IranPublicIP,
			&rt.ForeignNodeID, &rt.ForeignNodeName, &rt.ForeignRegion, &rt.ForeignStatus,
			&rt.ListenPort, &rt.LinkID, &rt.TrafficMultiplier, &rt.IsActive, &rt.Priority,
			&rt.LastLatencyMs, &rt.LastCheckedAt,
			&rt.ConsecutiveFailures, &rt.ConsecutiveSuccesses,
			&rt.LastE2EOK, &rt.LastE2ECheckedAt, &rt.LastE2ERevision, &rt.LastE2EDirection,
			&rt.FailoverCooldownUntil,
			&rt.CreatedAt, &rt.UpdatedAt,
		); err != nil {
			return nil, err
		}
		routes = append(routes, rt)
	}
	return OrderNodeRoutes(routes), rows.Err()
}

func (s *VPNService) GetRouteByID(ctx context.Context, id uuid.UUID) (*models.NodeRoute, error) {
	var rt models.NodeRoute
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT r.id, r.name, r.iran_node_id, ir.name, ir.public_ip,
		       r.foreign_node_id, fg.name, fg.region, fg.status,
		       r.listen_port, r.link_id, r.traffic_multiplier, r.is_active, r.priority,
		       r.last_latency_ms, r.last_checked_at,
		       COALESCE(r.consecutive_failures, 0), COALESCE(r.consecutive_successes, 0),
		       r.last_e2e_ok, r.last_e2e_checked_at, COALESCE(r.last_e2e_revision, 0), COALESCE(r.last_e2e_direction, ''),
		       r.failover_cooldown_until,
		       r.created_at, r.updated_at
		FROM node_routes r
		JOIN nodes ir ON r.iran_node_id = ir.id
		JOIN nodes fg ON r.foreign_node_id = fg.id
		WHERE r.id = $1
	`, id).Scan(
		&rt.ID, &rt.Name, &rt.IranNodeID, &rt.IranNodeName, &rt.IranPublicIP,
		&rt.ForeignNodeID, &rt.ForeignNodeName, &rt.ForeignRegion, &rt.ForeignStatus,
		&rt.ListenPort, &rt.LinkID, &rt.TrafficMultiplier, &rt.IsActive, &rt.Priority,
		&rt.LastLatencyMs, &rt.LastCheckedAt,
		&rt.ConsecutiveFailures, &rt.ConsecutiveSuccesses,
		&rt.LastE2EOK, &rt.LastE2ECheckedAt, &rt.LastE2ERevision, &rt.LastE2EDirection,
		&rt.FailoverCooldownUntil,
		&rt.CreatedAt, &rt.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &rt, nil
}

// ProbeIranRoutes measures bridge reachability for direct (unlinked) routes ONLY.
// Linked routes (including reverse-only & automatic links) are NEVER marked down just because TCP 2087
// is firewalled on the exit, nor marked healthy merely because a local loopback port accepts.
func (s *VPNService) ProbeIranRoutes(ctx context.Context, iranNode *models.Node) {
	if iranNode.Role != "iran_edge" || iranNode.IsKilled || iranNode.Status == "offline" {
		return
	}
	routes, err := s.ListRoutes(ctx, true)
	if err != nil {
		return
	}
	type routeTarget struct {
		route models.NodeRoute
		addr  string
	}
	var list []routeTarget
	seen := map[string]bool{}
	var targets []string
	for _, rt := range routes {
		if rt.IranNodeID != iranNode.ID {
			continue
		}
		// Skip TCP 2087 probing for pooled/reverse/automatic/kernel tunnel routes!
		if rt.LinkID != nil {
			continue
		}
		fg, err := s.GetNodeByID(ctx, rt.ForeignNodeID)
		if err != nil {
			continue
		}
		addr := fmt.Sprintf("%s:%d", fg.PublicIP, xray.BackbonePort)
		list = append(list, routeTarget{route: rt, addr: addr})
		if !seen[addr] {
			seen[addr] = true
			targets = append(targets, addr)
		}
	}
	if len(targets) == 0 {
		return
	}

	res, err := s.Agent.ProbeTargets(ctx, iranNode, targets)
	if err != nil {
		return
	}
	for _, item := range list {
		if pr, ok := res.Results[item.addr]; ok {
			s.RecordRouteProbeResultWithEvidence(ctx, item.route.ID, pr.OK, pr.LatencyMs, false, 0, "")
		}
	}
}

// RecordRouteProbeResult updates consecutive failure/success counters and applies hysteresis cooldowns (P1-10).
func (s *VPNService) RecordRouteProbeResult(ctx context.Context, routeID uuid.UUID, ok bool, latencyMs int, isE2E bool) {
	s.RecordRouteProbeResultWithEvidence(ctx, routeID, ok, latencyMs, isE2E, 0, "")
}

// TCP reachability must never erase a failing end-to-end verdict.
// Match the current link in the update itself so delayed reports cannot
// overwrite a newer revision or a different automatic direction.
func (s *VPNService) RecordRouteProbeResultWithEvidence(ctx context.Context, routeID uuid.UUID, ok bool, latencyMs int, isE2E bool, linkRevision int64, direction string) error {
	return s.recordRouteProbe(ctx, routeID, ok, latencyMs, isE2E, linkRevision, direction, "")
}

var ErrStaleProbe = errors.New("route, exit IP, revision or direction does not match the current path")

func (s *VPNService) RecordSyntheticProbe(ctx context.Context, routeID uuid.UUID, ok bool, latencyMs int, linkRevision int64, direction, observedExit string) error {
	if ok && observedExit == "" {
		return ErrStaleProbe
	}
	return s.recordRouteProbe(ctx, routeID, ok, latencyMs, true, linkRevision, direction, observedExit)
}

func (s *VPNService) recordRouteProbe(ctx context.Context, routeID uuid.UUID, ok bool, latencyMs int, isE2E bool, linkRevision int64, direction, observedExit string) error {
	tag, err := s.DB.Pool.Exec(ctx, `
		UPDATE node_routes r SET
		last_latency_ms=CASE WHEN $2 THEN $3 ELSE 0 END,
		last_checked_at=NOW(),
		consecutive_failures=CASE WHEN NOT $2 THEN consecutive_failures+1
		WHEN $4 OR COALESCE(last_e2e_ok,TRUE) THEN 0 ELSE consecutive_failures END,
		consecutive_successes=CASE WHEN $2 AND ($4 OR COALESCE(last_e2e_ok,TRUE)) THEN consecutive_successes+1 ELSE 0 END,
		last_e2e_ok=CASE WHEN $4 THEN $2 ELSE last_e2e_ok END,
		last_e2e_checked_at=CASE WHEN $4 THEN NOW() ELSE last_e2e_checked_at END,
		last_e2e_revision=CASE WHEN $4 THEN $5 ELSE last_e2e_revision END,
		last_e2e_direction=CASE WHEN $4 THEN $6 ELSE last_e2e_direction END,
		failover_cooldown_until=CASE
		WHEN NOT $2 AND consecutive_failures+1>=2 THEN NOW()+interval '5 minutes'
		WHEN $2 AND ($4 OR COALESCE(last_e2e_ok,TRUE)) AND consecutive_successes+1>=2 THEN NULL
		ELSE failover_cooldown_until END
		WHERE r.id=$1 AND (NOT $4 OR (
		(NOT $2 OR $7='' OR EXISTS (SELECT 1 FROM nodes n WHERE n.id=r.foreign_node_id AND n.public_ip=$7))
		AND ((r.link_id IS NULL AND $5=0 AND $6 IN ('','direct'))
		OR EXISTS (SELECT 1 FROM tunnel_links l WHERE l.id=r.link_id
		AND l.revision=$5 AND l.state='active' AND l.enabled AND l.budget_stopped_at IS NULL
		AND l.edge_node_id=r.iran_node_id AND l.exit_node_id=r.foreign_node_id
		AND $6 IN ('forward','reverse')
		AND $6=CASE WHEN l.mode='automatic' THEN l.observed_active_direction ELSE l.mode END))
		))
		`, routeID, ok, latencyMs, isE2E, linkRevision, direction, observedExit)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStaleProbe
	}
	return nil
}

// SyncNodeConfig builds a fail-closed, per-inbound-filtered Xray config using EvaluateEntitlement
// and pushes it to the node with revision tracking and tombstone acknowledgment (P0-04 & P0-05).
func (s *VPNService) SyncNodeConfig(ctx context.Context, nodeID uuid.UUID) error {
	node, err := s.GetNodeByID(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.IsKilled {
		return fmt.Errorf("node %s is in emergency kill-switch state", node.Name)
	}

	snap, err := s.LoadEntitlementSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("load entitlement snapshot: %w", err)
	}
	// When pushing full configs, include all non-killed active routes even if temporarily degraded
	// so clients retain configured alternates while failover hides unhealthy ones in feeds.
	snap.AutoFailover = false

	nodeByID := map[uuid.UUID]*models.Node{}
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		nodeByID[n.ID] = n
	}

	var upstream *models.Node
	if node.UpstreamNodeID != nil {
		up, ok := nodeByID[*node.UpstreamNodeID]
		if !ok {
			return fmt.Errorf("upstream node %s not found in snapshot", node.UpstreamNodeID.String())
		}
		if !up.IsActive || up.IsKilled {
			return fmt.Errorf("upstream node %s is inactive or killed (fail-closed)", up.Name)
		}
		upstream = up
	}

	linkByID := map[uuid.UUID]*models.TunnelLink{}
	for i := range snap.TunnelLinks {
		lk := &snap.TunnelLinks[i]
		linkByID[lk.ID] = lk
	}

	var routeTargets []xray.RouteTarget
	if node.Role == "iran_edge" {
		ordered, tagMap := RouteInboundTags(snap.Routes, node.ID, nodeByID)
		for _, rt := range ordered {
			fg := nodeByID[rt.ForeignNodeID]
			if fg == nil || !fg.IsActive || fg.IsKilled {
				continue
			}
			target := xray.RouteTarget{
				Route:      rt,
				Foreign:    fg,
				InboundTag: tagMap[rt.ID],
			}
			if rt.LinkID != nil {
				if lk, ok := linkByID[*rt.LinkID]; ok {
					target.Link = lk
					if lk.Mode == models.TunnelModeKernel {
						var opts models.TunnelConfigOptions
						_ = json.Unmarshal(lk.ConfigOptions, &opts)
						target.TunnelDialAddr = opts.KernelSubnetCIDR
						target.TunnelDialPort = xray.BackbonePort
					} else {
						target.TunnelDialAddr = "127.0.0.1"
						target.TunnelDialPort = lk.LoopbackPort
					}
				}
			}
			routeTargets = append(routeTargets, target)
		}
	}

	subs, err := s.ListActiveSubscriptionsWithSnapshot(ctx, snap)
	if err != nil {
		return err
	}

	// Build authoritative per-inbound client lists from EvaluateEntitlement (P0-04).
	rc := node.ParseRealityConfig()
	perInbound := map[string][]xray.XrayClient{}
	var iranDirectEmails []string
	var provisionedSubIDs []uuid.UUID

	for _, sub := range subs {
		dec := EvaluateEntitlement(snap, sub, true)
		if !dec.Allowed {
			continue
		}
		matchedOnThisNode := false
		for _, ar := range dec.PermittedRoutes {
			if ar.EntryNode == nil || ar.EntryNode.ID != node.ID {
				continue
			}
			matchedOnThisNode = true
			if len(sub.Profiles) > 0 {
				for _, prof := range sub.Profiles {
					if !prof.IsActive {
						continue
					}
					perInbound[ar.InboundTag] = append(perInbound[ar.InboundTag], xray.XrayClient{
						ID:    prof.XrayUUID.String(),
						Email: sub.ID.String(),
						Flow:  rc.Flow,
					})
				}
			} else {
				perInbound[ar.InboundTag] = append(perInbound[ar.InboundTag], xray.XrayClient{
					ID:    sub.XrayUUID.String(),
					Email: sub.ID.String(),
					Flow:  rc.Flow,
				})
			}
		}
		if matchedOnThisNode {
			provisionedSubIDs = append(provisionedSubIDs, sub.ID)
			if dec.IranDirect && node.Role == "iran_edge" {
				iranDirectEmails = append(iranDirectEmails, sub.ID.String())
			}
		}
	}

	cfgBytes, err := xray.BuildNodeConfigWithOptions(node, upstream, subs, xray.BuildOptions{
		PerInboundClients: perInbound,
		IranDirectEmails:  iranDirectEmails,
	}, routeTargets...)
	if err != nil {
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE nodes SET last_sync_error = $1, updated_at = NOW() WHERE id = $2`, err.Error(), node.ID)
		return err
	}

	targetRev := node.DesiredRevision
	if targetRev <= node.AppliedRevision {
		targetRev = node.AppliedRevision + 1
	}

	if err := s.Agent.ApplyConfigWithRevision(ctx, node, cfgBytes, targetRev); err != nil {
		_, _ = s.DB.Pool.Exec(ctx, `UPDATE nodes SET last_sync_error = $1, updated_at = NOW() WHERE id = $2`, err.Error(), node.ID)
		return err
	}

	_, _ = s.DB.Pool.Exec(ctx, `
		UPDATE nodes
		SET applied_revision = GREATEST(applied_revision, $1),
		    desired_revision = GREATEST(desired_revision, $1),
		    last_sync_at = NOW(),
		    last_sync_error = '',
		    updated_at = NOW()
		WHERE id = $2
	`, targetRev, node.ID)

	// Acknowledge all pending revocation tombstones for this node now that full authoritative config is live.
	_, _ = s.DB.Pool.Exec(ctx, `
		UPDATE subscription_tombstones SET acked_at = NOW()
		WHERE node_id = $1 AND acked_at IS NULL
	`, node.ID)

	// Mark pending subscriptions that were provisioned on at least one authorized usable route as 'ready' (P0-05).
	if len(provisionedSubIDs) > 0 {
		_, _ = s.DB.Pool.Exec(ctx, `
			UPDATE subscriptions
			SET provisioning_state = 'ready',
			    provisioned_at = COALESCE(provisioned_at, NOW()),
			    updated_at = NOW()
			WHERE id = ANY($1) AND provisioning_state = 'pending'
		`, provisionedSubIDs)
	}

	return nil
}

// SyncAllIranEdgeNodes queues durable full sync jobs for all active Iran Edge nodes.
func (s *VPNService) SyncAllIranEdgeNodes(ctx context.Context) {
	nodes, err := s.ListNodes(ctx, true)
	if err != nil {
		slog.Error("SyncAllIranEdgeNodes list failed", "error", err)
		return
	}
	for i := range nodes {
		n := &nodes[i]
		if n.Role != "iran_edge" || n.IsKilled {
			continue
		}
		if err := s.SyncNodeConfig(ctx, n.ID); err != nil {
			slog.Warn("SyncAllIranEdgeNodes immediate sync deferred to durable queue", "node", n.Name, "error", err)
			id := n.ID
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, nil, "full_sync")
		}
	}
}

// BroadcastAddUser installs a subscription ONLY on the exact inbound listeners authorized by EvaluateEntitlement (P0-04).
// Any failure is recorded in the durable node_sync_jobs queue rather than silently dropped (P0-05).
func (s *VPNService) BroadcastAddUser(ctx context.Context, sub *models.Subscription) {
	snap, err := s.LoadEntitlementSnapshot(ctx)
	if err != nil {
		slog.Error("BroadcastAddUser load snapshot failed", "error", err)
		return
	}
	snap.AutoFailover = false

	// Reload fresh subscription row including allowed_node_ids & ban state
	var fresh models.Subscription
	err = s.DB.Pool.QueryRow(ctx, `
		SELECT s.id, s.user_id, u.is_banned, s.name, s.sub_token, s.xray_uuid, s.status,
		       COALESCE(s.provisioning_state, 'ready'), s.data_limit_bytes, s.raw_used_bytes,
		       s.billed_used_bytes, s.traffic_multiplier, s.expires_at, s.max_connections,
		       s.iran_direct, COALESCE(s.allowed_node_ids, '{}'), s.created_at
		FROM subscriptions s JOIN users u ON u.id = s.user_id WHERE s.id = $1
	`, sub.ID).Scan(
		&fresh.ID, &fresh.UserID, &fresh.UserBanned, &fresh.Name, &fresh.SubToken, &fresh.XrayUUID, &fresh.Status,
		&fresh.ProvisioningState, &fresh.DataLimitBytes, &fresh.RawUsedBytes,
		&fresh.BilledUsedBytes, &fresh.TrafficMultiplier, &fresh.ExpiresAt, &fresh.MaxConnections,
		&fresh.IranDirect, &fresh.AllowedNodeIDs, &fresh.CreatedAt,
	)
	if err != nil {
		return
	}

	dec := EvaluateEntitlement(snap, fresh, true)
	if !dec.Allowed {
		return
	}

	tagsByNode := map[uuid.UUID][]string{}
	nodeByID := map[uuid.UUID]*models.Node{}
	for _, ar := range dec.PermittedRoutes {
		if ar.EntryNode == nil {
			continue
		}
		nodeByID[ar.EntryNode.ID] = ar.EntryNode
		tagsByNode[ar.EntryNode.ID] = append(tagsByNode[ar.EntryNode.ID], ar.InboundTag)
	}

	anyAcked := false
	for nodeID, tags := range tagsByNode {
		n := nodeByID[nodeID]
		if n.IsKilled || n.Status == "offline" {
			id := n.ID
			subID := fresh.ID
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, &subID, "add_user")
			continue
		}
		rc := n.ParseRealityConfig()
		if err := s.Agent.AddUserToInbounds(ctx, n, fresh.ID.String(), fresh.XrayUUID.String(), rc.Flow, tags); err != nil {
			slog.Warn("Live AddUserToInbounds failed, enqueueing durable sync", "node", n.Name, "error", err)
			id := n.ID
			subID := fresh.ID
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, &subID, "full_sync")
		} else {
			anyAcked = true
		}
	}

	if anyAcked {
		_, _ = s.DB.Pool.Exec(ctx, `
			UPDATE subscriptions
			SET provisioning_state = 'ready', provisioned_at = COALESCE(provisioned_at, NOW()), updated_at = NOW()
			WHERE id = $1 AND provisioning_state = 'pending'
		`, fresh.ID)
	}
}

// BroadcastRemoveUser removes a subscription across all active nodes and records durable sync jobs
// for any node that cannot immediately acknowledge (P0-05).
func (s *VPNService) BroadcastRemoveUser(ctx context.Context, subID uuid.UUID) {
	nodes, err := s.ListNodes(ctx, true)
	if err != nil {
		slog.Error("BroadcastRemoveUser list nodes failed", "error", err)
		return
	}
	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled {
			continue
		}
		if n.Status == "offline" {
			id := n.ID
			sid := subID
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, &sid, "remove_user")
			continue
		}
		if err := s.Agent.RemoveUser(ctx, n, subID.String()); err != nil {
			slog.Warn("Live RemoveUser failed, enqueueing durable sync", "node", n.Name, "error", err)
			id := n.ID
			sid := subID
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, &sid, "full_sync")
		} else {
			_, _ = s.DB.Pool.Exec(ctx, `
				UPDATE subscription_tombstones SET acked_at = NOW()
				WHERE subscription_id = $1 AND node_id = $2 AND acked_at IS NULL
			`, subID, n.ID)
		}
	}
}

// CheckNodeHealth performs an active health check against a node (including Iran -> Foreign tunnel check)
// and detects revision drift to trigger automatic reconciliation on reconnect (P0-05).
func (s *VPNService) CheckNodeHealth(ctx context.Context, node *models.Node) error {
	upstreamProbe := ""
	if node.Role == "iran_edge" && node.UpstreamNodeID != nil {
		// Only probe legacy TCP 2087 if edge is not exclusively using linked tunnel routes.
		var linkedCount, directCount int
		_ = s.DB.Pool.QueryRow(ctx, `
			SELECT COUNT(*) FILTER (WHERE link_id IS NOT NULL), COUNT(*) FILTER (WHERE link_id IS NULL)
			FROM node_routes WHERE iran_node_id = $1 AND is_active = TRUE
		`, node.ID).Scan(&linkedCount, &directCount)
		if linkedCount == 0 || directCount > 0 {
			if up, err := s.GetNodeByID(ctx, *node.UpstreamNodeID); err == nil {
				upstreamProbe = fmt.Sprintf("%s:%d", up.PublicIP, xray.BackbonePort)
			}
		}
	}

	prevStatus := node.Status
	start := time.Now()
	res, err := s.Agent.Health(ctx, node, upstreamProbe)
	latencyMs := int(time.Since(start).Milliseconds())

	newStatus := "online"
	tunnelOK := true
	errMsg := ""
	var cpuPct, ramPct, diskPct float64
	var activeConns int
	var reportedRev int64

	if err != nil {
		newStatus = "offline"
		tunnelOK = false
		errMsg = err.Error()
		if node.IsKilled {
			newStatus = "killed"
		}
	} else {
		cpuPct = res.CPUPercent
		ramPct = res.RAMPercent
		diskPct = res.DiskPercent
		activeConns = res.ActiveConnections
		tunnelOK = res.TunnelOK
		reportedRev = res.AppliedRevision
		if res.TunnelLatencyMs > 0 {
			latencyMs = res.TunnelLatencyMs
		}

		if res.Killed || node.IsKilled {
			newStatus = "killed"
		} else if !res.XrayRunning || (upstreamProbe != "" && !res.TunnelOK) {
			newStatus = "degraded"
			errMsg = res.TunnelError
			if !res.XrayRunning {
				errMsg = "xray process is not running"
			}
		}
	}

	now := time.Now()
	_, dbErr := s.DB.Pool.Exec(ctx, `
		UPDATE nodes
		SET status = $1,
		    last_seen_at = CASE WHEN $1 != 'offline' THEN $2 ELSE last_seen_at END,
		    last_latency_ms = $3,
		    cpu_percent = $4,
		    ram_percent = $5,
		    disk_percent = $6,
		    active_connections = $7,
		    consecutive_failures = CASE WHEN $1 IN ('offline', 'degraded') THEN consecutive_failures + 1 ELSE 0 END,
		    consecutive_successes = CASE WHEN $1 = 'online' THEN consecutive_successes + 1 ELSE 0 END,
		    failover_cooldown_until = CASE
		        WHEN $1 IN ('offline', 'degraded') AND consecutive_failures + 1 >= 2 THEN NOW() + interval '5 minutes'
		        WHEN $1 = 'online' AND consecutive_successes + 1 >= 2 THEN NULL
		        ELSE failover_cooldown_until
		    END,
		    updated_at = NOW()
		WHERE id = $8
	`, newStatus, now, latencyMs, cpuPct, ramPct, diskPct, activeConns, node.ID)
	if dbErr != nil {
		slog.Error("Failed updating node health", "node", node.Name, "error", dbErr)
	}
	if err == nil && res != nil {
		capsBytes, _ := json.Marshal(res.Capabilities)
		_, _ = s.DB.Pool.Exec(ctx, `
			UPDATE nodes
			SET agent_version = CASE WHEN $1 <> '' THEN $1 ELSE agent_version END,
			    xray_version = CASE WHEN $2 <> '' THEN $2 ELSE xray_version END,
			    capabilities_json = CASE WHEN $3::text <> '{}' THEN $3::jsonb ELSE capabilities_json END,
			    host_fingerprint = CASE WHEN $4 <> '' THEN $4 ELSE host_fingerprint END
			WHERE id = $5
		`, res.AgentVersion, res.XrayVersion, string(capsBytes), res.Capabilities.HostFingerprint, node.ID)
		if res.Capabilities.TunnelEngine && !node.IsKilled && !res.Killed {
			if inventoryErr := s.checkTunnelInventory(ctx, node.ID, start, res.Tunnels); inventoryErr != nil {
				slog.Warn("Tunnel inventory check failed", "node", node.ID, "error", inventoryErr)
			}
		}
		if len(res.Tunnels) > 0 {
			s.IngestAgentTunnelStatuses(ctx, node, res.Tunnels)
		}
	}

	_, _ = s.DB.Pool.Exec(ctx, `
		INSERT INTO node_health_logs (node_id, status, latency_ms, tunnel_ok, cpu_percent, ram_percent, error_message)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, node.ID, newStatus, latencyMs, tunnelOK, cpuPct, ramPct, errMsg)

	// Reconcile automatically when a node comes back online or has drifted revision / pending tombstones (P0-05).
	if err == nil && !node.IsKilled && !res.Killed {
		if prevStatus == "offline" || (node.DesiredRevision > 0 && reportedRev < node.DesiredRevision) {
			id := node.ID
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, nil, "full_sync")
		}
	}
	// If DB says killed but reconnected agent is NOT killed, enqueue immediate durable kill_on!
	if err == nil && node.IsKilled && !res.Killed {
		id := node.ID
		_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &id, nil, "kill_on")
	}

	if prevStatus != newStatus && prevStatus != "" {
		switch newStatus {
		case "offline":
			s.CreateAlert(ctx, "critical", "node_down", &node.ID, fmt.Sprintf("سرور %s (%s) از دسترس خارج شد: %s", node.Name, node.PublicIP, errMsg))
		case "degraded":
			s.CreateAlert(ctx, "warning", "node_degraded", &node.ID, fmt.Sprintf("سرور %s در وضعیت ناپایدار قرار گرفت: %s", node.Name, errMsg))
		case "online":
			if prevStatus == "offline" || prevStatus == "degraded" {
				s.CreateAlert(ctx, "info", "node_recovered", &node.ID, fmt.Sprintf("سرور %s دوباره آنلاین و پایدار شد (پینگ %dms)", node.Name, latencyMs))
			}
		}
	}

	return err
}

func (s *VPNService) SetNodeKillSwitch(ctx context.Context, nodeID uuid.UUID, kill bool) error {
	node, err := s.GetNodeByID(ctx, nodeID)
	if err != nil {
		return err
	}

	// Persist kill state in DB first so feeds and entitlements fail closed immediately!
	newStatus := "killed"
	if !kill {
		newStatus = "offline" // Require fresh config sync & health verification before marking online (P0-05).
	}
	_, err = s.DB.Pool.Exec(ctx, `
		UPDATE nodes SET is_killed = $1, status = $2, updated_at = NOW() WHERE id = $3
	`, kill, newStatus, nodeID)
	if err != nil {
		return err
	}

	agentErr := s.Agent.KillSwitch(ctx, node, kill)
	if agentErr != nil {
		// Queue durable kill_on / kill_off job so unreachable node converges on reconnect (P0-05).
		action := "kill_on"
		if !kill {
			action = "kill_off"
		}
		_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &nodeID, nil, action)
	} else if !kill {
		// Require fresh authoritative sync before republishing as online (P0-05).
		if syncErr := s.SyncNodeConfig(ctx, nodeID); syncErr != nil {
			agentErr = syncErr
			_ = EnqueueSyncJobTx(ctx, s.DB.Pool, &nodeID, nil, "full_sync")
		} else {
			_, _ = s.DB.Pool.Exec(ctx, `UPDATE nodes SET status = 'online', updated_at = NOW() WHERE id = $1`, nodeID)
		}
	}

	if kill {
		s.CreateAlert(ctx, "critical", "kill_switch_on", &nodeID, fmt.Sprintf("خاموش‌سازی اضطراری (Kill Switch) برای سرور %s فعال شد", node.Name))
	} else {
		s.CreateAlert(ctx, "info", "kill_switch_off", &nodeID, fmt.Sprintf("سرور %s از حالت اضطراری خارج شد", node.Name))
	}
	return agentErr
}

// SetGlobalKillSwitch applies kill/restore across every node and surfaces any per-node failures
// instead of silently discarding them (P0-05).
func (s *VPNService) SetGlobalKillSwitch(ctx context.Context, kill bool, reason string) error {
	val, _ := json.Marshal(map[string]any{"enabled": kill, "reason": reason})
	_, err := s.DB.Pool.Exec(ctx, `
		INSERT INTO system_settings (key, value, updated_at)
		VALUES ('global_kill_switch', $1, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, val)
	if err != nil {
		return err
	}

	nodes, err := s.ListNodes(ctx, false)
	if err != nil {
		return err
	}
	var failedNodes []string
	for _, n := range nodes {
		if nerr := s.SetNodeKillSwitch(ctx, n.ID, kill); nerr != nil {
			failedNodes = append(failedNodes, fmt.Sprintf("%s (%v)", n.Name, nerr))
		}
	}

	if kill {
		s.CreateAlert(ctx, "critical", "global_kill_switch_on", nil, "خاموش‌سازی اضطراری کل شبکه فعال شد! "+reason)
	} else {
		s.CreateAlert(ctx, "info", "global_kill_switch_off", nil, "کل شبکه از حالت خاموش‌سازی اضطراری خارج شد")
	}
	if len(failedNodes) > 0 {
		return fmt.Errorf("pending convergence on %d node(s): %s", len(failedNodes), strings.Join(failedNodes, "; "))
	}
	return nil
}

func (s *VPNService) CreateAlert(ctx context.Context, severity, eventType string, nodeID *uuid.UUID, message string) {
	_, err := s.DB.Pool.Exec(ctx, `
		INSERT INTO alert_events (severity, event_type, node_id, message)
		VALUES ($1, $2, $3, $4)
	`, severity, eventType, nodeID, message)
	if err != nil {
		slog.Error("Failed to create alert", "error", err)
	}
	if severity == "critical" || severity == "warning" || eventType == "node_recovered" || eventType == "kill_switch_off" {
		s.notifyTelegramAdmins(ctx, severity, message)
	}
}

func (s *VPNService) notifyTelegramAdmins(ctx context.Context, severity, message string) {
	var enabled bool
	if err := s.DB.Pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT value::text::boolean FROM system_settings WHERE key='bot_admin_alerts'), true)
		  AND COALESCE((SELECT enabled AND COALESCE(bot_mode, 'disabled') <> 'disabled' FROM bot_runtime), false)
	`).Scan(&enabled); err != nil || !enabled {
		return
	}
	icon := "ℹ️"
	switch severity {
	case "critical":
		icon = "🚨"
	case "warning":
		icon = "⚠️"
	}
	payload, err := json.Marshal(map[string]any{
		"Text": fmt.Sprintf("%s هشدار سیستم\n%s", icon, message),
	})
	if err != nil {
		return
	}
	_, _ = s.DB.Pool.Exec(ctx, `
		INSERT INTO bot_messages(chat, payload, priority)
		SELECT DISTINCT chat_id, $1::jsonb, 2
		FROM (
			SELECT owner_id AS chat_id FROM bot_runtime WHERE owner_id IS NOT NULL AND owner_id > 0
			UNION
			SELECT telegram_id AS chat_id FROM bot_admins WHERE telegram_id > 0
		) recipients
	`, payload)
}

// PublicSubFeeds bundles all outputs from the single authorized route model (P1-08).
type PublicSubFeeds struct {
	Info        *models.PublicSubInfo
	Decision    EntitlementDecision
	V2RayBase64 string
	MihomoYAML  string
}

// BuildPublicSubFeeds builds the portal payload, VLESS Base64 feed, and Mihomo YAML feed
// from one consistent EvaluateEntitlement decision (P0-04, P0-06, P1-08).
func (s *VPNService) BuildPublicSubFeeds(ctx context.Context, sub *models.Subscription, canonicalBaseURL string) (*PublicSubFeeds, error) {
	baseURL, brandName, _ := s.GetSubSettings(ctx)
	if baseURL == "" {
		baseURL = strings.TrimRight(canonicalBaseURL, "/")
	}
	if baseURL == "" {
		return nil, errors.New("public subscription base URL is not configured")
	}

	snap, err := s.LoadEntitlementSnapshot(ctx)
	if err != nil {
		return nil, err
	}

	// Ensure allowed_node_ids is loaded accurately (fail closed if DB lookup fails).
	var allowedIDs []uuid.UUID
	restrictionOK := true
	if err := s.DB.Pool.QueryRow(ctx, `SELECT COALESCE(allowed_node_ids, '{}') FROM subscriptions WHERE id = $1`, sub.ID).Scan(&allowedIDs); err != nil {
		restrictionOK = false
	} else {
		sub.AllowedNodeIDs = allowedIDs
	}

	dec := EvaluateEntitlement(snap, *sub, restrictionOK)
	subURL := fmt.Sprintf("%s/sub/%s", baseURL, sub.SubToken)
	v2rayURL := subURL + "?format=v2ray"
	mihomoURL := subURL + "?format=mihomo"

	var configs []models.ConfigLink
	var uris []string
	var mihomoEntries []xray.MihomoProxyEntry
	var lastSynced *time.Time

	if dec.Allowed {
		for _, ar := range dec.PermittedRoutes {
			if ar.EntryNode == nil {
				continue
			}
			if ar.EntryNode.LastSyncAt != nil && (lastSynced == nil || ar.EntryNode.LastSyncAt.After(*lastSynced)) {
				t := *ar.EntryNode.LastSyncAt
				lastSynced = &t
			}
			uri := xray.BuildVlessRealityURIWithCredential(ar.EntryNode, sub.XrayUUID.String(), ar.ListenPort, ar.DisplayName)
			configs = append(configs, models.ConfigLink{
				ListenerID: ar.ListenerID,
				NodeName:   ar.DisplayName,
				Region:     ar.Region,
				Protocol:   ar.EntryNode.Protocol,
				URI:        uri,
			})
			uris = append(uris, uri)
			mihomoEntries = append(mihomoEntries, xray.NewMihomoProxyEntry(ar.EntryNode, sub.XrayUUID.String(), ar.ListenPort, ar.DisplayName))
		}
	}

	if configs == nil {
		configs = []models.ConfigLink{}
	}

	rawEncoded := base64.StdEncoding.EncodeToString([]byte(strings.Join(uris, "\n")))
	mihomoYAML := ""
	if len(mihomoEntries) > 0 {
		mihomoYAML = xray.BuildMihomoYAML(brandName, mihomoEntries)
	}

	v2rayTunLink := "v2raytun://import/" + url.QueryEscape(v2rayURL)
	hiddifyLink := "hiddify://import/" + url.QueryEscape(v2rayURL) + "#" + url.PathEscape(brandName)
	clashLink := "clash://install-config?url=" + url.QueryEscape(mihomoURL) + "&name=" + url.QueryEscape(brandName)

	info := &models.PublicSubInfo{
		BrandName:           brandName,
		Name:                sub.Name,
		Status:              dec.EffectiveStatus,
		EntitlementReason:   dec.Reason,
		ProvisioningState:   sub.ProvisioningState,
		TimeFrozen:          snap.TimeFrozen,
		DataLimitBytes:      dec.DataLimitBytes,
		RawUsedBytes:        dec.RawUsedBytes,
		BilledUsedBytes:     dec.BilledUsedBytes,
		RemainingBytes:      dec.RemainingBytes,
		TrafficMultiplier:   sub.TrafficMultiplier,
		MaxConnections:      sub.MaxConnections,
		ExpiresAt:           dec.EffectiveExpiresAt,
		LastSyncedAt:        lastSynced,
		SupportRef:          sub.SupportRef,
		SupportContact:      s.GetSupportContact(ctx),
		IranDirectEnabled:   dec.IranDirect,
		SubURL:              subURL,
		V2RaySubURL:         v2rayURL,
		MihomoSubURL:        mihomoURL,
		V2RayTunLink:        v2rayTunLink,
		HiddifyLink:         hiddifyLink,
		ClashLink:           clashLink,
		UsageConventionNote: "مجموع مصرف محاسبه‌شده (آپلود + دانلود × ضریب) در فیلد download هدر Subscription-Userinfo گزارش می‌شود.",
		Configs:             configs,
	}

	return &PublicSubFeeds{
		Info:        info,
		Decision:    dec,
		V2RayBase64: rawEncoded,
		MihomoYAML:  mihomoYAML,
	}, nil
}

// BuildPublicSubInfo preserves backward compatibility for callers expecting (*PublicSubInfo, rawBase64, error).
func (s *VPNService) BuildPublicSubInfo(ctx context.Context, sub *models.Subscription, requestBaseURL string) (*models.PublicSubInfo, string, error) {
	feeds, err := s.BuildPublicSubFeeds(ctx, sub, requestBaseURL)
	if err != nil {
		return nil, "", err
	}
	return feeds.Info, feeds.V2RayBase64, nil
}
