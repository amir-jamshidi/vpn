package services

import (
	"testing"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

func TestComputeSlotAllocation(t *testing.T) {
	f, r := models.ComputeSlotAllocation(models.TunnelModeAutomatic, 2)
	if f != 1 || r != 1 {
		t.Fatalf("expected 1/1 for automatic(2), got %d/%d", f, r)
	}
	f, r = models.ComputeSlotAllocation(models.TunnelModeAutomatic, 5)
	if f != 3 || r != 2 {
		t.Fatalf("expected 3/2 (odd extra to forward) for automatic(5), got %d/%d", f, r)
	}
	f, r = models.ComputeSlotAllocation(models.TunnelModeReverse, 4)
	if f != 0 || r != 4 {
		t.Fatalf("expected 0/4 for reverse(4), got %d/%d", f, r)
	}
}

func TestBindScopesConflictAndSocketReservation(t *testing.T) {
	if !BindScopesConflict("0.0.0.0", "127.0.0.1") {
		t.Fatal("0.0.0.0 must conflict with 127.0.0.1")
	}
	if !BindScopesConflict("::", "127.0.0.1") {
		t.Fatal(":: must conflict with IPv4 binds")
	}
	if BindScopesConflict("127.0.0.1", "10.0.0.2") {
		t.Fatal("distinct unicast IPv4 addresses should not conflict")
	}

	nodeID := uuid.New()
	existing := []SocketReservation{
		{NodeID: nodeID, Protocol: "tcp", BindIP: "0.0.0.0", Port: 14443, Owner: "existing_route"},
	}
	if err := CheckSocketConflict(SocketReservation{
		NodeID: nodeID, Protocol: "tcp", BindIP: "127.0.0.1", Port: 14443, Owner: "candidate",
	}, existing); err == nil {
		t.Fatal("expected wildcard conflict with 127.0.0.1:14443")
	}
	// UDP on same port should not conflict with TCP
	if err := CheckSocketConflict(SocketReservation{
		NodeID: nodeID, Protocol: "udp", BindIP: "0.0.0.0", Port: 14443, Owner: "udp_candidate",
	}, existing); err != nil {
		t.Fatalf("unexpected UDP/TCP conflict: %v", err)
	}
	// Reserved system port 2087 must always fail
	if err := CheckSocketConflict(SocketReservation{
		NodeID: nodeID, Protocol: "tcp", BindIP: "127.0.0.1", Port: 2087, Owner: "backbone_collision",
	}, nil); err == nil {
		t.Fatal("expected system port 2087 to be rejected")
	}
}

func TestValidateTunnelLinkInvariants(t *testing.T) {
	edge := &models.Node{
		ID: uuid.New(), Name: "ir-edge", Role: "iran_edge", PublicIP: "203.0.113.10",
		ListenBindIP: "0.0.0.0", IsActive: true,
		Capabilities: models.AgentCapabilities{
			TunnelEngine:        true,
			SupportedModes:      []string{"forward", "reverse", "automatic"},
			SupportedTransports: []string{"tls", "ws", "grpc", "quic", "kcp", "ssh"},
		},
	}
	exit := &models.Node{
		ID: uuid.New(), Name: "fr-exit", Role: "foreign_exit", PublicIP: "198.51.100.20",
		ListenBindIP: "0.0.0.0", IsActive: true,
		Capabilities: models.AgentCapabilities{
			TunnelEngine:        true,
			SupportedModes:      []string{"forward", "reverse", "automatic"},
			SupportedTransports: []string{"tls", "ws", "grpc", "quic", "kcp", "ssh"},
		},
	}

	flags := models.TunnelFeatureFlags{
		TunnelsEnabled:       true,
		AutomaticModeEnabled: true,
	}

	// Disabled feature flag must reject
	if err := ValidateTunnelLink(TunnelValidationInput{
		Link: models.TunnelLink{Name: "l1", EdgeNodeID: edge.ID, ExitNodeID: exit.ID, Mode: "reverse", CarrierCount: 2, LoopbackPort: 18001},
		Endpoints: []models.TunnelEndpoint{
			{Direction: "reverse", Position: 0, PeerAddress: edge.PublicIP, Port: 19443, Transport: "tls"},
		},
		EdgeNode: edge, ExitNode: exit, Flags: models.TunnelFeatureFlags{},
	}); err == nil {
		t.Fatal("expected rejection when tunnels_enabled=false")
	}

	// Peer address ownership mismatch must reject
	if err := ValidateTunnelLink(TunnelValidationInput{
		Link: models.TunnelLink{Name: "l1", EdgeNodeID: edge.ID, ExitNodeID: exit.ID, Mode: "reverse", CarrierCount: 2, LoopbackPort: 18001},
		Endpoints: []models.TunnelEndpoint{
			{Direction: "reverse", Position: 0, PeerAddress: "1.2.3.4", Port: 19443, Transport: "tls"},
		},
		EdgeNode: edge, ExitNode: exit, Flags: flags, RequireCaps: true,
	}); err == nil {
		t.Fatal("expected rejection for unowned peer_address")
	}

	// Automatic mode missing reverse endpoint must reject
	if err := ValidateTunnelLink(TunnelValidationInput{
		Link: models.TunnelLink{Name: "auto1", EdgeNodeID: edge.ID, ExitNodeID: exit.ID, Mode: "automatic", CarrierCount: 2, LoopbackPort: 18002},
		Endpoints: []models.TunnelEndpoint{
			{Direction: "forward", Position: 0, PeerAddress: exit.PublicIP, Port: 19444, Transport: "tls"},
		},
		EdgeNode: edge, ExitNode: exit, Flags: flags, RequireCaps: true,
	}); err == nil {
		t.Fatal("expected automatic mode without reverse endpoint to fail")
	}

	// Valid automatic link with both directions passes
	if err := ValidateTunnelLink(TunnelValidationInput{
		Link: models.TunnelLink{Name: "auto1", EdgeNodeID: edge.ID, ExitNodeID: exit.ID, Mode: "automatic", CarrierCount: 4, LoopbackPort: 18002},
		Endpoints: []models.TunnelEndpoint{
			{Direction: "forward", Position: 0, PeerAddress: exit.PublicIP, Port: 19444, Transport: "tls"},
			{Direction: "reverse", Position: 0, PeerAddress: edge.PublicIP, Port: 19445, Transport: "tls"},
		},
		EdgeNode: edge, ExitNode: exit, Flags: flags, RequireCaps: true,
	}); err != nil {
		t.Fatalf("expected valid automatic link to pass, got: %v", err)
	}

	// Experimental transport without lab_mode + flag must fail
	if err := ValidateTunnelLink(TunnelValidationInput{
		Link: models.TunnelLink{Name: "exp1", EdgeNodeID: edge.ID, ExitNodeID: exit.ID, Mode: "forward", CarrierCount: 1, LoopbackPort: 18003},
		Endpoints: []models.TunnelEndpoint{
			{Direction: "forward", Position: 0, PeerAddress: exit.PublicIP, Port: 19446, Transport: "dns_udp"},
		},
		EdgeNode: edge, ExitNode: exit, Flags: flags,
	}); err == nil {
		t.Fatal("expected experimental transport without lab flag to fail")
	}
}

func TestCentralizedRouteOrderingAndDisabledFirstRoute(t *testing.T) {
	edge := models.Node{ID: uuid.New(), Name: "ir-1", Role: "iran_edge", PublicIP: "203.0.113.10", IsActive: true, Status: "online"}
	exitA := models.Node{ID: uuid.New(), Name: "fr-a", Role: "foreign_exit", Region: "FR", PublicIP: "198.51.100.1", IsActive: true, Status: "online"}
	exitB := models.Node{ID: uuid.New(), Name: "de-b", Role: "foreign_exit", Region: "DE", PublicIP: "198.51.100.2", IsActive: true, Status: "online"}
	exitC := models.Node{ID: uuid.New(), Name: "nl-c", Role: "foreign_exit", Region: "NL", PublicIP: "198.51.100.3", IsActive: true, Status: "online"}

	// Equal priority routes with disabled lowest-port route
	rDisabled := models.NodeRoute{ID: uuid.New(), Name: "r-disabled", IranNodeID: edge.ID, ForeignNodeID: exitA.ID, ListenPort: 443, Priority: 0, IsActive: false}
	rHighPort := models.NodeRoute{ID: uuid.New(), Name: "r-2053", IranNodeID: edge.ID, ForeignNodeID: exitB.ID, ListenPort: 2053, Priority: 0, IsActive: true}
	rLowPort := models.NodeRoute{ID: uuid.New(), Name: "r-8443", IranNodeID: edge.ID, ForeignNodeID: exitC.ID, ListenPort: 1443, Priority: 0, IsActive: true}

	snap := EntitlementSnapshot{
		Now:          time.Now().UTC(),
		AutoFailover: true,
		Nodes:        []models.Node{edge, exitA, exitB, exitC},
		Routes:       []models.NodeRoute{rDisabled, rHighPort, rLowPort},
	}

	// Restricted sub allowed only on exitB
	sub := models.Subscription{
		ID: uuid.New(), Name: "sub-b", Status: "active", ProvisioningState: "ready",
		AllowedNodeIDs: []uuid.UUID{exitB.ID},
	}
	dec := EvaluateEntitlement(snap, sub, true)
	if !dec.Allowed || len(dec.PermittedRoutes) != 1 {
		t.Fatalf("expected 1 permitted route for exitB, got allowed=%v len=%d", dec.Allowed, len(dec.PermittedRoutes))
	}
	// Because rDisabled is inactive, rLowPort (1443) gets vless-in (index 0) and rHighPort (2053) gets vless-in-2053 (index 1).
	if dec.PermittedRoutes[0].InboundTag != "vless-in-2053" {
		t.Fatalf("expected rHighPort to receive vless-in-2053, got %s", dec.PermittedRoutes[0].InboundTag)
	}

	// Verify automatic degraded_redundancy keeps route healthy while down suppresses it
	linkID := uuid.New()
	rLinked := models.NodeRoute{ID: uuid.New(), Name: "r-linked", IranNodeID: edge.ID, ForeignNodeID: exitB.ID, ListenPort: 2053, Priority: 0, IsActive: true, LinkID: &linkID}
	snap.Routes = []models.NodeRoute{rLinked}
	snap.TunnelLinks = []models.TunnelLink{{
		ID: linkID, EdgeNodeID: edge.ID, ExitNodeID: exitB.ID, Mode: "automatic", Enabled: true, State: "active",
		LastHealth: models.TunnelLinkHealth{RedundancyState: "degraded_redundancy"},
	}}
	decDegraded := EvaluateEntitlement(snap, sub, true)
	if !decDegraded.Allowed || len(decDegraded.PermittedRoutes) != 1 {
		t.Fatal("degraded_redundancy standby outage must NOT suppress a working route")
	}

	snap.TunnelLinks[0].LastHealth.RedundancyState = "down"
	decDown := EvaluateEntitlement(snap, sub, true)
	if decDown.Allowed {
		t.Fatal("expected down link to fail closed under AutoFailover")
	}
}
