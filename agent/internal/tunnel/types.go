package tunnel

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const (
	ModeForward   = "forward"
	ModeReverse   = "reverse"
	ModeAutomatic = "automatic"
	ModeKernel    = "kernel"

	RoleEdge = "iran_edge"
	RoleExit = "foreign_exit"

	PresetBalanced        = "balanced"
	PresetLowLatency      = "low_latency"
	PresetHighConcurrency = "high_concurrency"
	PresetThroughput      = "throughput"

	DefaultStallWriteTimeout = 120 * time.Second
	DefaultHandshakeTimeout  = 10 * time.Second
	DefaultStreamOpenTimeout = 8 * time.Second
	DefaultDrainTimeout      = 15 * time.Second
	DefaultStageLeaseTTL     = 5 * time.Minute

	AutoProbeInterval  = 5 * time.Second
	AutoProbeTimeout   = 2 * time.Second
	AutoFailureThresh  = 2
	AutoRecoveryThresh = 3
	AutoEvidenceTTL    = 15 * time.Second
)

// PresetBudget defines explicit per-link resource limits and smux tuning per preset.
type PresetBudget struct {
	Name              string
	MaxStreamsPerLink int
	MaxPendingOpens   int
	MaxReceiveBuffer  int
	MaxStreamBuffer   int
	KeepAliveInterval time.Duration
	KeepAliveTimeout  time.Duration
	StallWriteTimeout time.Duration
}

// GetPresetBudget returns bounded tuning parameters for the requested workload preset.
func GetPresetBudget(name string) PresetBudget {
	switch name {
	case PresetLowLatency:
		return PresetBudget{
			Name:              PresetLowLatency,
			MaxStreamsPerLink: 256,
			MaxPendingOpens:   32,
			MaxReceiveBuffer:  2 << 20, // 2 MiB
			MaxStreamBuffer:   256 << 10,
			KeepAliveInterval: 5 * time.Second,
			KeepAliveTimeout:  15 * time.Second,
			StallWriteTimeout: DefaultStallWriteTimeout,
		}
	case PresetHighConcurrency:
		return PresetBudget{
			Name:              PresetHighConcurrency,
			MaxStreamsPerLink: 1024,
			MaxPendingOpens:   128,
			MaxReceiveBuffer:  8 << 20, // 8 MiB
			MaxStreamBuffer:   256 << 10,
			KeepAliveInterval: 10 * time.Second,
			KeepAliveTimeout:  30 * time.Second,
			StallWriteTimeout: DefaultStallWriteTimeout,
		}
	case PresetThroughput:
		return PresetBudget{
			Name:              PresetThroughput,
			MaxStreamsPerLink: 512,
			MaxPendingOpens:   64,
			MaxReceiveBuffer:  16 << 20, // 16 MiB
			MaxStreamBuffer:   1 << 20,  // 1 MiB
			KeepAliveInterval: 10 * time.Second,
			KeepAliveTimeout:  30 * time.Second,
			StallWriteTimeout: DefaultStallWriteTimeout,
		}
	default:
		return PresetBudget{
			Name:              PresetBalanced,
			MaxStreamsPerLink: 512,
			MaxPendingOpens:   64,
			MaxReceiveBuffer:  4 << 20, // 4 MiB
			MaxStreamBuffer:   512 << 10,
			KeepAliveInterval: 8 * time.Second,
			KeepAliveTimeout:  24 * time.Second,
			StallWriteTimeout: DefaultStallWriteTimeout,
		}
	}
}

// EndpointSpec describes one directional endpoint on a tunnel link.
type EndpointSpec struct {
	ID            string          `json:"id"`
	Direction     string          `json:"direction"` // "forward" | "reverse"
	Position      int             `json:"position"`
	PeerAddress   string          `json:"peer_address"`
	Port          int             `json:"port"`
	Transport     string          `json:"transport"`
	Options       json.RawMessage `json:"options,omitempty"`
	CredentialRef string          `json:"credential_ref,omitempty"`
}

// TLSCompatConfig holds opt-in TLS compatibility profile parameters.
type TLSCompatConfig struct {
	Enabled             bool   `json:"enabled"`
	PresetName          string `json:"preset_name,omitempty"`
	ClientHelloFragment bool   `json:"client_hello_fragment,omitempty"`
	FragmentLength      int    `json:"fragment_length,omitempty"`
	FragmentDelayMs     int    `json:"fragment_delay_ms,omitempty"`
	PaddingEnabled      bool   `json:"padding_enabled,omitempty"`
	PaddingMinBytes     int    `json:"padding_min_bytes,omitempty"`
	PaddingMaxBytes     int    `json:"padding_max_bytes,omitempty"`
	ConnectionRenewSec  int    `json:"connection_renew_sec,omitempty"`
	LandingSiteURL      string `json:"landing_site_url,omitempty"`
}

// ServicePortMap defines an explicitly registered local service forward (TCP or UDP).
type ServicePortMap struct {
	Name        string `json:"name"`
	Protocol    string `json:"protocol"` // "tcp" | "udp"
	LocalPort   int    `json:"local_port"`
	LocalEnd    int    `json:"local_end,omitempty"`
	RemoteHost  string `json:"remote_host"`
	RemotePort  int    `json:"remote_port"`
	ProxyProto2 bool   `json:"proxy_proto_v2,omitempty"`
	MaxFlows    int    `json:"max_flows,omitempty"`
	IdleSec     int    `json:"idle_sec,omitempty"`
}

// LinkSpec is the complete signed/authenticated specification sent by the Control Plane to prepare/activate a link.
type LinkSpec struct {
	LinkID          string           `json:"link_id"`
	Name            string           `json:"name"`
	Revision        int64            `json:"revision"`
	LocalRole       string           `json:"local_role"` // "iran_edge" | "foreign_exit"
	LocalNodeID     string           `json:"local_node_id"`
	PeerNodeID      string           `json:"peer_node_id"`
	PeerExpectedCN  string           `json:"peer_expected_cn,omitempty"`
	Mode            string           `json:"mode"` // "forward" | "reverse" | "automatic"
	Preset          string           `json:"preset"`
	CarrierCount    int              `json:"carrier_count"`
	LoopbackAddr    string           `json:"loopback_addr,omitempty"` // default 127.0.0.1
	LoopbackPort    int              `json:"loopback_port"`
	BackboneTarget  string           `json:"backbone_target,omitempty"` // exit local Xray socket, default 127.0.0.1:2087
	BindIP          string           `json:"bind_ip,omitempty"`         // carrier listener bind IP
	LinkSecret      string           `json:"link_secret,omitempty"`     // per-link auth MAC key (distinct from bridge/agent tokens)
	Endpoints       []EndpointSpec   `json:"endpoints"`
	TLSCompat       *TLSCompatConfig `json:"tls_compat,omitempty"`
	ServiceMaps     []ServicePortMap `json:"service_maps,omitempty"`
	LabMode         bool             `json:"lab_mode,omitempty"`
	StallTimeoutSec int              `json:"stall_timeout_sec,omitempty"`
	ProbeIntervalMs int              `json:"probe_interval_ms,omitempty"`
	ProbeTimeoutMs  int              `json:"probe_timeout_ms,omitempty"`
	EvidenceTTLMs   int              `json:"evidence_ttl_ms,omitempty"`
}

// ComputeSlots splits total carriers between forward and reverse directions.
func (s LinkSpec) ComputeSlots() (forwardSlots, reverseSlots int) {
	switch s.Mode {
	case ModeForward:
		return s.CarrierCount, 0
	case ModeReverse:
		return 0, s.CarrierCount
	case ModeAutomatic:
		rev := s.CarrierCount / 2
		fwd := s.CarrierCount - rev
		return fwd, rev
	default:
		return 0, 0
	}
}

// DirectionStatus reports health and telemetry for one carrier pool direction.
type DirectionStatus struct {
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

// LinkStatus reports sanitized live telemetry for one managed link.
type LinkStatus struct {
	LinkID           string            `json:"link_id"`
	Name             string            `json:"name"`
	Revision         int64             `json:"revision"`
	State            string            `json:"state"` // "staged" | "active" | "draining" | "stopped"
	Mode             string            `json:"mode"`
	ActiveDirection  string            `json:"active_direction,omitempty"`
	RedundancyState  string            `json:"redundancy_state"` // "both_healthy" | "degraded_redundancy" | "single_healthy" | "down" | "unknown"
	LastSwitchAt     *time.Time        `json:"last_switch_at,omitempty"`
	LastSwitchReason string            `json:"last_switch_reason,omitempty"`
	SwitchCount      int               `json:"switch_count"`
	DesiredCarriers  int               `json:"desired_carriers"`
	LiveCarriers     int               `json:"live_carriers"`
	ActiveStreams    int               `json:"active_streams"`
	BytesSent        int64             `json:"bytes_sent"`
	BytesReceived    int64             `json:"bytes_received"`
	OverheadBytes    int64             `json:"overhead_bytes"`
	Reconnects       int64             `json:"reconnects"`
	Stalls           int64             `json:"stalls"`
	AgeSeconds       int64             `json:"age_seconds"`
	RTTMs            *int              `json:"rtt_ms,omitempty"`
	Retransmits      *int64            `json:"retransmits,omitempty"`
	LastSuccessAt    *time.Time        `json:"last_success_at,omitempty"`
	LastFailureClass string            `json:"last_failure_class,omitempty"`
	CounterEpoch     string            `json:"counter_epoch"`
	Directions       []DirectionStatus `json:"directions,omitempty"`
}

// TrustBundle holds the dedicated link mutual-TLS identity and trust CA.
type TrustBundle struct {
	CACertPool  *x509.CertPool
	Certificate tls.Certificate
	StrictMTLS  bool
}

// ServerTLSConfig returns a TLS 1.3 mutual-authentication server config.
func (tb *TrustBundle) ServerTLSConfig() *tls.Config {
	if tb == nil {
		return nil
	}
	clientAuth := tls.RequireAndVerifyClientCert
	if !tb.StrictMTLS {
		clientAuth = tls.VerifyClientCertIfGiven
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{tb.Certificate},
		ClientCAs:    tb.CACertPool,
		ClientAuth:   clientAuth,
	}
}

// ClientTLSConfig returns a TLS 1.3 mutual-authentication client config pinned to serverName.
func (tb *TrustBundle) ClientTLSConfig(serverName string) *tls.Config {
	if tb == nil {
		return nil
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{tb.Certificate},
		RootCAs:      tb.CACertPool,
		ServerName:   serverName,
	}
}

// LogEntry is a redacted, time-bounded operational log line for a link.
type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`
	Event     string    `json:"event"`
	Message   string    `json:"message"`
}

// RingLog stores up to cap redacted log entries per link.
type RingLog struct {
	mu      sync.Mutex
	entries []LogEntry
	cap     int
}

func NewRingLog(capacity int) *RingLog {
	if capacity <= 0 {
		capacity = 200
	}
	return &RingLog{cap: capacity, entries: make([]LogEntry, 0, capacity)}
}

func (rl *RingLog) Add(level, event, msg string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.entries) >= rl.cap {
		copy(rl.entries, rl.entries[1:])
		rl.entries[len(rl.entries)-1] = LogEntry{Timestamp: time.Now().UTC(), Level: level, Event: event, Message: msg}
		return
	}
	rl.entries = append(rl.entries, LogEntry{Timestamp: time.Now().UTC(), Level: level, Event: event, Message: msg})
}

func (rl *RingLog) List(since time.Time) []LogEntry {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	out := make([]LogEntry, 0, len(rl.entries))
	for _, e := range rl.entries {
		if !since.IsZero() && e.Timestamp.Before(since) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// ClassifyError maps raw transport errors into sanitized failure classes (never leaking secrets or subscriber IPs).
func ClassifyError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	switch {
	case containsAny(s, "certificate", "x509", "tls", "handshake", "unauthorized", "identity"):
		return "auth_failed"
	case containsAny(s, "timeout", "deadline"):
		return "timeout"
	case containsAny(s, "refused", "reset", "unreachable", "no route"):
		return "network_unreachable"
	case containsAny(s, "revision", "generation", "stale"):
		return "revision_mismatch"
	case containsAny(s, "closed", "EOF"):
		return "peer_closed"
	default:
		return fmt.Sprintf("transport_error")
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if len(sub) > 0 && containsFold(s, sub) {
			return true
		}
	}
	return false
}

func containsFold(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i <= len(s)-len(sub); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			a, b := s[i+j], sub[j]
			if a >= 'A' && a <= 'Z' {
				a += 32
			}
			if b >= 'A' && b <= 'Z' {
				b += 32
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
