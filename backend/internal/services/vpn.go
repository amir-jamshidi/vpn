package services

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	baseURL = s.Cfg.PublicSubBaseURL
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

func (s *VPNService) ListActiveSubscriptions(ctx context.Context) ([]models.Subscription, error) {
	rows, err := s.DB.Pool.Query(ctx, `
		SELECT id, user_id, plan_id, name, sub_token, xray_uuid, status,
		       data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
		       expires_at, max_connections, iran_direct, note, created_at, updated_at
		FROM subscriptions
		WHERE status = 'active' AND NOT EXISTS (SELECT 1 FROM users WHERE id=subscriptions.user_id AND is_banned)
		  AND (expires_at IS NULL OR expires_at > NOW())
		  AND (data_limit_bytes = 0 OR billed_used_bytes < data_limit_bytes)
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subs []models.Subscription
	for rows.Next() {
		var sub models.Subscription
		if err := rows.Scan(
			&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID,
			&sub.Status, &sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes,
			&sub.TrafficMultiplier, &sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.Note,
			&sub.CreatedAt, &sub.UpdatedAt,
		); err != nil {
			return nil, err
		}
		subs = append(subs, sub)
	}
	return subs, nil
}

func (s *VPNService) GetNodeByID(ctx context.Context, id uuid.UUID) (*models.Node, error) {
	var n models.Node
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT id, name, role, region, public_ip, domain, agent_port, agent_token,
		       xray_port, protocol, protocol_config, traffic_multiplier, upstream_node_id,
		       is_active, is_killed, status, last_seen_at, last_latency_ms,
		       cpu_percent, ram_percent, disk_percent, active_connections, total_traffic_bytes, created_at, updated_at
		FROM nodes WHERE id = $1
	`, id).Scan(
		&n.ID, &n.Name, &n.Role, &n.Region, &n.PublicIP, &n.Domain, &n.AgentPort, &n.AgentToken,
		&n.XrayPort, &n.Protocol, &n.ProtocolConfig, &n.TrafficMultiplier, &n.UpstreamNodeID,
		&n.IsActive, &n.IsKilled, &n.Status, &n.LastSeenAt, &n.LastLatencyMs,
		&n.CPUPercent, &n.RAMPercent, &n.DiskPercent, &n.ActiveConnections, &n.TotalTrafficBytes, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (s *VPNService) ListNodes(ctx context.Context, activeOnly bool) ([]models.Node, error) {
	q := `
		SELECT n.id, n.name, n.role, n.region, n.public_ip, n.domain, n.agent_port, n.agent_token,
		       n.xray_port, n.protocol, n.protocol_config, n.traffic_multiplier, n.upstream_node_id,
		       COALESCE(u.name, ''), n.is_active, n.is_killed, n.status, n.last_seen_at, n.last_latency_ms,
		       n.cpu_percent, n.ram_percent, n.disk_percent, n.active_connections, n.total_traffic_bytes, n.created_at, n.updated_at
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
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Role, &n.Region, &n.PublicIP, &n.Domain, &n.AgentPort, &n.AgentToken,
			&n.XrayPort, &n.Protocol, &n.ProtocolConfig, &n.TrafficMultiplier, &n.UpstreamNodeID,
			&n.UpstreamNodeName, &n.IsActive, &n.IsKilled, &n.Status, &n.LastSeenAt, &n.LastLatencyMs,
			&n.CPUPercent, &n.RAMPercent, &n.DiskPercent, &n.ActiveConnections, &n.TotalTrafficBytes, &n.CreatedAt, &n.UpdatedAt,
		); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func (s *VPNService) ListRoutes(ctx context.Context, activeOnly bool) ([]models.NodeRoute, error) {
	q := `
		SELECT r.id, r.name, r.iran_node_id, ir.name, ir.public_ip,
		       r.foreign_node_id, fg.name, fg.region, fg.status,
		       r.listen_port, r.traffic_multiplier, r.is_active, r.priority,
		       r.last_latency_ms, r.last_checked_at,
		       r.created_at, r.updated_at
		FROM node_routes r
		JOIN nodes ir ON r.iran_node_id = ir.id
		JOIN nodes fg ON r.foreign_node_id = fg.id
	`
	if activeOnly {
		q += ` WHERE r.is_active = TRUE AND ir.is_active = TRUE AND NOT ir.is_killed AND fg.is_active = TRUE AND NOT fg.is_killed`
	}
	q += ` ORDER BY r.priority ASC, r.created_at ASC`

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
			&rt.ListenPort, &rt.TrafficMultiplier, &rt.IsActive, &rt.Priority,
			&rt.LastLatencyMs, &rt.LastCheckedAt,
			&rt.CreatedAt, &rt.UpdatedAt,
		); err != nil {
			return nil, err
		}
		routes = append(routes, rt)
	}
	return routes, nil
}

func (s *VPNService) GetRouteByID(ctx context.Context, id uuid.UUID) (*models.NodeRoute, error) {
	var rt models.NodeRoute
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT r.id, r.name, r.iran_node_id, ir.name, ir.public_ip,
		       r.foreign_node_id, fg.name, fg.region, fg.status,
		       r.listen_port, r.traffic_multiplier, r.is_active, r.priority,
		       r.last_latency_ms, r.last_checked_at,
		       r.created_at, r.updated_at
		FROM node_routes r
		JOIN nodes ir ON r.iran_node_id = ir.id
		JOIN nodes fg ON r.foreign_node_id = fg.id
		WHERE r.id = $1
	`, id).Scan(
		&rt.ID, &rt.Name, &rt.IranNodeID, &rt.IranNodeName, &rt.IranPublicIP,
		&rt.ForeignNodeID, &rt.ForeignNodeName, &rt.ForeignRegion, &rt.ForeignStatus,
		&rt.ListenPort, &rt.TrafficMultiplier, &rt.IsActive, &rt.Priority,
		&rt.LastLatencyMs, &rt.LastCheckedAt,
		&rt.CreatedAt, &rt.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &rt, nil
}

// ProbeIranRoutes measures real TCP latency from an Iran Edge node to each of its active Foreign Exit targets.
func (s *VPNService) ProbeIranRoutes(ctx context.Context, iranNode *models.Node) {
	if iranNode.Role != "iran_edge" || iranNode.IsKilled || iranNode.Status == "offline" {
		return
	}
	routes, err := s.ListRoutes(ctx, true)
	if err != nil {
		return
	}
	type routeTarget struct {
		routeID uuid.UUID
		addr    string
	}
	var list []routeTarget
	seen := map[string]bool{}
	var targets []string
	for _, rt := range routes {
		if rt.IranNodeID != iranNode.ID {
			continue
		}
		fg, err := s.GetNodeByID(ctx, rt.ForeignNodeID)
		if err != nil {
			continue
		}
		addr := fmt.Sprintf("%s:%d", fg.PublicIP, xray.BackbonePort)
		list = append(list, routeTarget{routeID: rt.ID, addr: addr})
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
			lat := pr.LatencyMs
			if !pr.OK {
				lat = 0
			}
			_, _ = s.DB.Pool.Exec(ctx, `
				UPDATE node_routes SET last_latency_ms = $1, last_checked_at = NOW() WHERE id = $2
			`, lat, item.routeID)
		}
	}
}

// SyncNodeConfig builds and pushes the complete Xray config to a single node.
func (s *VPNService) SyncNodeConfig(ctx context.Context, nodeID uuid.UUID) error {
	node, err := s.GetNodeByID(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.IsKilled {
		return fmt.Errorf("node %s is in emergency kill-switch state", node.Name)
	}

	var upstream *models.Node
	if node.UpstreamNodeID != nil {
		upstream, err = s.GetNodeByID(ctx, *node.UpstreamNodeID)
		if err != nil {
			return fmt.Errorf("load upstream node: %w", err)
		}
	}

	var routeTargets []xray.RouteTarget
	if node.Role == "iran_edge" {
		allRoutes, rErr := s.ListRoutes(ctx, true)
		if rErr == nil {
			foreignCache := map[uuid.UUID]*models.Node{}
			for _, rt := range allRoutes {
				if rt.IranNodeID != node.ID {
					continue
				}
				fg, ok := foreignCache[rt.ForeignNodeID]
				if !ok {
					fg, err = s.GetNodeByID(ctx, rt.ForeignNodeID)
					if err != nil {
						continue
					}
					foreignCache[rt.ForeignNodeID] = fg
				}
				routeTargets = append(routeTargets, xray.RouteTarget{
					Route:   rt,
					Foreign: fg,
				})
			}
		}
	}

	subs, err := s.ListActiveSubscriptions(ctx)
	if err != nil {
		return err
	}

	cfgBytes, err := xray.BuildNodeConfig(node, upstream, subs, routeTargets...)
	if err != nil {
		return err
	}

	return s.Agent.ApplyConfig(ctx, node, cfgBytes)
}

// SyncAllIranEdgeNodes pushes updated routing config to all active, non-killed Iran Edge nodes.
func (s *VPNService) SyncAllIranEdgeNodes(ctx context.Context) {
	nodes, err := s.ListNodes(ctx, true)
	if err != nil {
		slog.Error("SyncAllIranEdgeNodes list failed", "error", err)
		return
	}
	for i := range nodes {
		n := &nodes[i]
		if n.Role != "iran_edge" || n.IsKilled || n.Status == "offline" {
			continue
		}
		if err := s.SyncNodeConfig(ctx, n.ID); err != nil {
			slog.Warn("SyncAllIranEdgeNodes failed for node", "node", n.Name, "error", err)
		}
	}
}

// BroadcastAddUser adds a subscription live across all active, non-killed nodes.
func (s *VPNService) BroadcastAddUser(ctx context.Context, sub *models.Subscription) {
	var allowed bool
	if err := s.DB.Pool.QueryRow(ctx, "SELECT NOT u.is_banned FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE s.id=$1", sub.ID).Scan(&allowed); err != nil || !allowed {
		return
	}
	nodes, err := s.ListNodes(ctx, true)
	if err != nil {
		slog.Error("BroadcastAddUser list nodes failed", "error", err)
		return
	}
	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled || n.Status == "offline" {
			continue
		}
		rc := n.ParseRealityConfig()
		if err := s.Agent.AddUser(ctx, n, sub.ID.String(), sub.XrayUUID.String(), rc.Flow); err != nil {
			slog.Warn("Live AddUser failed, falling back to full sync", "node", n.Name, "error", err)
			_ = s.SyncNodeConfig(ctx, n.ID)
		}
	}
}

// BroadcastRemoveUser removes a subscription live across all active, non-killed nodes.
func (s *VPNService) BroadcastRemoveUser(ctx context.Context, subID uuid.UUID) {
	nodes, err := s.ListNodes(ctx, true)
	if err != nil {
		slog.Error("BroadcastRemoveUser list nodes failed", "error", err)
		return
	}
	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled || n.Status == "offline" {
			continue
		}
		if err := s.Agent.RemoveUser(ctx, n, subID.String()); err != nil {
			slog.Warn("Live RemoveUser failed, falling back to full sync", "node", n.Name, "error", err)
			_ = s.SyncNodeConfig(ctx, n.ID)
		}
	}
}

// CheckNodeHealth performs an active health check against a node (including Iran -> Foreign tunnel check).
func (s *VPNService) CheckNodeHealth(ctx context.Context, node *models.Node) error {
	upstreamProbe := ""
	if node.Role == "iran_edge" && node.UpstreamNodeID != nil {
		if up, err := s.GetNodeByID(ctx, *node.UpstreamNodeID); err == nil {
			upstreamProbe = fmt.Sprintf("%s:%d", up.PublicIP, xray.BackbonePort)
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
		    updated_at = NOW()
		WHERE id = $8
	`, newStatus, now, latencyMs, cpuPct, ramPct, diskPct, activeConns, node.ID)
	if dbErr != nil {
		slog.Error("Failed updating node health", "node", node.Name, "error", dbErr)
	}

	_, _ = s.DB.Pool.Exec(ctx, `
		INSERT INTO node_health_logs (node_id, status, latency_ms, tunnel_ok, cpu_percent, ram_percent, error_message)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, node.ID, newStatus, latencyMs, tunnelOK, cpuPct, ramPct, errMsg)

	// Emit alert on meaningful state transition (ready for Telegram Bot notifications)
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

	agentErr := s.Agent.KillSwitch(ctx, node, kill)
	newStatus := "killed"
	if !kill {
		newStatus = "online"
		if agentErr != nil {
			newStatus = "offline"
		}
	}

	_, err = s.DB.Pool.Exec(ctx, `
		UPDATE nodes SET is_killed = $1, status = $2, updated_at = NOW() WHERE id = $3
	`, kill, newStatus, nodeID)
	if err != nil {
		return err
	}

	if kill {
		s.CreateAlert(ctx, "critical", "kill_switch_on", &nodeID, fmt.Sprintf("خاموش‌سازی اضطراری (Kill Switch) برای سرور %s فعال شد", node.Name))
	} else {
		s.CreateAlert(ctx, "info", "kill_switch_off", &nodeID, fmt.Sprintf("سرور %s از حالت اضطراری خارج شد", node.Name))
		if agentErr == nil {
			_ = s.SyncNodeConfig(ctx, nodeID)
		}
	}
	return agentErr
}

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
	for _, n := range nodes {
		_ = s.SetNodeKillSwitch(ctx, n.ID, kill)
	}

	if kill {
		s.CreateAlert(ctx, "critical", "global_kill_switch_on", nil, "خاموش‌سازی اضطراری کل شبکه فعال شد! "+reason)
	} else {
		s.CreateAlert(ctx, "info", "global_kill_switch_off", nil, "کل شبکه از حالت خاموش‌سازی اضطراری خارج شد")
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
	// Forward operational alerts to Telegram owner & admins if enabled
	if severity == "critical" || severity == "warning" || eventType == "node_recovered" || eventType == "kill_switch_off" {
		s.notifyTelegramAdmins(ctx, severity, message)
	}
}

func (s *VPNService) notifyTelegramAdmins(ctx context.Context, severity, message string) {
	var enabled bool
	if err := s.DB.Pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT value::text::boolean FROM system_settings WHERE key='bot_admin_alerts'), true)
		  AND COALESCE((SELECT enabled FROM bot_runtime), false)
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
		INSERT INTO bot_messages(chat, payload)
		SELECT DISTINCT chat_id, $1::jsonb
		FROM (
			SELECT owner_id AS chat_id FROM bot_runtime WHERE owner_id IS NOT NULL AND owner_id > 0
			UNION
			SELECT telegram_id AS chat_id FROM bot_admins WHERE telegram_id > 0
		) recipients
	`, payload)
}

// BuildPublicSubInfo builds both the public user panel payload and v2rayTun-compatible configs.
func (s *VPNService) BuildPublicSubInfo(ctx context.Context, sub *models.Subscription, requestBaseURL string) (*models.PublicSubInfo, string, error) {
	baseURL, brandName, _ := s.GetSubSettings(ctx)
	if baseURL == "" {
		baseURL = strings.TrimRight(requestBaseURL, "/")
	}
	subURL := fmt.Sprintf("%s/sub/%s", baseURL, sub.SubToken)

	nodes, err := s.ListNodes(ctx, true)
	if err != nil {
		return nil, "", err
	}

	// Prefer Iran edge nodes for user connections; if none exist yet, fall back to active foreign_exit nodes.
	var targetNodes []models.Node
	for _, n := range nodes {
		if n.Role == "iran_edge" && !n.IsKilled {
			targetNodes = append(targetNodes, n)
		}
	}
	if len(targetNodes) == 0 {
		for _, n := range nodes {
			if n.Role == "foreign_exit" && !n.IsKilled {
				targetNodes = append(targetNodes, n)
			}
		}
	}

	var configs []models.ConfigLink
	var uris []string
	if sub.Status == "active" {
		allowedSet := map[uuid.UUID]bool{}
		var allowedIDs []uuid.UUID
		if err := s.DB.Pool.QueryRow(ctx, `SELECT COALESCE(allowed_node_ids, '{}') FROM subscriptions WHERE id = $1`, sub.ID).Scan(&allowedIDs); err == nil {
			for _, id := range allowedIDs {
				allowedSet[id] = true
			}
		}

		activeRoutes, _ := s.ListRoutes(ctx, true)
		autoFailover := s.IsAutoFailoverEnabled(ctx)
		routesByIran := map[uuid.UUID][]models.NodeRoute{}
		for _, rt := range activeRoutes {
			if len(allowedSet) > 0 && !allowedSet[rt.IranNodeID] && !allowedSet[rt.ForeignNodeID] {
				continue
			}
			routesByIran[rt.IranNodeID] = append(routesByIran[rt.IranNodeID], rt)
		}

		for i := range targetNodes {
			n := &targetNodes[i]
			if len(allowedSet) > 0 {
				if n.Role == "iran_edge" && len(routesByIran[n.ID]) == 0 && !allowedSet[n.ID] {
					continue
				}
				if n.Role != "iran_edge" && !allowedSet[n.ID] {
					continue
				}
			}
			if n.Role == "iran_edge" && len(routesByIran[n.ID]) > 0 {
				candidates := routesByIran[n.ID]
				if autoFailover {
					var healthy []models.NodeRoute
					for _, rt := range candidates {
						if rt.ForeignStatus != "offline" && rt.ForeignStatus != "killed" {
							healthy = append(healthy, rt)
						}
					}
					if len(healthy) > 0 {
						candidates = healthy
					}
				}
				for j := range candidates {
					rt := &candidates[j]
					uri := xray.BuildVlessRealityURIWithPortAndRemark(n, sub, rt.ListenPort, rt.Name)
					configs = append(configs, models.ConfigLink{
						NodeName: rt.Name,
						Region:   rt.ForeignRegion,
						Protocol: n.Protocol,
						URI:      uri,
					})
					uris = append(uris, uri)
				}
			} else {
				uri := xray.BuildVlessRealityURI(n, sub)
				configs = append(configs, models.ConfigLink{
					NodeName: n.Name,
					Region:   n.Region,
					Protocol: n.Protocol,
					URI:      uri,
				})
				uris = append(uris, uri)
			}
		}
	}

	if configs == nil {
		configs = []models.ConfigLink{}
	}

	remaining := int64(0)
	if sub.DataLimitBytes > 0 {
		remaining = sub.DataLimitBytes - sub.BilledUsedBytes
		if remaining < 0 {
			remaining = 0
		}
	}

	rawEncoded := base64.StdEncoding.EncodeToString([]byte(strings.Join(uris, "\n")))
	v2rayTunLink := "v2raytun://import/" + url.QueryEscape(subURL)

	effectiveExpires := sub.ExpiresAt
	if frozen, frozenAt := s.GetTimeFreezeState(ctx); frozen && frozenAt != nil && sub.ExpiresAt != nil && sub.Status == "active" {
		shifted := sub.ExpiresAt.Add(time.Since(*frozenAt))
		effectiveExpires = &shifted
	}

	return &models.PublicSubInfo{
		BrandName:       brandName,
		Name:            sub.Name,
		Status:          sub.Status,
		DataLimitBytes:  sub.DataLimitBytes,
		BilledUsedBytes: sub.BilledUsedBytes,
		RemainingBytes:  remaining,
		ExpiresAt:       effectiveExpires,
		SubURL:          subURL,
		V2RayTunLink:    v2rayTunLink,
		Configs:         configs,
	}, rawEncoded, nil
}
