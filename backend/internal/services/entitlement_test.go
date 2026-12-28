package services

import (
	"testing"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

func TestEvaluateEntitlementTwoEdgesTwoExitsRestrictedTrial(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	edge1 := models.Node{ID: uuid.New(), Name: "IR-1", Role: "iran_edge", Region: "IR", PublicIP: "203.0.113.1", XrayPort: 443, IsActive: true, Status: "online"}
	edge2 := models.Node{ID: uuid.New(), Name: "IR-2", Role: "iran_edge", Region: "IR", PublicIP: "203.0.113.2", XrayPort: 443, IsActive: true, Status: "online"}
	exit1 := models.Node{ID: uuid.New(), Name: "FR-1", Role: "foreign_exit", Region: "FR", PublicIP: "198.51.100.1", XrayPort: 443, IsActive: true, Status: "online"}
	exit2 := models.Node{ID: uuid.New(), Name: "DE-1", Role: "foreign_exit", Region: "DE", PublicIP: "198.51.100.2", XrayPort: 443, IsActive: true, Status: "online"}

	rt1 := models.NodeRoute{ID: uuid.New(), Name: "IR1->FR1", IranNodeID: edge1.ID, ForeignNodeID: exit1.ID, ListenPort: 443, IsActive: true, Priority: 1}
	rt2 := models.NodeRoute{ID: uuid.New(), Name: "IR1->DE1", IranNodeID: edge1.ID, ForeignNodeID: exit2.ID, ListenPort: 2053, IsActive: true, Priority: 2}
	rt3 := models.NodeRoute{ID: uuid.New(), Name: "IR2->DE1", IranNodeID: edge2.ID, ForeignNodeID: exit2.ID, ListenPort: 443, IsActive: true, Priority: 1}

	snap := EntitlementSnapshot{
		Now:          now,
		AutoFailover: true,
		Nodes:        []models.Node{edge1, edge2, exit1, exit2},
		Routes:       []models.NodeRoute{rt1, rt2, rt3},
	}

	exp := now.Add(24 * time.Hour)
	trial := models.Subscription{
		ID:             uuid.New(),
		Status:         "active",
		DataLimitBytes: 500 << 20,
		ExpiresAt:      &exp,
		AllowedNodeIDs: []uuid.UUID{exit1.ID},
		IsTrial:        true,
	}

	dec := EvaluateEntitlement(snap, trial, true)
	if !dec.Allowed || len(dec.PermittedRoutes) != 1 {
		t.Fatalf("expected exactly 1 permitted route for restricted trial, got allowed=%v routes=%d (%s)", dec.Allowed, len(dec.PermittedRoutes), dec.Reason)
	}
	if !dec.PermittedListenerIDs[ListenerID(edge1.ID, "vless-in")] {
		t.Fatal("expected trial to be permitted on edge1:vless-in")
	}
	if dec.PermittedListenerIDs[ListenerID(edge1.ID, "vless-in-2053")] || dec.PermittedListenerIDs[ListenerID(edge2.ID, "vless-in")] {
		t.Fatal("trial must NOT be permitted on non-assigned listeners")
	}

	// Failed restriction lookup must fail closed (never widen access)
	failedDec := EvaluateEntitlement(snap, models.Subscription{ID: trial.ID, Status: "active"}, false)
	if failedDec.Allowed || len(failedDec.PermittedRoutes) != 0 {
		t.Fatal("expected fail-closed when restriction lookup fails")
	}

	// Malformed or deleted restricted target must fail closed
	deletedDec := EvaluateEntitlement(snap, models.Subscription{ID: trial.ID, Status: "active", AllowedNodeIDs: []uuid.UUID{uuid.New()}}, true)
	if deletedDec.Allowed || deletedDec.Reason != "restricted_target_missing" {
		t.Fatalf("expected restricted_target_missing, got allowed=%v reason=%s", deletedDec.Allowed, deletedDec.Reason)
	}
}

func TestEvaluateEntitlementNoImplicitDirectExitWhenEdgesKilled(t *testing.T) {
	now := time.Now().UTC()
	edge1 := models.Node{ID: uuid.New(), Name: "IR-1", Role: "iran_edge", IsActive: true, IsKilled: true, Status: "killed"}
	exit1 := models.Node{ID: uuid.New(), Name: "FR-1", Role: "foreign_exit", IsActive: true, IsKilled: false, Status: "online", AllowDirectExit: false}

	snap := EntitlementSnapshot{
		Now:          now,
		AutoFailover: true,
		Nodes:        []models.Node{edge1, exit1},
	}
	sub := models.Subscription{ID: uuid.New(), Status: "active"}
	dec := EvaluateEntitlement(snap, sub, true)
	if dec.Allowed || len(dec.PermittedRoutes) != 0 {
		t.Fatalf("bridge-only exit must NOT be published directly when all edges are killed; got %+v", dec)
	}
}

func TestEvaluateEntitlementTimeFreezeAndQuota(t *testing.T) {
	frozenAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	now := frozenAt.Add(3 * time.Hour)
	storedExp := frozenAt.Add(1 * time.Hour) // Would be expired without freeze!

	edge := models.Node{ID: uuid.New(), Name: "IR-1", Role: "iran_edge", PublicIP: "203.0.113.1", XrayPort: 443, IsActive: true, Status: "online"}
	exit := models.Node{ID: uuid.New(), Name: "FR-1", Role: "foreign_exit", PublicIP: "198.51.100.1", XrayPort: 443, IsActive: true, Status: "online"}
	edge.UpstreamNodeID = &exit.ID

	snap := EntitlementSnapshot{
		Now:          now,
		TimeFrozen:   true,
		TimeFrozenAt: &frozenAt,
		AutoFailover: true,
		Nodes:        []models.Node{edge, exit},
	}

	sub := models.Subscription{
		ID:              uuid.New(),
		Status:          "active",
		DataLimitBytes:  10 << 30,
		BilledUsedBytes: 2 << 30,
		ExpiresAt:       &storedExp,
		CreatedAt:       frozenAt.Add(-24 * time.Hour),
	}
	dec := EvaluateEntitlement(snap, sub, true)
	if !dec.Allowed || dec.EffectiveStatus != "frozen" {
		t.Fatalf("expected frozen allowed subscription, got allowed=%v status=%s reason=%s", dec.Allowed, dec.EffectiveStatus, dec.Reason)
	}
	wantExp := storedExp.Add(3 * time.Hour)
	if dec.EffectiveExpiresAt == nil || !dec.EffectiveExpiresAt.Equal(wantExp) {
		t.Fatalf("expected shifted expiry %v, got %v", wantExp, dec.EffectiveExpiresAt)
	}

	// Quota exhaustion MUST still block even while frozen!
	sub.BilledUsedBytes = 10 << 30
	decLimited := EvaluateEntitlement(snap, sub, true)
	if decLimited.Allowed || decLimited.EffectiveStatus != "limited" {
		t.Fatalf("expected quota exhaustion to block during freeze, got allowed=%v status=%s", decLimited.Allowed, decLimited.EffectiveStatus)
	}
}

func TestCalculateBilledBytesFixedPoint(t *testing.T) {
	billed, mult := CalculateBilledBytes(1000, 1.0, 1.5, 1.0)
	if billed != 1500 || mult != 1.5 {
		t.Fatalf("got billed=%d mult=%v", billed, mult)
	}
	billed2, _ := CalculateBilledBytes(1001, 1.0, 1.0, 1.0)
	if billed2 != 1001 {
		t.Fatalf("expected exact 1001, got %d", billed2)
	}
}
