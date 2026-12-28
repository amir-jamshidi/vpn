package services

import (
	"fmt"
	"sort"
	"strings"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/xray"
	"github.com/google/uuid"
)

// EligibleGroupMember is a verified, authorized exit candidate for a subscription on a route group.
type EligibleGroupMember struct {
	ExitNode    *models.Node
	Link        *models.TunnelLink
	OutboundTag string
	Weight      int
	Priority    int
	IsSpare     bool
}

// GroupPolicyDecision is the authoritative per-subscription multi-exit routing decision.
type GroupPolicyDecision struct {
	Allowed         bool
	Blocked         bool
	Reason          string
	Policy          string // "pinned" | "failover" | "weighted"
	EligibleMembers []EligibleGroupMember
	// EligibleSetKey uniquely identifies the sorted eligible outbound set so subscriptions
	// with different permitted exit sets get separate Xray routing rules / balancers.
	EligibleSetKey string
}

// EvaluateGroupPolicy computes permitted, healthy exits for sub on a multi-exit route group BEFORE routing.
// Guarantees:
// - A subscription restricted to exit A NEVER reaches exit B, including during failure.
// - No eligible healthy peer means Blocked=true (never falls back to unapproved exit or direct egress).
// - Chooses distinct exit-specific outbounds before inner Trojan/TLS handshake.
func EvaluateGroupPolicy(snap EntitlementSnapshot, group models.TunnelRouteGroup, sub models.Subscription) GroupPolicyDecision {
	dec := GroupPolicyDecision{Policy: group.Policy}
	if !group.IsActive || snap.GlobalKillSwitch || sub.UserBanned || sub.Status != "active" {
		dec.Blocked = true
		dec.Reason = "group_or_subscription_inactive"
		return dec
	}

	nodeByID := make(map[uuid.UUID]*models.Node, len(snap.Nodes))
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		nodeByID[n.ID] = n
	}
	linkByID := make(map[uuid.UUID]*models.TunnelLink, len(snap.TunnelLinks))
	for i := range snap.TunnelLinks {
		lk := &snap.TunnelLinks[i]
		linkByID[lk.ID] = lk
	}

	edge := nodeByID[group.EdgeNodeID]
	if edge == nil || edge.Role != "iran_edge" || !edge.IsActive || edge.IsKilled {
		dec.Blocked = true
		dec.Reason = "edge_unavailable"
		return dec
	}

	restricted := len(sub.AllowedNodeIDs) > 0
	allowedSet := make(map[uuid.UUID]bool, len(sub.AllowedNodeIDs))
	for _, id := range sub.AllowedNodeIDs {
		allowedSet[id] = true
	}

	now := snap.Now
	var primaries []EligibleGroupMember
	var spares []EligibleGroupMember

	for _, m := range group.Members {
		if !m.IsActive {
			continue
		}
		fg := nodeByID[m.ExitNodeID]
		if fg == nil || fg.Role != "foreign_exit" || !fg.IsActive || fg.IsKilled {
			continue
		}
		if fg.Status == "offline" || fg.Status == "killed" {
			continue
		}
		if fg.FailoverCooldownUntil != nil && !now.IsZero() && fg.FailoverCooldownUntil.After(now) {
			continue
		}
		// Enforce subscription exit restriction strictly (never widen access during failover!)
		if restricted && !allowedSet[fg.ID] {
			continue
		}

		var lk *models.TunnelLink
		linkIDStr := ""
		if m.LinkID != nil {
			lk = linkByID[*m.LinkID]
			if lk == nil || !lk.Enabled || lk.State != "active" || lk.BudgetStoppedAt != nil {
				continue
			}
			if lk.EdgeNodeID != edge.ID || lk.ExitNodeID != fg.ID {
				continue
			}
			if lk.LastHealth.RedundancyState == "down" {
				continue
			}
			linkIDStr = lk.ID.String()
		}

		w := m.Weight
		if w <= 0 {
			w = 100
		}
		cand := EligibleGroupMember{
			ExitNode:    fg,
			Link:        lk,
			OutboundTag: xray.ForeignOutboundTag(fg.ID.String(), linkIDStr),
			Weight:      w,
			Priority:    m.Priority,
			IsSpare:     m.IsSpare,
		}
		if m.IsSpare {
			spares = append(spares, cand)
		} else {
			primaries = append(primaries, cand)
		}
	}

	sortMembers := func(list []EligibleGroupMember) {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Priority != list[j].Priority {
				return list[i].Priority < list[j].Priority
			}
			return list[i].OutboundTag < list[j].OutboundTag
		})
	}
	sortMembers(primaries)
	sortMembers(spares)

	var chosen []EligibleGroupMember
	switch group.Policy {
	case "pinned":
		if len(primaries) > 0 {
			chosen = primaries[:1]
		} else if len(spares) > 0 {
			chosen = spares[:1]
		}
	case "failover":
		// Priority failover picks highest-priority healthy primary; falls over to hot spare only if no primary is healthy.
		if len(primaries) > 0 {
			chosen = primaries[:1]
		} else if len(spares) > 0 {
			chosen = spares[:1]
		}
	case "weighted":
		// Weighted new-connection balancing across all healthy primaries; promotes hot spares only if all primaries are down.
		if len(primaries) > 0 {
			chosen = primaries
		} else if len(spares) > 0 {
			chosen = spares
		}
	default:
		dec.Blocked = true
		dec.Reason = "unsupported_policy"
		return dec
	}

	if len(chosen) == 0 {
		dec.Blocked = true
		dec.Reason = "no_eligible_exit"
		return dec
	}

	tags := make([]string, len(chosen))
	for i, c := range chosen {
		tags[i] = fmt.Sprintf("%s:%d", c.OutboundTag, c.Weight)
	}
	dec.Allowed = true
	dec.Reason = "ok"
	dec.EligibleMembers = chosen
	dec.EligibleSetKey = strings.Join(tags, ",")
	return dec
}

// WeightedSelector selects an exit deterministically over new connections in proportion to member weights.
// Used for verifying weighted new-connection distribution and building Xray per-set balancer configs.
func WeightedSelector(members []EligibleGroupMember, connSeq uint64) (EligibleGroupMember, bool) {
	if len(members) == 0 {
		return EligibleGroupMember{}, false
	}
	var totalWeight uint64
	for _, m := range members {
		w := m.Weight
		if w <= 0 {
			w = 1
		}
		totalWeight += uint64(w)
	}
	if totalWeight == 0 {
		return members[0], true
	}
	slot := connSeq % totalWeight
	var acc uint64
	for _, m := range members {
		w := m.Weight
		if w <= 0 {
			w = 1
		}
		acc += uint64(w)
		if slot < acc {
			return m, true
		}
	}
	return members[len(members)-1], true
}
