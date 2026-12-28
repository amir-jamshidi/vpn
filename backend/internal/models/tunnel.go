package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Tunnel modes, presets, transports, and kernel encapsulations.
const (
	TunnelModeForward   = "forward"
	TunnelModeReverse   = "reverse"
	TunnelModeAutomatic = "automatic"
	TunnelModeKernel    = "kernel"

	TunnelPresetBalanced        = "balanced"
	TunnelPresetLowLatency      = "low_latency"
	TunnelPresetHighConcurrency = "high_concurrency"
	TunnelPresetThroughput      = "throughput"

	TransportTLS     = "tls"
	TransportWS      = "ws"
	TransportGRPC    = "grpc"
	TransportTCP     = "tcp"
	TransportQUIC    = "quic"
	TransportKCP     = "kcp"
	TransportSSH     = "ssh"
	TransportStealth = "stealth"
	TransportDNSUDP  = "dns_udp"
	TransportICMP    = "icmp"

	KernelModeGREIPsec = "gre_ipsec"
	KernelModeESP      = "esp"
	KernelModeESPUDP   = "esp_udp"
	KernelModeGRE      = "gre"
	KernelModeFOU      = "fou"
)

// AgentCapabilities describes versioned feature capabilities advertised by a node agent.
type AgentCapabilities struct {
	AgentVersion             string   `json:"agent_version,omitempty"`
	XrayVersion              string   `json:"xray_version,omitempty"`
	TunnelEngine             bool     `json:"tunnel_engine"`
	SupportedModes           []string `json:"supported_modes,omitempty"`
	SupportedTransports      []string `json:"supported_transports,omitempty"`
	ExperimentalTransports   []string `json:"experimental_transports,omitempty"`
	KernelHelperAvailable    bool     `json:"kernel_helper_available"`
	SupportedKernelModes     []string `json:"supported_kernel_modes,omitempty"`
	SupportsProxyProtoV2     bool     `json:"supports_proxy_proto_v2"`
	SupportsServiceMaps      bool     `json:"supports_service_maps"`
	SupportsTLSCompatProfile bool     `json:"supports_tls_compat_profile"`
	HostArch                 string   `json:"host_arch,omitempty"`
	HostOS                   string   `json:"host_os,omitempty"`
	HostFingerprint          string   `json:"host_fingerprint,omitempty"`
}

// TLSCompatProfile configures opt-in TLS compatibility options.
type TLSCompatProfile struct {
	Enabled             bool   `json:"enabled"`
	PresetName          string `json:"preset_name,omitempty"` // "default" | "browser_like" | "fragmented" | "padded"
	ClientHelloFragment bool   `json:"client_hello_fragment,omitempty"`
	FragmentLength      int    `json:"fragment_length,omitempty"`
	FragmentDelayMs     int    `json:"fragment_delay_ms,omitempty"`
	PaddingEnabled      bool   `json:"padding_enabled,omitempty"`
	PaddingMinBytes     int    `json:"padding_min_bytes,omitempty"`
	PaddingMaxBytes     int    `json:"padding_max_bytes,omitempty"`
	ConnectionRenewSec  int    `json:"connection_renew_sec,omitempty"`
	LandingSiteURL      string `json:"landing_site_url,omitempty"` // Operator-owned landing site only
}

// ServicePortMap represents an explicitly registered TCP or UDP service port mapping.
type ServicePortMap struct {
	Name        string `json:"name"`
	Protocol    string `json:"protocol"` // "tcp" | "udp"
	LocalPort   int    `json:"local_port"`
	LocalEnd    int    `json:"local_end,omitempty"` // Optional inclusive range end
	RemoteHost  string `json:"remote_host"`         // Must be explicitly registered local target
	RemotePort  int    `json:"remote_port"`
	ProxyProto2 bool   `json:"proxy_proto_v2,omitempty"` // Default false; never on Trojan/TLS backbone
	MaxFlows    int    `json:"max_flows,omitempty"`
	IdleSec     int    `json:"idle_sec,omitempty"`
}

// TunnelConfigOptions holds validated link-level options stored in tunnel_links.config_options.
type TunnelConfigOptions struct {
	TLSCompat            *TLSCompatProfile `json:"tls_compat,omitempty"`
	ServiceMaps          []ServicePortMap  `json:"service_maps,omitempty"`
	ProxyProtoV2Approved bool              `json:"proxy_proto_v2_approved,omitempty"`
	ProxyProtoDisclosure string            `json:"proxy_proto_disclosure,omitempty"`
	KernelSubnetCIDR     string            `json:"kernel_subnet_cidr,omitempty"`
	KernelInterface      string            `json:"kernel_interface,omitempty"`
	KernelMTU            int               `json:"kernel_mtu,omitempty"`
	LabMode              bool              `json:"lab_mode,omitempty"`
}

// TunnelEndpoint defines one directional carrier endpoint belonging to a tunnel link.
type TunnelEndpoint struct {
	ID            uuid.UUID       `json:"id"`
	LinkID        uuid.UUID       `json:"link_id"`
	Direction     string          `json:"direction"` // "forward" | "reverse"
	Position      int             `json:"position"`
	PeerAddress   string          `json:"peer_address"`
	Port          int             `json:"port"`
	Transport     string          `json:"transport"`
	Options       json.RawMessage `json:"options,omitempty"`
	CredentialRef string          `json:"credential_ref,omitempty"`
	IsActive      bool            `json:"is_active"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// TunnelDirectionHealth tracks per-direction telemetry for a link (especially Automatic mode).
type TunnelDirectionHealth struct {
	Direction       string     `json:"direction"`
	Healthy         bool       `json:"healthy"`
	DesiredCarriers int        `json:"desired_carriers"`
	LiveCarriers    int        `json:"live_carriers"`
	ActiveStreams   int        `json:"active_streams"`
	LatencyMs       int        `json:"latency_ms"`
	EndpointID      string     `json:"endpoint_id,omitempty"`
	Transport       string     `json:"transport,omitempty"`
	LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
	FailureClass    string     `json:"failure_class,omitempty"`
}

// TunnelLinkHealth stores the latest sanitized telemetry polled from the edge/exit agents.
type TunnelLinkHealth struct {
	Revision         int64                   `json:"revision"`
	RedundancyState  string                  `json:"redundancy_state,omitempty"` // "both_healthy" | "degraded_redundancy" | "single_healthy" | "down" | "unknown"
	ActiveDirection  string                  `json:"active_direction,omitempty"`
	DesiredCarriers  int                     `json:"desired_carriers"`
	LiveCarriers     int                     `json:"live_carriers"`
	ActiveStreams    int                     `json:"active_streams"`
	BytesSent        int64                   `json:"bytes_sent"`
	BytesReceived    int64                   `json:"bytes_received"`
	OverheadBytes    int64                   `json:"overhead_bytes,omitempty"`
	Reconnects       int64                   `json:"reconnects"`
	Stalls           int64                   `json:"stalls"`
	AgeSeconds       int64                   `json:"age_seconds"`
	RTTMs            *int                    `json:"rtt_ms,omitempty"`
	Retransmits      *int64                  `json:"retransmits,omitempty"`
	LastSuccessAt    *time.Time              `json:"last_success_at,omitempty"`
	LastFailureClass string                  `json:"last_failure_class,omitempty"`
	CounterEpoch     string                  `json:"counter_epoch,omitempty"`
	Directions       []TunnelDirectionHealth `json:"directions,omitempty"`
}

// TunnelLink models a coordinated edge <-> exit link.
type TunnelLink struct {
	ID                      uuid.UUID        `json:"id"`
	Name                    string           `json:"name"`
	EdgeNodeID              uuid.UUID        `json:"edge_node_id"`
	EdgeNodeName            string           `json:"edge_node_name,omitempty"`
	EdgePublicIP            string           `json:"edge_public_ip,omitempty"`
	ExitNodeID              uuid.UUID        `json:"exit_node_id"`
	ExitNodeName            string           `json:"exit_node_name,omitempty"`
	ExitPublicIP            string           `json:"exit_public_ip,omitempty"`
	ExitRegion              string           `json:"exit_region,omitempty"`
	Mode                    string           `json:"mode"` // "forward" | "reverse" | "automatic" | "kernel"
	Preset                  string           `json:"preset"`
	CarrierCount            int              `json:"carrier_count"`
	ForwardSlots            int              `json:"forward_slots,omitempty"`
	ReverseSlots            int              `json:"reverse_slots,omitempty"`
	KernelMode              *string          `json:"kernel_mode,omitempty"`
	LoopbackPort            int              `json:"loopback_port"`
	Enabled                 bool             `json:"enabled"`
	Revision                int64            `json:"revision"`
	State                   string           `json:"state"`
	ObservedActiveDirection string           `json:"observed_active_direction"`
	LastSwitchAt            *time.Time       `json:"last_switch_at,omitempty"`
	LastSwitchReason        string           `json:"last_switch_reason,omitempty"`
	SwitchCount             int              `json:"switch_count"`
	ConfigOptions           json.RawMessage  `json:"config_options"`
	MonthlyBudgetBytes      int64            `json:"monthly_budget_bytes"`
	MonthlyUsedBytes        int64            `json:"monthly_used_bytes"`
	BudgetStopOnCap         bool             `json:"budget_stop_on_cap"`
	BudgetWarnPercent       int              `json:"budget_warn_percent"`
	BudgetResetDay          int              `json:"budget_reset_day"`
	BudgetEpochMonth        string           `json:"budget_epoch_month"`
	BudgetWarnedAt          *time.Time       `json:"budget_warned_at,omitempty"`
	BudgetStoppedAt         *time.Time       `json:"budget_stopped_at,omitempty"`
	LastHealth              TunnelLinkHealth `json:"last_health"`
	Endpoints               []TunnelEndpoint `json:"endpoints,omitempty"`
	AttachedRouteIDs        []uuid.UUID      `json:"attached_route_ids,omitempty"`
	CreatedAt               time.Time        `json:"created_at"`
	UpdatedAt               time.Time        `json:"updated_at"`
}

// ServesRoute is the shared authorization gate for feeds and Xray rendering.
// Operational health filtering is optional, link identity and activation are not.
func (l *TunnelLink) ServesRoute(route NodeRoute) bool {
	return l != nil && route.LinkID != nil && l.ID == *route.LinkID &&
		l.EdgeNodeID == route.IranNodeID && l.ExitNodeID == route.ForeignNodeID &&
		l.Enabled && l.State == "active" && l.BudgetStoppedAt == nil
}

// ComputeSlotAllocation splits total carriers across forward and reverse directions.
// For automatic mode, splits evenly and assigns any odd extra slot to forward.
func ComputeSlotAllocation(mode string, total int) (forwardSlots, reverseSlots int) {
	switch mode {
	case TunnelModeForward:
		return total, 0
	case TunnelModeReverse:
		return 0, total
	case TunnelModeAutomatic:
		rev := total / 2
		fwd := total - rev // odd extra goes to forward
		return fwd, rev
	default:
		return 1, 0
	}
}

// TunnelPlanPreview summarizes the exact host, port, firewall, credential, and route impact before applying.
type TunnelPlanPreview struct {
	PlanID               uuid.UUID  `json:"plan_id"`
	LinkID               *uuid.UUID `json:"link_id,omitempty"`
	Action               string     `json:"action"`
	BaseRevision         int64      `json:"base_revision"`
	TargetRevision       int64      `json:"target_revision"`
	EdgeHost             string     `json:"edge_host"`
	ExitHost             string     `json:"exit_host"`
	Mode                 string     `json:"mode"`
	ForwardSlots         int        `json:"forward_slots"`
	ReverseSlots         int        `json:"reverse_slots"`
	LoopbackTarget       string     `json:"loopback_target"`
	PortChanges          []string   `json:"port_changes"`
	FirewallChanges      []string   `json:"firewall_changes"`
	CredentialsRequired  []string   `json:"credentials_required"`
	AffectedRouteIDs     []string   `json:"affected_route_ids"`
	AffectedRouteNames   []string   `json:"affected_route_names"`
	ExpectedInterruption string     `json:"expected_interruption"`
	RollbackSteps        []string   `json:"rollback_steps"`
	Warnings             []string   `json:"warnings,omitempty"`
	ExpiresAt            time.Time  `json:"expires_at"`
}

// TunnelJob tracks durable two-peer execution and reconciliation state.
type TunnelJob struct {
	ID               uuid.UUID       `json:"id"`
	LinkID           uuid.UUID       `json:"link_id"`
	PlanID           *uuid.UUID      `json:"plan_id,omitempty"`
	IdempotencyKey   string          `json:"idempotency_key"`
	Action           string          `json:"action"`
	TargetRevision   int64           `json:"target_revision"`
	State            string          `json:"state"`
	PlanJSON         json.RawMessage `json:"plan_json,omitempty"`
	EdgeNodeID       uuid.UUID       `json:"edge_node_id"`
	ExitNodeID       uuid.UUID       `json:"exit_node_id"`
	FormerPeerNodeID *uuid.UUID      `json:"former_peer_node_id,omitempty"`
	EdgeAckRevision  int64           `json:"edge_ack_revision"`
	ExitAckRevision  int64           `json:"exit_ack_revision"`
	EdgeStatus       string          `json:"edge_status"`
	ExitStatus       string          `json:"exit_status"`
	FormerPeerAck    bool            `json:"former_peer_ack"`
	Attempts         int             `json:"attempts"`
	MaxAttempts      int             `json:"max_attempts"`
	DueAt            time.Time       `json:"due_at"`
	LastError        string          `json:"last_error,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// TunnelRouteGroup models multi-exit routing policies (pinned, failover, weighted).
type TunnelRouteGroup struct {
	ID         uuid.UUID                `json:"id"`
	Name       string                   `json:"name"`
	EdgeNodeID uuid.UUID                `json:"edge_node_id"`
	ListenPort int                      `json:"listen_port"`
	Policy     string                   `json:"policy"` // "pinned" | "failover" | "weighted"
	IsActive   bool                     `json:"is_active"`
	Members    []TunnelRouteGroupMember `json:"members"`
	CreatedAt  time.Time                `json:"created_at"`
	UpdatedAt  time.Time                `json:"updated_at"`
}

type TunnelRouteGroupMember struct {
	ID           uuid.UUID  `json:"id"`
	GroupID      uuid.UUID  `json:"group_id"`
	LinkID       *uuid.UUID `json:"link_id,omitempty"`
	ExitNodeID   uuid.UUID  `json:"exit_node_id"`
	ExitNodeName string     `json:"exit_node_name,omitempty"`
	ExitRegion   string     `json:"exit_region,omitempty"`
	Weight       int        `json:"weight"`
	Priority     int        `json:"priority"`
	IsSpare      bool       `json:"is_spare"`
	IsActive     bool       `json:"is_active"`
}

// TopologyLayout stores versioned visual coordinates independently from authoritative node/link state.
type TopologyLayout struct {
	ID           string          `json:"id"`
	Version      int64           `json:"version"`
	NodesJSON    json.RawMessage `json:"nodes_json"`
	ViewportJSON json.RawMessage `json:"viewport_json"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// FleetEnrollmentGrant represents a short-lived single-use enrollment grant bound to a host and role.
type FleetEnrollmentGrant struct {
	ID             uuid.UUID  `json:"id"`
	ExpectedHost   string     `json:"expected_host"`
	Role           string     `json:"role"`
	Region         string     `json:"region"`
	NodeName       string     `json:"node_name"`
	ExpiresAt      time.Time  `json:"expires_at"`
	UsedAt         *time.Time `json:"used_at,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	EnrolledNodeID *uuid.UUID `json:"enrolled_node_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// FleetInstallJob tracks resumable install, update, readdress, or uninstall progress.
type FleetInstallJob struct {
	ID              uuid.UUID       `json:"id"`
	NodeID          *uuid.UUID      `json:"node_id,omitempty"`
	GrantID         *uuid.UUID      `json:"grant_id,omitempty"`
	Kind            string          `json:"kind"` // "install" | "update" | "readdress" | "uninstall"
	CurrentStep     string          `json:"current_step"`
	StepsJSON       json.RawMessage `json:"steps_json"`
	TargetVersion   string          `json:"target_version,omitempty"`
	PreviousVersion string          `json:"previous_version,omitempty"`
	ManifestDigest  string          `json:"manifest_digest,omitempty"`
	ProposedAddress string          `json:"proposed_address,omitempty"`
	DryRun          bool            `json:"dry_run"`
	Status          string          `json:"status"`
	LastError       string          `json:"last_error,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// PathBenchmark records an on-demand path or host benchmark run.
type PathBenchmark struct {
	ID           uuid.UUID       `json:"id"`
	SourceNodeID uuid.UUID       `json:"source_node_id"`
	TargetNodeID *uuid.UUID      `json:"target_node_id,omitempty"`
	LinkID       *uuid.UUID      `json:"link_id,omitempty"`
	Kind         string          `json:"kind"` // "path" | "host"
	Direction    string          `json:"direction,omitempty"`
	Transport    string          `json:"transport,omitempty"`
	Region       string          `json:"region,omitempty"`
	AuthMs       int             `json:"auth_ms"`
	TTFBMs       int             `json:"ttfb_ms"`
	UploadMbps   float64         `json:"upload_mbps"`
	DownloadMbps float64         `json:"download_mbps"`
	LossPercent  float64         `json:"loss_percent"`
	CPUPercent   float64         `json:"cpu_percent"`
	MemMB        float64         `json:"mem_mb"`
	SampleCount  int             `json:"sample_count"`
	Status       string          `json:"status"`
	ErrorMessage string          `json:"error_message,omitempty"`
	DetailsJSON  json.RawMessage `json:"details_json,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

// AlertWebhook configures an allowlisted HTTPS alert destination.
type AlertWebhook struct {
	ID             uuid.UUID  `json:"id"`
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	SecretRef      string     `json:"secret_ref,omitempty"`
	Enabled        bool       `json:"enabled"`
	MinSeverity    string     `json:"min_severity"`
	LastStatusCode int        `json:"last_status_code"`
	LastError      string     `json:"last_error,omitempty"`
	FailureCount   int        `json:"failure_count"`
	LastSentAt     *time.Time `json:"last_sent_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// TunnelFeatureFlags controls opt-in activation of all new tunnel capabilities (disabled by default).
type TunnelFeatureFlags struct {
	TunnelsEnabled                bool `json:"tunnels_enabled"`
	AutomaticModeEnabled          bool `json:"automatic_mode_enabled"`
	ExperimentalTransportsEnabled bool `json:"experimental_transports_enabled"`
	KernelLinksEnabled            bool `json:"kernel_links_enabled"`
	ProxyProtocolV2Enabled        bool `json:"proxy_protocol_v2_enabled"`
}
