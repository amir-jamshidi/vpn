package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Admin struct {
	ID           uuid.UUID  `json:"id"`
	Username     string     `json:"username"`
	PasswordHash string     `json:"-"`
	Role         string     `json:"role"`
	IsActive     bool       `json:"is_active"`
	MFAEnabled   bool       `json:"mfa_enabled"`
	LastLoginAt  *time.Time `json:"last_login_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

type User struct {
	ID               uuid.UUID `json:"id"`
	DisplayName      string    `json:"display_name"`
	TelegramID       *int64    `json:"telegram_id"`
	TelegramUsername *string   `json:"telegram_username"`
	WalletBalance    int64     `json:"wallet_balance"`
	Note             string    `json:"note"`
	IsBanned         bool      `json:"is_banned"`
	SubCount         int       `json:"sub_count,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type Plan struct {
	ID                uuid.UUID `json:"id"`
	Name              string    `json:"name"`
	Description       string    `json:"description"`
	DataLimitBytes    int64     `json:"data_limit_bytes"`
	DurationDays      int       `json:"duration_days"`
	Price             int64     `json:"price"`
	StarsPrice        int64     `json:"stars_price,omitempty"`
	TrafficMultiplier float64   `json:"traffic_multiplier"`
	MaxConnections    int       `json:"max_connections"`
	IsActive          bool      `json:"is_active"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type RealityConfig struct {
	PrivateKey   string `json:"private_key,omitempty"`
	PublicKey    string `json:"public_key,omitempty"`
	ShortID      string `json:"short_id,omitempty"`
	SNI          string `json:"sni,omitempty"`
	Dest         string `json:"dest,omitempty"`
	Fingerprint  string `json:"fingerprint,omitempty"`
	Flow         string `json:"flow,omitempty"`
	BridgeUUID   string `json:"bridge_uuid,omitempty"`    // Dedicated secret for Iran -> Foreign exit tunnel auth
	CFWorkerHost string `json:"cf_worker_host,omitempty"` // Quarantined & rejected in production (P0-01)
	CFWorkerPath string `json:"cf_worker_path,omitempty"` // Quarantined & rejected in production (P0-01)
}

type Node struct {
	ID                    uuid.UUID         `json:"id"`
	Name                  string            `json:"name"`
	Role                  string            `json:"role"` // "iran_edge" | "foreign_exit"
	Region                string            `json:"region"`
	PublicIP              string            `json:"public_ip"`
	Domain                string            `json:"domain"`
	ListenBindIP          string            `json:"listen_bind_ip,omitempty"`
	AgentPort             int               `json:"agent_port"`
	AgentToken            string            `json:"agent_token,omitempty"`
	BridgeSecret          string            `json:"bridge_secret,omitempty"`
	XrayPort              int               `json:"xray_port"`
	Protocol              string            `json:"protocol"`
	ProtocolConfig        json.RawMessage   `json:"protocol_config"`
	TrafficMultiplier     float64           `json:"traffic_multiplier"`
	UpstreamNodeID        *uuid.UUID        `json:"upstream_node_id"`
	UpstreamNodeName      string            `json:"upstream_node_name,omitempty"`
	AllowDirectExit       bool              `json:"allow_direct_exit"`
	IsActive              bool              `json:"is_active"`
	IsKilled              bool              `json:"is_killed"`
	Status                string            `json:"status"` // "online" | "degraded" | "offline" | "killed"
	DesiredRevision       int64             `json:"desired_revision,omitempty"`
	AppliedRevision       int64             `json:"applied_revision,omitempty"`
	LastSyncAt            *time.Time        `json:"last_sync_at,omitempty"`
	LastSyncError         string            `json:"last_sync_error,omitempty"`
	LastSeenAt            *time.Time        `json:"last_seen_at"`
	LastLatencyMs         int               `json:"last_latency_ms"`
	CPUPercent            float64           `json:"cpu_percent"`
	RAMPercent            float64           `json:"ram_percent"`
	DiskPercent           float64           `json:"disk_percent"`
	ActiveConnections     int               `json:"active_connections"`
	TotalTrafficBytes     int64             `json:"total_traffic_bytes"`
	ConsecutiveFailures   int               `json:"consecutive_failures,omitempty"`
	ConsecutiveSuccesses  int               `json:"consecutive_successes,omitempty"`
	FailoverCooldownUntil *time.Time        `json:"failover_cooldown_until,omitempty"`
	AgentVersion          string            `json:"agent_version,omitempty"`
	XrayVersion           string            `json:"xray_version,omitempty"`
	Capabilities          AgentCapabilities `json:"capabilities,omitempty"`
	HostFingerprint       string            `json:"host_fingerprint,omitempty"`
	LastBenchmark         json.RawMessage   `json:"last_benchmark,omitempty"`
	CreatedAt             time.Time         `json:"created_at"`
	UpdatedAt             time.Time         `json:"updated_at"`
}

// RedactSecrets strips private secrets before returning Node rows in list views (P0-03).
func (n *Node) RedactSecrets() {
	n.AgentToken = ""
	n.BridgeSecret = ""
	if len(n.ProtocolConfig) > 0 {
		var rc RealityConfig
		if json.Unmarshal(n.ProtocolConfig, &rc) == nil {
			rc.PrivateKey = ""
			rc.BridgeUUID = ""
			if b, err := json.Marshal(rc); err == nil {
				n.ProtocolConfig = b
			}
		}
	}
}

type NodeRoute struct {
	ID                    uuid.UUID  `json:"id"`
	Name                  string     `json:"name"`
	IranNodeID            uuid.UUID  `json:"iran_node_id"`
	IranNodeName          string     `json:"iran_node_name,omitempty"`
	IranPublicIP          string     `json:"iran_public_ip,omitempty"`
	ForeignNodeID         uuid.UUID  `json:"foreign_node_id"`
	ForeignNodeName       string     `json:"foreign_node_name,omitempty"`
	ForeignRegion         string     `json:"foreign_region,omitempty"`
	ForeignStatus         string     `json:"foreign_status,omitempty"`
	ListenPort            int        `json:"listen_port"`
	LinkID                *uuid.UUID `json:"link_id,omitempty"`
	TrafficMultiplier     float64    `json:"traffic_multiplier"`
	IsActive              bool       `json:"is_active"`
	Priority              int        `json:"priority"`
	LastLatencyMs         int        `json:"last_latency_ms"`
	LastCheckedAt         *time.Time `json:"last_checked_at"`
	ConsecutiveFailures   int        `json:"consecutive_failures,omitempty"`
	ConsecutiveSuccesses  int        `json:"consecutive_successes,omitempty"`
	LastE2EOK             *bool      `json:"last_e2e_ok,omitempty"`
	LastE2ECheckedAt      *time.Time `json:"last_e2e_checked_at,omitempty"`
	LastE2ERevision       int64      `json:"last_e2e_revision,omitempty"`
	LastE2EDirection      string     `json:"last_e2e_direction,omitempty"`
	FailoverCooldownUntil *time.Time `json:"failover_cooldown_until,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

func (n *Node) ParseRealityConfig() RealityConfig {
	var rc RealityConfig
	if len(n.ProtocolConfig) > 0 {
		_ = json.Unmarshal(n.ProtocolConfig, &rc)
	}
	if rc.SNI == "" {
		rc.SNI = "www.microsoft.com"
	}
	if rc.Dest == "" {
		rc.Dest = rc.SNI + ":443"
	}
	if rc.Fingerprint == "" {
		rc.Fingerprint = "chrome"
	}
	if rc.Flow == "" {
		rc.Flow = "xtls-rprx-vision"
	}
	return rc
}

// EffectiveBridgeSecret returns the node's dedicated bridge secret (never falling back to node.ID).
func (n *Node) EffectiveBridgeSecret() string {
	if n.BridgeSecret != "" {
		return n.BridgeSecret
	}
	return n.ParseRealityConfig().BridgeUUID
}

type SubscriptionProfile struct {
	ID             uuid.UUID  `json:"id"`
	SubscriptionID uuid.UUID  `json:"subscription_id"`
	Name           string     `json:"name"`
	XrayUUID       uuid.UUID  `json:"xray_uuid"`
	SubToken       string     `json:"sub_token,omitempty"`
	IsActive       bool       `json:"is_active"`
	CreatedAt      time.Time  `json:"created_at"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
}

type Subscription struct {
	ID                uuid.UUID             `json:"id"`
	UserID            uuid.UUID             `json:"user_id"`
	UserDisplayName   string                `json:"user_display_name,omitempty"`
	UserBanned        bool                  `json:"user_banned,omitempty"`
	PlanID            *uuid.UUID            `json:"plan_id"`
	Name              string                `json:"name"`
	SubToken          string                `json:"sub_token"`
	XrayUUID          uuid.UUID             `json:"xray_uuid"`
	Status            string                `json:"status"`                       // "active" | "disabled" | "expired" | "limited" | "revoked"
	ProvisioningState string                `json:"provisioning_state,omitempty"` // "pending" | "ready" | "failed"
	ProvisionedAt     *time.Time            `json:"provisioned_at,omitempty"`
	DataLimitBytes    int64                 `json:"data_limit_bytes"`
	RawUsedBytes      int64                 `json:"raw_used_bytes"`
	BilledUsedBytes   int64                 `json:"billed_used_bytes"`
	TrafficMultiplier float64               `json:"traffic_multiplier"`
	ExpiresAt         *time.Time            `json:"expires_at"`
	MaxConnections    int                   `json:"max_connections"`
	LastOnlineAt      *time.Time            `json:"last_online_at"`
	OnlineIPCount     int                   `json:"online_ip_count"`
	IranDirect        bool                  `json:"iran_direct"`
	IsTrial           bool                  `json:"is_trial"`
	AllowedNodeIDs    []uuid.UUID           `json:"allowed_node_ids,omitempty"`
	Profiles          []SubscriptionProfile `json:"profiles,omitempty"`
	SupportRef        string                `json:"support_ref,omitempty"`
	Note              string                `json:"note"`
	SubURL            string                `json:"sub_url,omitempty"`
	CreatedAt         time.Time             `json:"created_at"`
	UpdatedAt         time.Time             `json:"updated_at"`
}

type NodeHealthLog struct {
	ID           int64     `json:"id"`
	NodeID       uuid.UUID `json:"node_id"`
	Status       string    `json:"status"`
	LatencyMs    int       `json:"latency_ms"`
	TunnelOK     bool      `json:"tunnel_ok"`
	CPUPercent   float64   `json:"cpu_percent"`
	RAMPercent   float64   `json:"ram_percent"`
	ErrorMessage string    `json:"error_message"`
	CheckedAt    time.Time `json:"checked_at"`
}

type AlertEvent struct {
	ID               int64      `json:"id"`
	Severity         string     `json:"severity"`
	EventType        string     `json:"event_type"`
	NodeID           *uuid.UUID `json:"node_id"`
	Message          string     `json:"message"`
	NotifiedTelegram bool       `json:"notified_telegram"`
	CreatedAt        time.Time  `json:"created_at"`
}

type TrafficLog struct {
	ID                int64      `json:"id"`
	SubscriptionID    uuid.UUID  `json:"subscription_id"`
	NodeID            *uuid.UUID `json:"node_id"`
	UplinkBytes       int64      `json:"uplink_bytes"`
	DownlinkBytes     int64      `json:"downlink_bytes"`
	RawBytes          int64      `json:"raw_bytes"`
	BilledBytes       int64      `json:"billed_bytes"`
	AppliedMultiplier float64    `json:"applied_multiplier"`
	RecordedAt        time.Time  `json:"recorded_at"`
}

type DashboardStats struct {
	TotalUsers               int          `json:"total_users"`
	TotalSubscriptions       int          `json:"total_subscriptions"`
	ActiveSubscriptions      int          `json:"active_subscriptions"`
	TotalNodes               int          `json:"total_nodes"`
	OnlineNodes              int          `json:"online_nodes"`
	KilledNodes              int          `json:"killed_nodes"`
	TotalRawTrafficBytes     int64        `json:"total_raw_traffic_bytes"`
	TotalBilledBytes         int64        `json:"total_billed_bytes"`
	IranTotalTrafficBytes    int64        `json:"iran_total_traffic_bytes"`
	ForeignTotalTrafficBytes int64        `json:"foreign_total_traffic_bytes"`
	GlobalKillSwitch         bool         `json:"global_kill_switch"`
	TimeFrozen               bool         `json:"time_frozen"`
	TimeFrozenAt             *time.Time   `json:"time_frozen_at"`
	GlobalMultiplier         float64      `json:"global_multiplier"`
	RecentAlerts             []AlertEvent `json:"recent_alerts"`
}

type SupportContact struct {
	URL   string `json:"url,omitempty"`
	Label string `json:"label,omitempty"`
	Email string `json:"email,omitempty"`
}

type PublicSubInfo struct {
	BrandName           string         `json:"brand_name"`
	Name                string         `json:"name"`
	Status              string         `json:"status"` // "active" | "pending" | "frozen" | "limited" | "expired" | "disabled" | "revoked" | "unavailable"
	EntitlementReason   string         `json:"entitlement_reason,omitempty"`
	ProvisioningState   string         `json:"provisioning_state,omitempty"`
	TimeFrozen          bool           `json:"time_frozen"`
	DataLimitBytes      int64          `json:"data_limit_bytes"`
	RawUsedBytes        int64          `json:"raw_used_bytes"`
	BilledUsedBytes     int64          `json:"billed_used_bytes"`
	RemainingBytes      int64          `json:"remaining_bytes"`
	TrafficMultiplier   float64        `json:"traffic_multiplier"`
	MaxConnections      int            `json:"max_connections"`
	ExpiresAt           *time.Time     `json:"expires_at"`
	LastSyncedAt        *time.Time     `json:"last_synced_at,omitempty"`
	SupportRef          string         `json:"support_ref,omitempty"`
	SupportContact      SupportContact `json:"support_contact,omitempty"`
	IranDirectEnabled   bool           `json:"iran_direct_enabled"`
	SubURL              string         `json:"sub_url"`
	V2RaySubURL         string         `json:"v2ray_sub_url"`
	MihomoSubURL        string         `json:"mihomo_sub_url"`
	V2RayTunLink        string         `json:"v2raytun_link"`
	HiddifyLink         string         `json:"hiddify_link"`
	ClashLink           string         `json:"clash_link"`
	UsageConventionNote string         `json:"usage_convention_note,omitempty"`
	Configs             []ConfigLink   `json:"configs"`
}

type ConfigLink struct {
	ListenerID string `json:"listener_id,omitempty"`
	NodeName   string `json:"node_name"`
	Region     string `json:"region"`
	Protocol   string `json:"protocol"`
	URI        string `json:"uri"`
}
