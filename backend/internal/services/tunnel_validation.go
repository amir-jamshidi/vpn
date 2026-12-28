package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/google/uuid"
)

// TransportSpec defines capability and safety classification for each Atlas tunnel transport.
type TransportSpec struct {
	Name         string
	Protocol     string // "tcp" | "udp" | "icmp"
	Experimental bool
	RequiresTLS  bool
	Status       string // "production" | "lab" | "linux_lab"
}

var TransportRegistry = map[string]TransportSpec{
	models.TransportTLS:     {Name: "tls", Protocol: "tcp", Experimental: false, RequiresTLS: true, Status: "production"},
	models.TransportWS:      {Name: "ws", Protocol: "tcp", Experimental: false, RequiresTLS: true, Status: "production"},
	models.TransportGRPC:    {Name: "grpc", Protocol: "tcp", Experimental: false, RequiresTLS: true, Status: "production"},
	models.TransportTCP:     {Name: "tcp", Protocol: "tcp", Experimental: true, RequiresTLS: false, Status: "lab"},
	models.TransportQUIC:    {Name: "quic", Protocol: "udp", Experimental: false, RequiresTLS: true, Status: "production"},
	models.TransportKCP:     {Name: "kcp", Protocol: "udp", Experimental: false, RequiresTLS: true, Status: "production"},
	models.TransportSSH:     {Name: "ssh", Protocol: "tcp", Experimental: false, RequiresTLS: false, Status: "production"},
	models.TransportStealth: {Name: "stealth", Protocol: "tcp", Experimental: true, RequiresTLS: true, Status: "lab"},
	models.TransportDNSUDP:  {Name: "dns_udp", Protocol: "udp", Experimental: true, RequiresTLS: false, Status: "lab"},
	models.TransportICMP:    {Name: "icmp", Protocol: "icmp", Experimental: true, RequiresTLS: false, Status: "linux_lab"},
}

var ValidKernelModes = map[string]bool{
	models.KernelModeGREIPsec: true,
	models.KernelModeESP:      true,
	models.KernelModeESPUDP:   true,
	models.KernelModeGRE:      true,
	models.KernelModeFOU:      true,
}

var ValidPresets = map[string]bool{
	models.TunnelPresetBalanced:        true,
	models.TunnelPresetLowLatency:      true,
	models.TunnelPresetHighConcurrency: true,
	models.TunnelPresetThroughput:      true,
}

// SocketReservation represents an occupied (node, protocol, bindIP, port) tuple.
type SocketReservation struct {
	NodeID   uuid.UUID
	Protocol string // "tcp" | "udp"
	BindIP   string // "0.0.0.0", "::", "127.0.0.1", specific IP
	Port     int
	Owner    string
}

// BindScopesConflict returns true if two bind addresses on the same node, protocol, and port collide
// (accounting for IPv4 wildcard 0.0.0.0, IPv6 wildcard ::, dual-stack overlap, and identical IPs).
func BindScopesConflict(a, b string) bool {
	na := normalizeBindIP(a)
	nb := normalizeBindIP(b)
	if na == nb {
		return true
	}
	// Dual-stack wildcard "::" conflicts with all IPv4 and IPv6 binds on Linux default net.ipv6.bindv6only=0.
	if na == "::" || nb == "::" {
		return true
	}
	// IPv4 wildcard "0.0.0.0" conflicts with any IPv4 address (including 127.0.0.1).
	if na == "0.0.0.0" && isIPv4String(nb) {
		return true
	}
	if nb == "0.0.0.0" && isIPv4String(na) {
		return true
	}
	return false
}

func normalizeBindIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "*" {
		return "0.0.0.0"
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return s
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

func isIPv4String(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil
}

// CheckSocketConflict checks whether a candidate reservation conflicts with system ports or existing reservations.
func CheckSocketConflict(candidate SocketReservation, existing []SocketReservation) error {
	if candidate.Port < 1 || candidate.Port > 65535 {
		return fmt.Errorf("port %d out of range 1..65535", candidate.Port)
	}
	if owner, reserved := xray.ReservedSystemPorts[candidate.Port]; reserved {
		return fmt.Errorf("port %d is reserved for system service %s", candidate.Port, owner)
	}
	proto := strings.ToLower(candidate.Protocol)
	if proto == "" {
		proto = "tcp"
	}
	for _, ex := range existing {
		if ex.NodeID != candidate.NodeID {
			continue
		}
		exProto := strings.ToLower(ex.Protocol)
		if exProto == "" {
			exProto = "tcp"
		}
		if exProto != proto {
			continue
		}
		if ex.Port == candidate.Port && BindScopesConflict(candidate.BindIP, ex.BindIP) {
			return fmt.Errorf("socket conflict on node %s (%s %s:%d collides with %s on %s:%d)",
				candidate.NodeID, proto, normalizeBindIP(candidate.BindIP), candidate.Port, ex.Owner, normalizeBindIP(ex.BindIP), ex.Port)
		}
	}
	return nil
}

// TunnelValidationInput holds all data required to validate a link plan before mutating either host.
type TunnelValidationInput struct {
	Link          models.TunnelLink
	Endpoints     []models.TunnelEndpoint
	EdgeNode      *models.Node
	ExitNode      *models.Node
	Flags         models.TunnelFeatureFlags
	ExistingPorts []SocketReservation
	RequireCaps   bool
}

// ValidateTunnelLink enforces all Phase 1-4 invariants before planning or applying a link.
func ValidateTunnelLink(in TunnelValidationInput) error {
	if !in.Flags.TunnelsEnabled {
		return errors.New("tunnel links are disabled by feature flag (enable tunnels_enabled first)")
	}
	if in.EdgeNode == nil || in.ExitNode == nil {
		return errors.New("both edge and exit nodes are required")
	}
	if in.EdgeNode.ID == in.ExitNode.ID {
		return errors.New("edge_node_id and exit_node_id must be distinct")
	}
	if in.EdgeNode.Role != "iran_edge" {
		return fmt.Errorf("edge node %s must have role iran_edge (got %s)", in.EdgeNode.Name, in.EdgeNode.Role)
	}
	if in.ExitNode.Role != "foreign_exit" {
		return fmt.Errorf("exit node %s must have role foreign_exit (got %s)", in.ExitNode.Name, in.ExitNode.Role)
	}
	if !in.EdgeNode.IsActive || in.EdgeNode.IsKilled {
		return fmt.Errorf("edge node %s is inactive or killed", in.EdgeNode.Name)
	}
	if !in.ExitNode.IsActive || in.ExitNode.IsKilled {
		return fmt.Errorf("exit node %s is inactive or killed", in.ExitNode.Name)
	}

	lk := in.Link
	if strings.TrimSpace(lk.Name) == "" {
		return errors.New("link name is required")
	}

	switch lk.Mode {
	case models.TunnelModeForward, models.TunnelModeReverse:
		if lk.CarrierCount < 1 || lk.CarrierCount > 8 {
			return fmt.Errorf("carrier_count must be between 1 and 8 for %s mode", lk.Mode)
		}
		if lk.KernelMode != nil && *lk.KernelMode != "" {
			return errors.New("kernel_mode is only valid when mode=kernel")
		}
	case models.TunnelModeAutomatic:
		if !in.Flags.AutomaticModeEnabled {
			return errors.New("automatic tunnel mode is disabled by feature flag")
		}
		if lk.CarrierCount < 2 || lk.CarrierCount > 8 {
			return errors.New("automatic mode requires carrier_count between 2 and 8")
		}
		if lk.KernelMode != nil && *lk.KernelMode != "" {
			return errors.New("kernel_mode is not valid in automatic mode")
		}
	case models.TunnelModeKernel:
		if !in.Flags.KernelLinksEnabled {
			return errors.New("kernel links are disabled by feature flag")
		}
		if lk.KernelMode == nil || !ValidKernelModes[*lk.KernelMode] {
			return errors.New("kernel mode requires a valid kernel_mode (gre_ipsec, esp, esp_udp, gre, fou)")
		}
		if lk.CarrierCount < 1 || lk.CarrierCount > 8 {
			return errors.New("carrier_count must be between 1 and 8")
		}
	default:
		return fmt.Errorf("unsupported tunnel mode %q", lk.Mode)
	}

	if lk.Preset == "" {
		lk.Preset = models.TunnelPresetBalanced
	}
	if !ValidPresets[lk.Preset] {
		return fmt.Errorf("unsupported tunnel preset %q", lk.Preset)
	}

	// Validate loopback port reservation on edge node.
	if lk.LoopbackPort < 1024 || lk.LoopbackPort > 65535 {
		return fmt.Errorf("loopback_port %d must be between 1024 and 65535", lk.LoopbackPort)
	}
	loopback := SocketReservation{
		NodeID:   in.EdgeNode.ID,
		Protocol: "tcp",
		BindIP:   "127.0.0.1",
		Port:     lk.LoopbackPort,
		Owner:    "tunnel_loopback:" + lk.Name,
	}
	if err := CheckSocketConflict(loopback, in.ExistingPorts); err != nil {
		return fmt.Errorf("loopback port conflict: %w", err)
	}
	in.ExistingPorts = append(in.ExistingPorts, loopback)

	// Parse and validate optional link config_options (TLS compat, service maps, PROXY protocol v2).
	var cfgOpts models.TunnelConfigOptions
	if len(lk.ConfigOptions) > 0 && string(lk.ConfigOptions) != "{}" {
		if err := json.Unmarshal(lk.ConfigOptions, &cfgOpts); err != nil {
			return fmt.Errorf("invalid config_options JSON: %w", err)
		}
	}

	// Capability negotiation before mutating either host.
	if in.RequireCaps {
		if err := validateNodeCapabilities(in.EdgeNode, lk, cfgOpts); err != nil {
			return fmt.Errorf("edge %s capability check failed: %w", in.EdgeNode.Name, err)
		}
		if err := validateNodeCapabilities(in.ExitNode, lk, cfgOpts); err != nil {
			return fmt.Errorf("exit %s capability check failed: %w", in.ExitNode.Name, err)
		}
	}

	// Validate directional endpoints & peer address ownership & port reservations.
	if lk.Mode != models.TunnelModeKernel {
		if len(in.Endpoints) == 0 {
			return errors.New("at least one tunnel endpoint is required")
		}
		fwdCount := 0
		revCount := 0
		seenPos := map[string]bool{}
		localReservations := append([]SocketReservation{}, in.ExistingPorts...)

		for _, ep := range in.Endpoints {
			if ep.Direction != models.TunnelModeForward && ep.Direction != models.TunnelModeReverse {
				return fmt.Errorf("invalid endpoint direction %q", ep.Direction)
			}
			if ep.Position < 0 || ep.Position >= 16 {
				return fmt.Errorf("endpoint position %d out of bounds 0..15", ep.Position)
			}
			posKey := fmt.Sprintf("%s:%d", ep.Direction, ep.Position)
			if seenPos[posKey] {
				return fmt.Errorf("duplicate endpoint position %s", posKey)
			}
			seenPos[posKey] = true

			spec, ok := TransportRegistry[ep.Transport]
			if !ok {
				return fmt.Errorf("unsupported transport %q", ep.Transport)
			}
			if spec.Experimental {
				if !in.Flags.ExperimentalTransportsEnabled || !cfgOpts.LabMode {
					return fmt.Errorf("experimental transport %q requires experimental_transports_enabled flag and lab_mode=true", ep.Transport)
				}
			}
			if in.RequireCaps {
				if !supportsTransport(in.EdgeNode.Capabilities, ep.Transport) || !supportsTransport(in.ExitNode.Capabilities, ep.Transport) {
					return fmt.Errorf("transport %q is not advertised by both edge and exit agents", ep.Transport)
				}
			}

			// Enforce peer address ownership:
			// forward: edge dials exit (peer_address must belong to exitNode: PublicIP or Domain)
			// reverse: exit dials edge (peer_address must belong to edgeNode: PublicIP or Domain)
			var listenerNode *models.Node
			if ep.Direction == models.TunnelModeForward {
				fwdCount++
				listenerNode = in.ExitNode
			} else {
				revCount++
				listenerNode = in.EdgeNode
			}
			if !nodeOwnsAddress(listenerNode, ep.PeerAddress) {
				return fmt.Errorf("endpoint peer_address %q is not owned by %s (%s / %s)",
					ep.PeerAddress, listenerNode.Name, listenerNode.PublicIP, listenerNode.Domain)
			}
			if ep.Port < 1 || ep.Port > 65535 {
				return fmt.Errorf("endpoint port %d out of range", ep.Port)
			}
			if ep.Port == xray.BackbonePort {
				return fmt.Errorf("port %d is reserved exclusively for Xray Trojan/TLS backbone", xray.BackbonePort)
			}
			if spec.Protocol != "icmp" {
				res := SocketReservation{
					NodeID:   listenerNode.ID,
					Protocol: spec.Protocol,
					BindIP:   listenerNode.ListenBindIP,
					Port:     ep.Port,
					Owner:    fmt.Sprintf("tunnel_endpoint:%s:%s", lk.Name, ep.Direction),
				}
				if err := CheckSocketConflict(res, localReservations); err != nil {
					return err
				}
				localReservations = append(localReservations, res)
			}
		}

		switch lk.Mode {
		case models.TunnelModeForward:
			if fwdCount == 0 {
				return errors.New("forward mode requires at least one forward endpoint")
			}
		case models.TunnelModeReverse:
			if revCount == 0 {
				return errors.New("reverse mode requires at least one reverse endpoint")
			}
		case models.TunnelModeAutomatic:
			if fwdCount == 0 || revCount == 0 {
				return errors.New("automatic mode requires at least one approved endpoint in each direction (forward and reverse)")
			}
		}
		in.ExistingPorts = localReservations
	}

	return validateConfigOptions(cfgOpts, in.EdgeNode, in.ExitNode, in.Flags, in.ExistingPorts)
}

func validateNodeCapabilities(node *models.Node, lk models.TunnelLink, opts models.TunnelConfigOptions) error {
	caps := node.Capabilities
	if lk.Mode == models.TunnelModeKernel {
		if !caps.KernelHelperAvailable {
			return errors.New("kernel helper not advertised")
		}
		if lk.KernelMode != nil && !containsString(caps.SupportedKernelModes, *lk.KernelMode) {
			return fmt.Errorf("kernel mode %s not supported", *lk.KernelMode)
		}
		return nil
	}
	if !caps.TunnelEngine {
		return errors.New("tunnel engine not advertised")
	}
	if !containsString(caps.SupportedModes, lk.Mode) {
		return fmt.Errorf("mode %s not advertised by agent", lk.Mode)
	}
	if opts.TLSCompat != nil && opts.TLSCompat.Enabled && !caps.SupportsTLSCompatProfile {
		return errors.New("TLS compatibility profile not advertised by agent")
	}
	if len(opts.ServiceMaps) > 0 && !caps.SupportsServiceMaps {
		return errors.New("service port maps not advertised by agent")
	}
	return nil
}

func supportsTransport(caps models.AgentCapabilities, t string) bool {
	return containsString(caps.SupportedTransports, t) || containsString(caps.ExperimentalTransports, t)
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func nodeOwnsAddress(node *models.Node, addr string) bool {
	a := strings.TrimSpace(addr)
	if a == "" {
		return false
	}
	if strings.EqualFold(a, strings.TrimSpace(node.PublicIP)) {
		return true
	}
	if node.Domain != "" && strings.EqualFold(a, strings.TrimSpace(node.Domain)) {
		return true
	}
	return false
}

func validateConfigOptions(opts models.TunnelConfigOptions, edge, exit *models.Node, flags models.TunnelFeatureFlags, existing []SocketReservation) error {
	if opts.TLSCompat != nil && opts.TLSCompat.Enabled {
		if opts.TLSCompat.FragmentLength < 0 || opts.TLSCompat.FragmentLength > 1024 {
			return errors.New("tls_compat.fragment_length must be 0..1024")
		}
		if opts.TLSCompat.FragmentDelayMs < 0 || opts.TLSCompat.FragmentDelayMs > 500 {
			return errors.New("tls_compat.fragment_delay_ms must be 0..500")
		}
		if opts.TLSCompat.PaddingMaxBytes < opts.TLSCompat.PaddingMinBytes || opts.TLSCompat.PaddingMaxBytes > 4096 {
			return errors.New("invalid tls_compat padding bounds (max 4096)")
		}
		if opts.TLSCompat.LandingSiteURL != "" {
			u, err := url.Parse(opts.TLSCompat.LandingSiteURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
				return errors.New("tls_compat.landing_site_url must be a valid operator-owned http(s) URL")
			}
			// Prevent SSRF to cloud metadata or local DB/Redis ports
			if u.Hostname() == "169.254.169.254" || u.Hostname() == "metadata.google.internal" {
				return errors.New("metadata endpoints are forbidden for landing_site_url")
			}
		}
	}

	if len(opts.ServiceMaps) > 32 {
		return errors.New("at most 32 service port maps per link")
	}
	for _, sm := range opts.ServiceMaps {
		proto := strings.ToLower(sm.Protocol)
		if sm.Protocol != proto || (proto != "tcp" && proto != "udp") {
			return fmt.Errorf("service map %q protocol must be tcp or udp", sm.Name)
		}
		if sm.LocalPort < 1024 || sm.LocalPort > 65535 {
			return fmt.Errorf("service map %q local_port %d must be 1024..65535", sm.Name, sm.LocalPort)
		}
		endPort := sm.LocalPort
		if sm.LocalEnd != 0 {
			if sm.LocalEnd > 65535 || sm.LocalEnd < sm.LocalPort || sm.LocalEnd-sm.LocalPort > 64 {
				return fmt.Errorf("service map %q invalid local port range %d..%d (max span 64)", sm.Name, sm.LocalPort, sm.LocalEnd)
			}
			endPort = sm.LocalEnd
		}
		// Never let service maps target arbitrary external hosts, metadata, DB, Redis, agent, or Xray API/backbone.
		if sm.RemoteHost != "127.0.0.1" && sm.RemoteHost != "::1" {
			return fmt.Errorf("service map %q remote_host must be an explicitly registered local target (127.0.0.1 or ::1)", sm.Name)
		}
		if sm.RemotePort == exit.AgentPort || sm.RemotePort == exit.XrayPort {
			return fmt.Errorf("service map %q cannot target the exit agent or Xray listener", sm.Name)
		}
		if err := xray.ValidateListenerPort(sm.RemotePort); err != nil {
			return fmt.Errorf("service map %q remote_port %d forbidden: %w", sm.Name, sm.RemotePort, err)
		}
		if sm.ProxyProto2 {
			if proto != "tcp" {
				return errors.New("PROXY protocol v2 is supported for TCP service maps only")
			}
			if !flags.ProxyProtocolV2Enabled || !opts.ProxyProtoV2Approved {
				return fmt.Errorf("service map %q requires proxy_protocol_v2_enabled flag and explicit privacy disclosure approval", sm.Name)
			}
			if sm.RemotePort == xray.BackbonePort {
				return errors.New("PROXY protocol v2 must NEVER be prepended to the Trojan/TLS backbone socket")
			}
		}
		for p := sm.LocalPort; p <= endPort; p++ {
			reservation := SocketReservation{
				NodeID:   edge.ID,
				Protocol: proto,
				BindIP:   "127.0.0.1",
				Port:     p,
				Owner:    "service_map:" + sm.Name,
			}
			if err := CheckSocketConflict(reservation, existing); err != nil {
				return err
			}
			existing = append(existing, reservation)
		}
	}
	return nil
}
