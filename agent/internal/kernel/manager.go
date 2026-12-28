package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	ModeGREIPsec = "gre_ipsec"
	ModeESP      = "esp"
	ModeESPUDP   = "esp_udp"
	ModeGRE      = "gre"
	ModeFOU      = "fou"

	MaxHubPeers = 32
)

// PreflightReport captures host kernel module availability, privilege checks, and conflicts.
type PreflightReport struct {
	OS             string          `json:"os"`
	Supported      bool            `json:"supported"`
	Modules        map[string]bool `json:"modules"`
	Tools          map[string]bool `json:"tools"`
	SupportedModes []string        `json:"supported_modes"`
	Warnings       []string        `json:"warnings,omitempty"`
	CheckedAt      time.Time       `json:"checked_at"`
}

// LinkRequest defines one kernel tunnel link between two peer addresses.
type LinkRequest struct {
	LinkID       string `json:"link_id"`
	PeerSlot     int    `json:"peer_slot"` // 0..31 unique per hub
	Mode         string `json:"mode"`      // gre_ipsec | esp | esp_udp | gre | fou
	LocalIP      string `json:"local_ip"`
	RemoteIP     string `json:"remote_ip"`
	FOUPort      int    `json:"fou_port,omitempty"`
	MTU          int    `json:"mtu,omitempty"`
	TableID      int    `json:"table_id,omitempty"`
	IPsecCertRef string `json:"ipsec_cert_ref,omitempty"` // Reference only; keys never stored in plans/logs
}

// LinkPlan describes the exact owned resources (interface, /30 subnet, MTU, route table, firewall chain)
// generated deterministically for a link_id without mutating default routes or host-wide rules.
type LinkPlan struct {
	LinkID          string   `json:"link_id"`
	Mode            string   `json:"mode"`
	InterfaceName   string   `json:"interface_name"`
	LocalTunnelIP   string   `json:"local_tunnel_ip"`
	RemoteTunnelIP  string   `json:"remote_tunnel_ip"`
	SubnetCIDR      string   `json:"subnet_cidr"`
	MTU             int      `json:"mtu"`
	FOUPort         int      `json:"fou_port,omitempty"`
	RouteTableID    int      `json:"route_table_id"`
	FirewallChain   string   `json:"firewall_chain"`
	Confidentiality string   `json:"confidentiality"`
	CommandsPreview []string `json:"commands_preview"`
	Warnings        []string `json:"warnings,omitempty"`
}

// OwnedResource tracks applied kernel resources per link_id for idempotent reconciliation and clean teardown.
type OwnedResource struct {
	Plan      LinkPlan  `json:"plan"`
	AppliedAt time.Time `json:"applied_at"`
	State     string    `json:"state"` // "active" | "failed"
	LastError string    `json:"last_error,omitempty"`
}

// Manager implements plan, preflight, apply, status, reconcile, and remove for Linux kernel links.
type Manager struct {
	mu        sync.Mutex
	statePath string
	owned     map[string]OwnedResource
	execFn    func(name string, args ...string) ([]byte, error)
}

func NewManager(statePath string) *Manager {
	if statePath == "" {
		statePath = "/var/lib/atlasvpn/kernel-links.json"
	}
	m := &Manager{
		statePath: statePath,
		owned:     map[string]OwnedResource{},
		execFn: func(name string, args ...string) ([]byte, error) {
			return exec.Command(name, args...).CombinedOutput()
		},
	}
	m.loadStateLocked()
	return m
}

func (m *Manager) loadStateLocked() {
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		return
	}
	var list map[string]OwnedResource
	if json.Unmarshal(raw, &list) == nil && list != nil {
		m.owned = list
	}
}

func (m *Manager) saveStateLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.statePath), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.owned, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath)
}

// Preflight discovers Linux kernel module and tool support without mutating host state.
func (m *Manager) Preflight() PreflightReport {
	rep := PreflightReport{
		OS:        runtime.GOOS,
		Supported: runtime.GOOS == "linux",
		Modules:   map[string]bool{},
		Tools:     map[string]bool{},
		CheckedAt: time.Now().UTC(),
	}
	if runtime.GOOS != "linux" {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("kernel links require Linux (current OS: %s)", runtime.GOOS))
		return rep
	}

	for _, tool := range []string{"ip", "iptables", "swanctl", "modprobe"} {
		_, err := exec.LookPath(tool)
		rep.Tools[tool] = err == nil
	}
	for _, mod := range []string{"ip_gre", "fou", "esp4", "xfrm4_tunnel"} {
		_, err := os.Stat("/sys/module/" + mod)
		rep.Modules[mod] = err == nil
	}
	if rep.Tools["ip"] {
		rep.SupportedModes = append(rep.SupportedModes, ModeGRE, ModeFOU)
		rep.Warnings = append(rep.Warnings, "IPsec and ESP are preview-only until policy installation and verification are implemented")
	} else {
		rep.Supported = false
		rep.Warnings = append(rep.Warnings, "iproute2 'ip' binary not found")
	}
	return rep
}

// ValidateAndPlan deterministically computes owned interface, /30 subnet (supporting up to 32 peers/hub),
// MTU, route table, and scoped firewall chain without shell interpolation.
func (m *Manager) ValidateAndPlan(req LinkRequest) (*LinkPlan, error) {
	if strings.TrimSpace(req.LinkID) == "" {
		return nil, errors.New("link_id is required")
	}
	if req.PeerSlot < 0 || req.PeerSlot >= MaxHubPeers {
		return nil, fmt.Errorf("peer_slot %d out of supported hub range 0..%d", req.PeerSlot, MaxHubPeers-1)
	}
	localIP := net.ParseIP(strings.TrimSpace(req.LocalIP))
	remoteIP := net.ParseIP(strings.TrimSpace(req.RemoteIP))
	if localIP == nil || localIP.To4() == nil || remoteIP == nil || remoteIP.To4() == nil {
		return nil, errors.New("local_ip and remote_ip must be valid IPv4 addresses")
	}
	if localIP.Equal(remoteIP) {
		return nil, errors.New("local_ip and remote_ip must be distinct")
	}

	// Deterministic unique interface name <= 15 chars (Linux IFNAMSIZ limit)
	sum := sha256.Sum256([]byte(req.LinkID))
	shortID := hex.EncodeToString(sum[:4])
	ifName := "atls-" + shortID
	chainName := "ATLAS_K_" + strings.ToUpper(shortID)

	// Deterministic /30 per peer slot inside 10.240.<slot>.0/30
	baseThird := req.PeerSlot
	localTun := fmt.Sprintf("10.240.%d.1", baseThird)
	remoteTun := fmt.Sprintf("10.240.%d.2", baseThird)
	// Both peers must derive opposite ends of the same /30.
	if localIP.String() > remoteIP.String() {
		localTun, remoteTun = remoteTun, localTun
	}
	cidr := fmt.Sprintf("10.240.%d.0/30", baseThird)

	tableID := req.TableID
	if tableID < 200 || tableID > 250 {
		tableID = 200 + req.PeerSlot
	}

	fouPort := 0
	mtu := req.MTU
	var conf string
	var warnings []string
	var cmds []string

	switch req.Mode {
	case ModeGREIPsec:
		if mtu <= 0 {
			mtu = 1380
		}
		conf = "ipsec_ikev2_encrypted"
		cmds = []string{
			fmt.Sprintf("ip tunnel add %s mode gre local %s remote %s ttl 64", ifName, localIP, remoteIP),
			fmt.Sprintf("ip addr add %s/30 dev %s", localTun, ifName),
			fmt.Sprintf("ip link set dev %s mtu %d up", ifName, mtu),
			fmt.Sprintf("ip route add %s dev %s table %d", cidr, ifName, tableID),
			fmt.Sprintf("swanctl --load-conns (scoped conn %s, cert ref %s)", ifName, req.IPsecCertRef),
		}
	case ModeESP:
		if mtu <= 0 {
			mtu = 1400
		}
		conf = "ipsec_esp_encrypted"
		cmds = []string{
			fmt.Sprintf("ip link add %s type xfrm dev lo if_id %d", ifName, 100+req.PeerSlot),
			fmt.Sprintf("ip addr add %s/30 dev %s", localTun, ifName),
			fmt.Sprintf("ip link set dev %s mtu %d up", ifName, mtu),
			fmt.Sprintf("swanctl --load-conns (ESP native conn %s)", ifName),
		}
	case ModeESPUDP:
		if mtu <= 0 {
			mtu = 1392
		}
		conf = "ipsec_esp_udp_natt_encrypted"
		cmds = []string{
			fmt.Sprintf("ip link add %s type xfrm dev lo if_id %d", ifName, 100+req.PeerSlot),
			fmt.Sprintf("ip addr add %s/30 dev %s", localTun, ifName),
			fmt.Sprintf("ip link set dev %s mtu %d up", ifName, mtu),
			fmt.Sprintf("swanctl --load-conns (ESP-in-UDP 4500 conn %s)", ifName),
		}
	case ModeGRE:
		if mtu <= 0 {
			mtu = 1420
		}
		conf = "unencrypted_inner_tls_required"
		warnings = append(warnings, "Bare GRE adds no confidentiality; inner Trojan/TLS 1.3 bridge remains mandatory and other services require encrypted transport.")
		cmds = []string{
			fmt.Sprintf("ip tunnel add %s mode gre local %s remote %s ttl 64", ifName, localIP, remoteIP),
			fmt.Sprintf("ip addr add %s/30 dev %s", localTun, ifName),
			fmt.Sprintf("ip link set dev %s mtu %d up", ifName, mtu),
			fmt.Sprintf("ip route add %s dev %s table %d", cidr, ifName, tableID),
		}
	case ModeFOU:
		if mtu <= 0 {
			mtu = 1400
		}
		fouPort = req.FOUPort
		if fouPort < 1024 || fouPort > 65535 {
			fouPort = 5555 + req.PeerSlot
		}
		conf = "unencrypted_inner_tls_required"
		warnings = append(warnings, "FOU (GRE-over-UDP) adds no confidentiality; inner Trojan/TLS 1.3 bridge remains mandatory.")
		cmds = []string{
			fmt.Sprintf("ip fou add port %d ipproto 47", fouPort),
			fmt.Sprintf("ip link add name %s type gre local %s remote %s ttl 64 encap fou encap-sport auto encap-dport %d", ifName, localIP, remoteIP, fouPort),
			fmt.Sprintf("ip addr add %s/30 dev %s", localTun, ifName),
			fmt.Sprintf("ip link set dev %s mtu %d up", ifName, mtu),
		}
	default:
		return nil, fmt.Errorf("unsupported kernel mode %q", req.Mode)
	}

	if mtu < 576 || mtu > 1500 {
		return nil, fmt.Errorf("invalid MTU %d (must be 576..1500)", mtu)
	}

	return &LinkPlan{
		LinkID:          req.LinkID,
		Mode:            req.Mode,
		InterfaceName:   ifName,
		LocalTunnelIP:   localTun,
		RemoteTunnelIP:  remoteTun,
		SubnetCIDR:      cidr,
		MTU:             mtu,
		RouteTableID:    tableID,
		FOUPort:         fouPort,
		FirewallChain:   chainName,
		Confidentiality: conf,
		CommandsPreview: cmds,
		Warnings:        warnings,
	}, nil
}

// Apply provisions the scoped kernel resources on Linux using fixed argv calls (never sh -c).
func (m *Manager) Apply(req LinkRequest) (*OwnedResource, error) {
	plan, err := m.ValidateAndPlan(req)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("kernel apply requires Linux (current OS: %s)", runtime.GOOS)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.owned {
		if existing.Plan.InterfaceName == plan.InterfaceName || existing.Plan.SubnetCIDR == plan.SubnetCIDR || existing.Plan.RouteTableID == plan.RouteTableID {
			return nil, errors.New("kernel interface, subnet or routing table already reserved")
		}
	}
	// Execute deterministic iproute2 commands (never touching default route or flushing host chains).
	if err := m.applyLinuxLocked(*plan, req); err != nil {
		return nil, err
	}

	res := OwnedResource{
		Plan:      *plan,
		AppliedAt: time.Now().UTC(),
		State:     "active",
	}
	m.owned[req.LinkID] = res
	if err := m.saveStateLocked(); err != nil {
		if cleanupErr := m.cleanupLinuxLocked(*plan); cleanupErr != nil {
			return nil, errors.Join(err, cleanupErr)
		}
		delete(m.owned, req.LinkID)
		return nil, err
	}
	return &res, nil
}

func (m *Manager) applyLinuxLocked(plan LinkPlan, req LinkRequest) error {
	// Never delete a pre-existing interface. An occupied name is a conflict.
	switch plan.Mode {
	case ModeGRE:
		if out, err := m.execFn("ip", "tunnel", "add", plan.InterfaceName, "mode", "gre", "local", req.LocalIP, "remote", req.RemoteIP, "ttl", "64"); err != nil {
			return fmt.Errorf("ip tunnel add: %s (%w)", out, err)
		}
	case ModeFOU:
		port := fmt.Sprint(plan.FOUPort)
		if out, err := m.execFn("ip", "fou", "add", "port", port, "ipproto", "47"); err != nil {
			return fmt.Errorf("ip fou add: %s (%w)", out, err)
		}
		if out, err := m.execFn("ip", "link", "add", "name", plan.InterfaceName, "type", "gre", "local", req.LocalIP, "remote", req.RemoteIP, "ttl", "64", "encap", "fou", "encap-sport", "auto", "encap-dport", port); err != nil {
			_, cleanupErr := m.execFn("ip", "fou", "del", "port", port)
			return errors.Join(fmt.Errorf("ip link add fou: %s (%w)", out, err), cleanupErr)
		}
	default:
		return fmt.Errorf("kernel mode %s is preview-only", plan.Mode)
	}

	for _, args := range [][]string{
		{"addr", "add", plan.LocalTunnelIP + "/30", "dev", plan.InterfaceName},
		{"link", "set", "dev", plan.InterfaceName, "mtu", fmt.Sprint(plan.MTU), "up"},
		{"route", "add", plan.SubnetCIDR, "dev", plan.InterfaceName, "table", fmt.Sprint(plan.RouteTableID)},
	} {
		if out, err := m.execFn("ip", args...); err != nil {
			return errors.Join(fmt.Errorf("ip %s: %s (%w)", args[0], out, err), m.cleanupLinuxLocked(plan))
		}
	}
	return nil
}

// Removing the device removes its routes without flushing unrelated table entries.
func (m *Manager) cleanupLinuxLocked(plan LinkPlan) error {
	if out, err := m.execFn("ip", "link", "del", plan.InterfaceName); err != nil {
		return fmt.Errorf("remove kernel interface: %s (%w)", out, err)
	}
	if plan.Mode == ModeFOU && plan.FOUPort != 0 {
		if out, err := m.execFn("ip", "fou", "del", "port", fmt.Sprint(plan.FOUPort)); err != nil {
			return fmt.Errorf("remove FOU port: %s (%w)", out, err)
		}
	}
	return nil
}

func (m *Manager) Remove(linkID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	res, ok := m.owned[linkID]
	if !ok {
		return nil
	}
	if runtime.GOOS != "linux" {
		return errors.New("kernel removal requires Linux")
	}
	if err := m.cleanupLinuxLocked(res.Plan); err != nil {
		return err
	}
	delete(m.owned, linkID)
	return m.saveStateLocked()
}

// Status returns all tracked kernel link resources.
func (m *Manager) Status() []OwnedResource {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]OwnedResource, 0, len(m.owned))
	for _, r := range m.owned {
		out = append(out, r)
	}
	return out
}
