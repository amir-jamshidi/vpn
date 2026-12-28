package services

import (
	"testing"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

func TestEvaluateGroupPolicyRestrictionAndFailoverAndWeights(t *testing.T) {
	edge := models.Node{ID: uuid.New(), Name: "ir-edge", Role: "iran_edge", PublicIP: "203.0.113.10", IsActive: true, Status: "online"}
	exitA := models.Node{ID: uuid.New(), Name: "exit-a", Role: "foreign_exit", Region: "FR", PublicIP: "198.51.100.1", IsActive: true, Status: "online"}
	exitB := models.Node{ID: uuid.New(), Name: "exit-b", Role: "foreign_exit", Region: "DE", PublicIP: "198.51.100.2", IsActive: true, Status: "online"}
	exitSpare := models.Node{ID: uuid.New(), Name: "exit-spare", Role: "foreign_exit", Region: "NL", PublicIP: "198.51.100.3", IsActive: true, Status: "online"}

	group := models.TunnelRouteGroup{
		ID: uuid.New(), Name: "eu-weighted", EdgeNodeID: edge.ID, ListenPort: 2053, Policy: "weighted", IsActive: true,
		Members: []models.TunnelRouteGroupMember{
			{ID: uuid.New(), ExitNodeID: exitA.ID, Weight: 300, Priority: 0, IsActive: true},
			{ID: uuid.New(), ExitNodeID: exitB.ID, Weight: 100, Priority: 1, IsActive: true},
			{ID: uuid.New(), ExitNodeID: exitSpare.ID, Weight: 100, Priority: 10, IsSpare: true, IsActive: true},
		},
	}

	snap := EntitlementSnapshot{
		Now:   time.Now().UTC(),
		Nodes: []models.Node{edge, exitA, exitB, exitSpare},
	}

	// 1. User restricted to exit A MUST ONLY see exit A, NEVER B or spare!
	subRestricted := models.Subscription{
		ID: uuid.New(), Status: "active", AllowedNodeIDs: []uuid.UUID{exitA.ID},
	}
	decA := EvaluateGroupPolicy(snap, group, subRestricted)
	if !decA.Allowed || len(decA.EligibleMembers) != 1 || decA.EligibleMembers[0].ExitNode.ID != exitA.ID {
		t.Fatalf("restricted sub must only get exitA, got: %+v", decA)
	}

	// 2. When exit A fails, user restricted to exit A MUST BE BLOCKED (never fail over to B or spare!)
	snapAFailed := snap
	snapAFailed.Nodes = append([]models.Node(nil), snap.Nodes...)
	snapAFailed.Nodes[1].Status = "offline"
	decAFailed := EvaluateGroupPolicy(snapAFailed, group, subRestricted)
	if decAFailed.Allowed || !decAFailed.Blocked {
		t.Fatalf("restricted sub MUST be blocked when exitA is down (never reach B): %+v", decAFailed)
	}

	// 3. Unrestricted user gets weighted primaries (300:100 = 75%:25%), NOT spare while primaries healthy
	subOpen := models.Subscription{ID: uuid.New(), Status: "active"}
	decOpen := EvaluateGroupPolicy(snap, group, subOpen)
	if !decOpen.Allowed || len(decOpen.EligibleMembers) != 2 {
		t.Fatalf("expected 2 healthy primaries (excluding spare), got %d", len(decOpen.EligibleMembers))
	}
	counts := map[uuid.UUID]int{}
	for seq := uint64(0); seq < 400; seq++ {
		m, ok := WeightedSelector(decOpen.EligibleMembers, seq)
		if !ok {
			t.Fatal("selector returned false")
		}
		counts[m.ExitNode.ID]++
	}
	if counts[exitA.ID] != 300 || counts[exitB.ID] != 100 {
		t.Fatalf("expected 300/100 weighted distribution, got A=%d B=%d", counts[exitA.ID], counts[exitB.ID])
	}

	// 4. When BOTH primaries fail, unrestricted user promotes hot spare!
	snapBothDown := snap
	snapBothDown.Nodes = append([]models.Node(nil), snap.Nodes...)
	snapBothDown.Nodes[1].Status = "offline"
	snapBothDown.Nodes[2].Status = "offline"
	decSpare := EvaluateGroupPolicy(snapBothDown, group, subOpen)
	if !decSpare.Allowed || len(decSpare.EligibleMembers) != 1 || decSpare.EligibleMembers[0].ExitNode.ID != exitSpare.ID {
		t.Fatalf("expected hot spare promotion when all primaries down, got %+v", decSpare)
	}
}
