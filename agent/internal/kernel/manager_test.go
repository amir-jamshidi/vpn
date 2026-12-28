package kernel

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelPlanValidationAndHub32Peers(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "kernel-state.json"))

	// Validate all 5 kernel modes and distinct subnets/interfaces for 32 hub peers
	seenIf := map[string]bool{}
	seenSubnet := map[string]bool{}
	modes := []string{ModeGREIPsec, ModeESP, ModeESPUDP, ModeGRE, ModeFOU}

	for slot := 0; slot < MaxHubPeers; slot++ {
		mode := modes[slot%len(modes)]
		plan, err := mgr.ValidateAndPlan(LinkRequest{
			LinkID:   "link-hub-peer-" + string(rune('A'+slot)),
			PeerSlot: slot,
			Mode:     mode,
			LocalIP:  "203.0.113.10",
			RemoteIP: "198.51.100.20",
		})
		if err != nil {
			t.Fatalf("slot %d (%s) failed: %v", slot, mode, err)
		}
		if len(plan.InterfaceName) > 15 {
			t.Fatalf("interface name %q exceeds Linux 15-char IFNAMSIZ", plan.InterfaceName)
		}
		if seenIf[plan.InterfaceName] {
			t.Fatalf("duplicate interface name %q", plan.InterfaceName)
		}
		seenIf[plan.InterfaceName] = true
		if seenSubnet[plan.SubnetCIDR] {
			t.Fatalf("duplicate subnet %q", plan.SubnetCIDR)
		}
		seenSubnet[plan.SubnetCIDR] = true
		if (mode == ModeGRE || mode == ModeFOU) && len(plan.Warnings) == 0 {
			t.Fatalf("expected confidentiality warning for bare %s mode", mode)
		}
		for _, c := range plan.CommandsPreview {
			if strings.Contains(c, "default") || strings.Contains(c, "iptables -F") {
				t.Fatalf("forbidden host-wide command in preview: %s", c)
			}
		}
	}

	// Slot 32 must be rejected (max 32 peers per hub: 0..31)
	if _, err := mgr.ValidateAndPlan(LinkRequest{
		LinkID: "overflow", PeerSlot: 32, Mode: ModeGREIPsec, LocalIP: "203.0.113.10", RemoteIP: "198.51.100.20",
	}); err == nil {
		t.Fatal("expected peer_slot=32 to be rejected")
	}

	// Same local and remote IP must be rejected
	if _, err := mgr.ValidateAndPlan(LinkRequest{
		LinkID: "sameip", PeerSlot: 0, Mode: ModeGREIPsec, LocalIP: "203.0.113.10", RemoteIP: "203.0.113.10",
	}); err == nil {
		t.Fatal("expected identical local/remote IP to be rejected")
	}
}

func TestKernelApplyProtectsExistingInterfacesAndRequiresIPsec(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "state.json"))
	var commands []string
	mgr.execFn = func(name string, args ...string) ([]byte, error) {
		commands = append(commands, name+" "+strings.Join(args, " "))
		return nil, errors.New("resource exists")
	}
	req := LinkRequest{LinkID: "link-1", LocalIP: "203.0.113.10", RemoteIP: "198.51.100.20"}
	for _, mode := range []string{ModeGREIPsec, ModeESP, ModeESPUDP, ModeGRE} {
		req.Mode = mode
		plan, err := mgr.ValidateAndPlan(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.applyLinuxLocked(*plan, req); err == nil {
			t.Fatalf("%s unexpectedly succeeded", mode)
		}
		reverse := req
		reverse.LocalIP, reverse.RemoteIP = req.RemoteIP, req.LocalIP
		other, err := mgr.ValidateAndPlan(reverse)
		if err != nil || plan.LocalTunnelIP != other.RemoteTunnelIP || plan.RemoteTunnelIP != other.LocalTunnelIP {
			t.Fatalf("peers disagree on addresses for %s: %v", mode, err)
		}
	}
	if len(commands) != 1 || !strings.HasPrefix(commands[0], "ip tunnel add ") {
		t.Fatalf("unexpected host mutations: %v", commands)
	}
}
