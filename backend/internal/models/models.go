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
	BridgeUUID   string `json:"bridge_uuid,omitempty"`   // Used for Iran -> Foreign exit tunnel auth
	CFWorkerHost string `json:"cf_worker_host,omitempty"` // Optional Cloudflare Worker host for CDN backbone relay
	CFWorkerPath string `json:"cf_worker_path,omitempty"` // Secret WebSocket path on Cloudflare Worker
}

type Node struct {
	ID                uuid.UUID       `json:"id"`
	Name              string          `json:"name"`
	Role              string          `json:"role"` // "iran_edge" | "foreign_exit"
	Region            string          `json:"region"`
	PublicIP          string          `json:"public_ip"`
	Domain            string          `json:"domain"`
	AgentPort         int             `json:"agent_port"`
	AgentToken        string          `json:"agent_token,omitempty"`
	XrayPort          int             `json:"xray_port"`
	Protocol          string          `json:"protocol"`
	ProtocolConfig    json.RawMessage `json:"protocol_config"`
	TrafficMultiplier float64         `json:"traffic_multiplier"`
	UpstreamNodeID    *uuid.UUID      `json:"upstream_node_id"`
	UpstreamNodeName  string          `json:"upstream_node_name,omitempty"`
	IsActive          bool            `json:"is_active"`
	IsKilled          bool            `json:"is_killed"`
	Status            string          `json:"status"` // "online" | "degraded" | "offline" | "killed"
	LastSeenAt        *time.Time      `json:"last_seen_at"`
	LastLatencyMs     int             `json:"last_latency_ms"`
	CPUPercent        float64         `json:"cpu_percent"`
	RAMPercent        float64         `json:"ram_percent"`
	DiskPercent       float64         `json:"disk_percent"`
	ActiveConnections int             `json:"active_connections"`
	TotalTrafficBytes int64           `json:"total_traffic_bytes"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

type NodeRoute struct {
	ID                uuid.UUID `json:"id"`
	Name              string    `json:"name"`
	IranNodeID        uuid.UUID `json:"iran_node_id"`
	IranNodeName      string    `json:"iran_node_name,omitempty"`
	IranPublicIP      string    `json:"iran_public_ip,omitempty"`
	ForeignNodeID     uuid.UUID `json:"foreign_node_id"`
	ForeignNodeName   string    `json:"foreign_node_name,omitempty"`
	ForeignRegion     string    `json:"foreign_region,omitempty"`
	ForeignStatus     string    `json:"foreign_status,omitempty"`
	ListenPort        int       `json:"listen_port"`
	TrafficMultiplier float64    `json:"traffic_multiplier"`
	IsActive          bool       `json:"is_active"`
	Priority          int        `json:"priority"`
	LastLatencyMs     int        `json:"last_latency_ms"`
	LastCheckedAt     *time.Time `json:"last_checked_at"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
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

type Subscription struct {
	ID                uuid.UUID  `json:"id"`
	UserID            uuid.UUID  `json:"user_id"`
	UserDisplayName   string     `json:"user_display_name,omitempty"`
	PlanID            *uuid.UUID `json:"plan_id"`
	Name              string     `json:"name"`
	SubToken          string     `json:"sub_token"`
	XrayUUID          uuid.UUID  `json:"xray_uuid"`
	Status            string     `json:"status"` // "active" | "disabled" | "expired" | "limited" | "revoked"
	DataLimitBytes    int64      `json:"data_limit_bytes"`
	RawUsedBytes      int64      `json:"raw_used_bytes"`
	BilledUsedBytes   int64      `json:"billed_used_bytes"`
	TrafficMultiplier float64    `json:"traffic_multiplier"`
	ExpiresAt         *time.Time `json:"expires_at"`
	MaxConnections    int        `json:"max_connections"`
	LastOnlineAt      *time.Time `json:"last_online_at"`
	OnlineIPCount     int        `json:"online_ip_count"`
	IranDirect        bool        `json:"iran_direct"`
	AllowedNodeIDs    []uuid.UUID `json:"allowed_node_ids,omitempty"`
	Note              string      `json:"note"`
	SubURL            string     `json:"sub_url,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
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
	TotalUsers           int          `json:"total_users"`
	TotalSubscriptions   int          `json:"total_subscriptions"`
	ActiveSubscriptions  int          `json:"active_subscriptions"`
	TotalNodes           int          `json:"total_nodes"`
	OnlineNodes          int          `json:"online_nodes"`
	KilledNodes          int          `json:"killed_nodes"`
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

type PublicSubInfo struct {
	BrandName       string       `json:"brand_name"`
	Name            string       `json:"name"`
	Status          string       `json:"status"`
	DataLimitBytes  int64        `json:"data_limit_bytes"`
	BilledUsedBytes int64        `json:"billed_used_bytes"`
	RemainingBytes  int64        `json:"remaining_bytes"`
	ExpiresAt       *time.Time   `json:"expires_at"`
	SubURL          string       `json:"sub_url"`
	V2RayTunLink    string       `json:"v2raytun_link"`
	Configs         []ConfigLink `json:"configs"`
}

type ConfigLink struct {
	NodeName string `json:"node_name"`
	Region   string `json:"region"`
	Protocol string `json:"protocol"`
	URI      string `json:"uri"`
}
