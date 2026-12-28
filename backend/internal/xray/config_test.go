package xray

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

func makeValidNode(t *testing.T, role, ip string) models.Node {
	t.Helper()
	keys, err := GenerateRealityKeys()
	if err != nil {
		t.Fatal(err)
	}
	rc := models.RealityConfig{
		PrivateKey:  keys.PrivateKey,
		PublicKey:   keys.PublicKey,
		ShortID:     keys.ShortID,
		SNI:         "www.microsoft.com",
		Dest:        "www.microsoft.com:443",
		Fingerprint: "chrome",
		Flow:        "xtls-rprx-vision",
	}
	raw, _ := json.Marshal(rc)
	n := models.Node{
		ID:             uuid.New(),
		Name:           role + "-test",
		Role:           role,
		Region:         "FR",
		PublicIP:       ip,
		XrayPort:       443,
		Protocol:       "vless_reality",
		ProtocolConfig: raw,
		IsActive:       true,
	}
	if role == "foreign_exit" {
		n.BridgeSecret = "dedicated-bridge-secret-32bytes-xyz!"
	}
	return n
}

func TestBuildNodeConfigFailClosedOnEdgeWithoutExit(t *testing.T) {
	edge := makeValidNode(t, "iran_edge", "203.0.113.10")
	if _, err := BuildNodeConfig(&edge, nil, nil); err == nil {
		t.Fatal("expected Iran edge with no usable exit to fail closed")
	}
	killedExit := makeValidNode(t, "foreign_exit", "198.51.100.10")
	killedExit.IsKilled = true
	if _, err := BuildNodeConfig(&edge, &killedExit, nil); err == nil {
		t.Fatal("expected Iran edge with killed exit to fail closed")
	}
}

func TestBuildNodeConfigRejectsCFWorkerAndMissingBridgeSecret(t *testing.T) {
	edge := makeValidNode(t, "iran_edge", "203.0.113.10")
	exit := makeValidNode(t, "foreign_exit", "198.51.100.10")

	// Reject CFWorkerHost
	var rc models.RealityConfig
	_ = json.Unmarshal(exit.ProtocolConfig, &rc)
	rc.CFWorkerHost = "bad.workers.dev"
	exit.ProtocolConfig, _ = json.Marshal(rc)
	if _, err := BuildNodeConfig(&edge, &exit, nil); err == nil {
		t.Fatal("expected quarantined CFWorkerHost to be rejected")
	}

	// Reject foreign exit without dedicated bridge secret
	exit2 := makeValidNode(t, "foreign_exit", "198.51.100.11")
	exit2.BridgeSecret = ""
	if _, err := BuildNodeConfig(&exit2, nil, nil); err == nil {
		t.Fatal("expected foreign exit without bridge_secret to be rejected")
	}
}

func TestBuildNodeConfigPerInboundFilteringAndBridgeOnlyExit(t *testing.T) {
	edge := makeValidNode(t, "iran_edge", "203.0.113.10")
	exit1 := makeValidNode(t, "foreign_exit", "198.51.100.1")
	exit2 := makeValidNode(t, "foreign_exit", "198.51.100.2")

	trialSub := models.Subscription{
		ID:             uuid.New(),
		XrayUUID:       uuid.New(),
		AllowedNodeIDs: []uuid.UUID{exit1.ID},
	}
	normalSub := models.Subscription{
		ID:       uuid.New(),
		XrayUUID: uuid.New(),
	}

	rt1 := RouteTarget{Route: models.NodeRoute{ID: uuid.New(), IranNodeID: edge.ID, ForeignNodeID: exit1.ID, ListenPort: 443, IsActive: true}, Foreign: &exit1}
	rt2 := RouteTarget{Route: models.NodeRoute{ID: uuid.New(), IranNodeID: edge.ID, ForeignNodeID: exit2.ID, ListenPort: 2053, IsActive: true}, Foreign: &exit2}

	raw, err := BuildNodeConfig(&edge, nil, []models.Subscription{trialSub, normalSub}, rt1, rt2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var parsed struct {
		Inbounds []struct {
			Tag      string `json:"tag"`
			Protocol string `json:"protocol"`
			Settings struct {
				Clients []XrayClient `json:"clients"`
			} `json:"settings"`
			StreamSettings struct {
				RealitySettings struct {
					ShortIDs []string `json:"shortIds"`
				} `json:"realitySettings"`
			} `json:"streamSettings"`
		} `json:"inbounds"`
		Outbounds []struct {
			Tag string `json:"tag"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}

	// First outbound must be "blocked" (fail-closed default) and NO "direct" when IranDirect is false
	if parsed.Outbounds[0].Tag != "blocked" {
		t.Fatalf("expected first outbound to be blocked, got %s", parsed.Outbounds[0].Tag)
	}
	for _, ob := range parsed.Outbounds {
		if ob.Tag == "direct" {
			t.Fatal("direct outbound must not be emitted when no subscription enabled IranDirect")
		}
	}

	for _, ib := range parsed.Inbounds {
		if ib.Protocol != "vless" {
			continue
		}
		for _, sid := range ib.StreamSettings.RealitySettings.ShortIDs {
			if sid == "" {
				t.Fatal("empty shortId must never be emitted")
			}
		}
		hasTrial := false
		for _, cl := range ib.Settings.Clients {
			if cl.ID == trialSub.XrayUUID.String() {
				hasTrial = true
			}
		}
		if ib.Tag == "vless-in" && !hasTrial {
			t.Fatal("trial sub must be present on assigned listener vless-in")
		}
		if ib.Tag == "vless-in-2053" && hasTrial {
			t.Fatal("trial sub must NOT be installed on unassigned listener vless-in-2053")
		}
	}

	// Bridge-only foreign exit must NOT expose vless-in by default
	exitCfg, err := BuildNodeConfig(&exit1, nil, []models.Subscription{normalSub})
	if err != nil {
		t.Fatalf("foreign exit build failed: %v", err)
	}
	if strings.Contains(string(exitCfg), `"vless-in"`) {
		t.Fatal("bridge-only foreign exit must not expose public vless-in inbound")
	}
	if !strings.Contains(string(exitCfg), `"minVersion": "1.3"`) {
		t.Fatal("foreign exit backbone must enforce TLS 1.3 minimum")
	}
}

func TestMihomoYAMLAndIPv6VLESSURI(t *testing.T) {
	node := makeValidNode(t, "iran_edge", "2001:db8::10")
	var rc models.RealityConfig
	_ = json.Unmarshal(node.ProtocolConfig, &rc)
	rc.ShortID = "0012ab34" // Leading-zero hex short ID must stay quoted in YAML!
	node.ProtocolConfig, _ = json.Marshal(rc)

	sub := &models.Subscription{ID: uuid.New(), XrayUUID: uuid.New()}
	uri := BuildVlessRealityURIWithPortAndRemark(&node, sub, 2053, "مسیر آلمان 🇩🇪")
	if !strings.Contains(uri, "@[2001:db8::10]:2053?") {
		t.Fatalf("expected bracketed IPv6 host:port in URI, got: %s", uri)
	}

	e1 := NewMihomoProxyEntry(&node, sub.XrayUUID.String(), 443, "سرور فرانسه")
	e2 := NewMihomoProxyEntry(&node, sub.XrayUUID.String(), 2053, "سرور فرانسه") // duplicate name
	yml := BuildMihomoYAML("AtlasVPN", []MihomoProxyEntry{e1, e2})

	for _, want := range []string{
		`short-id: "0012ab34"`,
		`name: "سرور فرانسه"`,
		`name: "سرور فرانسه (2)"`,
		`type: select`,
		`- MATCH,AtlasVPN`,
	} {
		if !strings.Contains(yml, want) {
			t.Errorf("Mihomo YAML missing %s:\n%s", want, yml)
		}
	}
	if strings.Contains(yml, "DIRECT") || strings.Contains(yml, "skip-cert-verify") {
		t.Fatalf("Mihomo YAML must not contain DIRECT fallback or skip-cert-verify:\n%s", yml)
	}
}

func TestBuildNodeConfigPooledLinksAndFailClosedMissingLink(t *testing.T) {
	edge := makeValidNode(t, "iran_edge", "203.0.113.10")
	exit := makeValidNode(t, "foreign_exit", "198.51.100.55")
	exit.ListenBindIP = "198.51.100.55" // Non-loopback specific bind should trigger backbone-local-in

	linkA := models.TunnelLink{
		ID: uuid.New(), Name: "rev-a", EdgeNodeID: edge.ID, ExitNodeID: exit.ID,
		Mode: models.TunnelModeReverse, LoopbackPort: 18101, Enabled: true, State: "active",
	}
	linkB := models.TunnelLink{
		ID: uuid.New(), Name: "auto-b", EdgeNodeID: edge.ID, ExitNodeID: exit.ID,
		Mode: models.TunnelModeAutomatic, LoopbackPort: 18102, Enabled: true, State: "active",
	}
	missingLinkID := uuid.New()

	sub := models.Subscription{ID: uuid.New(), XrayUUID: uuid.New()}

	rtA := RouteTarget{
		Route:   models.NodeRoute{ID: uuid.New(), IranNodeID: edge.ID, ForeignNodeID: exit.ID, ListenPort: 443, IsActive: true, LinkID: &linkA.ID},
		Foreign: &exit, InboundTag: "vless-in", Link: &linkA, TunnelDialAddr: "127.0.0.1", TunnelDialPort: linkA.LoopbackPort,
	}
	rtB := RouteTarget{
		Route:   models.NodeRoute{ID: uuid.New(), IranNodeID: edge.ID, ForeignNodeID: exit.ID, ListenPort: 2053, IsActive: true, LinkID: &linkB.ID},
		Foreign: &exit, InboundTag: "vless-in-2053", Link: &linkB, TunnelDialAddr: "127.0.0.1", TunnelDialPort: linkB.LoopbackPort,
	}
	rtBroken := RouteTarget{
		Route:   models.NodeRoute{ID: uuid.New(), IranNodeID: edge.ID, ForeignNodeID: exit.ID, ListenPort: 2083, IsActive: true, LinkID: &missingLinkID},
		Foreign: &exit, InboundTag: "vless-in-2083", Link: nil,
	}

	raw, err := BuildNodeConfig(&edge, nil, []models.Subscription{sub}, rtA, rtB, rtBroken)
	if err != nil {
		t.Fatalf("BuildNodeConfig failed: %v", err)
	}

	var parsed struct {
		Outbounds []struct {
			Tag      string `json:"tag"`
			Protocol string `json:"protocol"`
			Settings struct {
				Servers []struct {
					Address  string `json:"address"`
					Port     int    `json:"port"`
					Password string `json:"password"`
				} `json:"servers"`
			} `json:"settings"`
			StreamSettings struct {
				TLSSettings struct {
					ServerName    string `json:"serverName"`
					MinVersion    string `json:"minVersion"`
					AllowInsecure bool   `json:"allowInsecure"`
				} `json:"tlsSettings"`
			} `json:"streamSettings"`
		} `json:"outbounds"`
		Routing struct {
			Rules []struct {
				InboundTag  []string `json:"inboundTag"`
				OutboundTag string   `json:"outboundTag"`
			} `json:"rules"`
		} `json:"routing"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}

	tagA := ForeignOutboundTag(exit.ID.String(), linkA.ID.String())
	tagB := ForeignOutboundTag(exit.ID.String(), linkB.ID.String())
	foundA, foundB := false, false
	for _, ob := range parsed.Outbounds {
		if ob.Tag == tagA {
			foundA = true
			if ob.Settings.Servers[0].Address != "127.0.0.1" || ob.Settings.Servers[0].Port != 18101 {
				t.Fatalf("expected linkA to dial 127.0.0.1:18101, got %s:%d", ob.Settings.Servers[0].Address, ob.Settings.Servers[0].Port)
			}
			if ob.StreamSettings.TLSSettings.ServerName != exit.PublicIP {
				t.Fatalf("expected preserved real exit serverName %s, got %s", exit.PublicIP, ob.StreamSettings.TLSSettings.ServerName)
			}
			if ob.StreamSettings.TLSSettings.MinVersion != "1.3" || ob.StreamSettings.TLSSettings.AllowInsecure {
				t.Fatal("expected strict TLS 1.3 and allowInsecure=false")
			}
		}
		if ob.Tag == tagB {
			foundB = true
			if ob.Settings.Servers[0].Port != 18102 {
				t.Fatalf("expected linkB to dial 18102, got %d", ob.Settings.Servers[0].Port)
			}
		}
		if ob.Tag == "exit-"+exit.ID.String() {
			t.Fatal("missing linked state must NEVER fall through to direct exit outbound")
		}
	}
	if !foundA || !foundB {
		t.Fatalf("expected separate keyed outbounds for two links to same exit (foundA=%v, foundB=%v)", foundA, foundB)
	}

	// Verify rtBroken routed to "blocked"
	brokenBlocked := false
	for _, rule := range parsed.Routing.Rules {
		if len(rule.InboundTag) == 1 && rule.InboundTag[0] == "vless-in-2083" && rule.OutboundTag == "blocked" {
			brokenBlocked = true
		}
	}
	if !brokenBlocked {
		t.Fatal("expected route with missing link to fail closed to 'blocked' outbound")
	}

	// Verify foreign exit with specific ListenBindIP gets dedicated backbone-local-in on 127.0.0.1:2087
	exitCfg, err := BuildNodeConfig(&exit, nil, []models.Subscription{sub})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exitCfg), `"backbone-local-in"`) {
		t.Fatal("expected foreign exit with specific ListenBindIP to include backbone-local-in on 127.0.0.1:2087")
	}
}
