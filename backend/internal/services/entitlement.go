package services

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

// AuthorizedRoute is the single canonical route representation shared by:
// - Public VLESS Base64 & Mihomo YAML subscription feeds (P1-08)
// - Full Xray config generation and live per-inbound user sync (P0-04)
// - Portal UI and Telegram bot views
type AuthorizedRoute struct {
	ListenerID  string       // Stable unique listener key: "<entryNodeID>:<inboundTag>"
	InboundTag  string       // Xray inbound tag on EntryNode (e.g. "vless-in" or "vless-in-2053")
	EntryNode   *models.Node // Node the client connects to (normally iran_edge)
	ExitNode    *models.Node // Target exit node (foreign_exit)
	Route       *models.NodeRoute
	ListenPort  int
	DisplayName string
	Region      string
	Priority    int
	Healthy     bool
}

// EntitlementSnapshot is an immutable point-in-time view of network and policy state.
type EntitlementSnapshot struct {
	Now              time.Time
	TimeFrozen       bool
	TimeFrozenAt     *time.Time
	GlobalKillSwitch bool
	AutoFailover     bool
	Nodes            []models.Node
	Routes           []models.NodeRoute
	TunnelLinks      []models.TunnelLink
}

// OrderNodeRoutes sorts routes deterministically (priority ASC, listen_port ASC, id ASC)
// so entitlements, Xray rendering, incremental updates, and probes always compute the
// exact same route order and inbound tags (including vless-in for index 0).
func OrderNodeRoutes(routes []models.NodeRoute) []models.NodeRoute {
	out := make([]models.NodeRoute, len(routes))
	copy(out, routes)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		if out[i].ListenPort != out[j].ListenPort {
			return out[i].ListenPort < out[j].ListenPort
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out
}

// RouteInboundTags returns the canonical ordered active routes and inbound tag map for an edge node.
func RouteInboundTags(routes []models.NodeRoute, edgeNodeID uuid.UUID, nodeByID map[uuid.UUID]*models.Node) ([]models.NodeRoute, map[uuid.UUID]string) {
	var filtered []models.NodeRoute
	for _, rt := range routes {
		if !rt.IsActive || rt.IranNodeID != edgeNodeID {
			continue
		}
		ir := nodeByID[rt.IranNodeID]
		fg := nodeByID[rt.ForeignNodeID]
		if ir == nil || fg == nil {
			continue
		}
		if ir.Role != "iran_edge" || fg.Role != "foreign_exit" {
			continue
		}
		if !ir.IsActive || ir.IsKilled || !fg.IsActive || fg.IsKilled {
			continue
		}
		filtered = append(filtered, rt)
	}
	ordered := OrderNodeRoutes(filtered)
	tags := make(map[uuid.UUID]string, len(ordered))
	for i, rt := range ordered {
		tags[rt.ID] = InboundTagForRoute(i, rt.ListenPort)
	}
	return ordered, tags
}

// EntitlementDecision is the authoritative access decision for one subscription.
type EntitlementDecision struct {
	Allowed              bool
	EffectiveStatus      string // "active" | "pending" | "frozen" | "limited" | "expired" | "disabled" | "revoked" | "unavailable"
	Reason               string
	EffectiveExpiresAt   *time.Time
	DataLimitBytes       int64
	RawUsedBytes         int64
	BilledUsedBytes      int64
	RemainingBytes       int64
	IranDirect           bool
	PermittedRoutes      []AuthorizedRoute
	PermittedListenerIDs map[string]bool
}

// ListenerID formats the canonical listener identifier for an inbound on a node.
func ListenerID(nodeID uuid.UUID, inboundTag string) string {
	return nodeID.String() + ":" + inboundTag
}

// InboundTagForRoute returns the deterministic Xray inbound tag for a route index/port.
// Multi-route edges always name listeners deterministically by route port so per-inbound
// targeting stays stable even if route ordering changes.
func InboundTagForRoute(index int, port int) string {
	if index == 0 {
		return "vless-in"
	}
	return fmt.Sprintf("vless-in-%d", port)
}

// EvaluateEntitlement computes the authoritative entitlement decision for sub against snap.
// restrictionLookupOK MUST be false if loading allowed_node_ids failed; a lookup failure
// fails closed and never widens access (P0-04).
func EvaluateEntitlement(snap EntitlementSnapshot, sub models.Subscription, restrictionLookupOK bool) EntitlementDecision {
	now := snap.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}

	dec := EntitlementDecision{
		DataLimitBytes:       sub.DataLimitBytes,
		RawUsedBytes:         sub.RawUsedBytes,
		BilledUsedBytes:      sub.BilledUsedBytes,
		IranDirect:           sub.IranDirect,
		PermittedListenerIDs: map[string]bool{},
	}

	if sub.DataLimitBytes > 0 {
		rem := sub.DataLimitBytes - sub.BilledUsedBytes
		if rem < 0 {
			rem = 0
		}
		dec.RemainingBytes = rem
	}

	// Effective expiry: while TimeFrozen is active, shift non-expired active subscriptions forward
	// by the overlapping paused duration since TimeFrozenAt (or sub.CreatedAt if created mid-freeze).
	if sub.ExpiresAt != nil {
		exp := *sub.ExpiresAt
		if snap.TimeFrozen && snap.TimeFrozenAt != nil && sub.Status == "active" {
			pauseStart := *snap.TimeFrozenAt
			if sub.CreatedAt.After(pauseStart) {
				pauseStart = sub.CreatedAt
			}
			if now.After(pauseStart) && !exp.Before(pauseStart) {
				exp = exp.Add(now.Sub(pauseStart))
			}
		}
		dec.EffectiveExpiresAt = &exp
	}

	// Hard denial checks (fail closed)
	if !restrictionLookupOK {
		dec.EffectiveStatus = "unavailable"
		dec.Reason = "restriction_lookup_failed"
		return dec
	}
	if sub.UserBanned {
		dec.EffectiveStatus = "disabled"
		dec.Reason = "user_banned"
		return dec
	}
	if snap.GlobalKillSwitch {
		dec.EffectiveStatus = "unavailable"
		dec.Reason = "global_kill_switch"
		return dec
	}

	switch sub.Status {
	case "revoked":
		dec.EffectiveStatus = "revoked"
		dec.Reason = "subscription_revoked"
		return dec
	case "disabled":
		dec.EffectiveStatus = "disabled"
		dec.Reason = "subscription_disabled"
		return dec
	case "expired":
		dec.EffectiveStatus = "expired"
		dec.Reason = "subscription_expired"
		return dec
	case "limited":
		dec.EffectiveStatus = "limited"
		dec.Reason = "quota_exhausted"
		return dec
	case "active":
		// Continue evaluating dynamic limits below.
	default:
		dec.EffectiveStatus = "disabled"
		dec.Reason = "unknown_status"
		return dec
	}

	// Quota limit is ALWAYS enforced, including during Time Freeze (P0-06).
	if sub.DataLimitBytes > 0 && sub.BilledUsedBytes >= sub.DataLimitBytes {
		dec.EffectiveStatus = "limited"
		dec.Reason = "quota_exhausted"
		return dec
	}

	// Expiry check using effective (freeze-aware) expiry time.
	if dec.EffectiveExpiresAt != nil && !dec.EffectiveExpiresAt.After(now) {
		dec.EffectiveStatus = "expired"
		dec.Reason = "subscription_expired"
		return dec
	}

	// Build node index for consistent snapshot lookups.
	nodeByID := make(map[uuid.UUID]*models.Node, len(snap.Nodes))
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		nodeByID[n.ID] = n
	}

	// Validate allowed_node_ids restrictions (empty slice = unrestricted legacy row).
	restricted := len(sub.AllowedNodeIDs) > 0
	allowedSet := make(map[uuid.UUID]bool, len(sub.AllowedNodeIDs))
	if restricted {
		validTargets := 0
		for _, id := range sub.AllowedNodeIDs {
			if id == uuid.Nil {
				dec.EffectiveStatus = "unavailable"
				dec.Reason = "malformed_allowed_node_id"
				return dec
			}
			if _, ok := nodeByID[id]; ok {
				allowedSet[id] = true
				validTargets++
			}
		}
		if validTargets == 0 {
			// All restricted targets were deleted or unknown: fail closed!
			dec.EffectiveStatus = "unavailable"
			dec.Reason = "restricted_target_missing"
			return dec
		}
	}

	// Build link index for linked-route fail-closed and automatic-redundancy checks.
	linkByID := make(map[uuid.UUID]*models.TunnelLink, len(snap.TunnelLinks))
	for i := range snap.TunnelLinks {
		lk := &snap.TunnelLinks[i]
		linkByID[lk.ID] = lk
	}

	// Group active routes per Iran edge node using the single canonical RouteInboundTags ordering.
	routesByIran := map[uuid.UUID][]models.NodeRoute{}
	tagsByIran := map[uuid.UUID]map[uuid.UUID]string{}
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if n.Role != "iran_edge" {
			continue
		}
		ordered, tagMap := RouteInboundTags(snap.Routes, n.ID, nodeByID)
		if len(ordered) > 0 {
			routesByIran[n.ID] = ordered
			tagsByIran[n.ID] = tagMap
		}
	}

	isRouteHealthy := func(rt *models.NodeRoute, fg *models.Node) bool {
		if fg.IsKilled || !fg.IsActive || fg.Status == "offline" || fg.Status == "killed" {
			return false
		}
		if fg.FailoverCooldownUntil != nil && fg.FailoverCooldownUntil.After(now) {
			return false
		}
		if rt != nil {
			// If route references a tunnel link, enforce fail-closed link availability.
			if rt.LinkID != nil {
				lk := linkByID[*rt.LinkID]
				// Automatic mode: degraded_redundancy (one working direction, standby down)
				// MUST NOT suppress a working route in subscription feeds.
				if lk.LastHealth.RedundancyState == "down" {
					return false
				}
			}
			if rt.FailoverCooldownUntil != nil && rt.FailoverCooldownUntil.After(now) {
				return false
			}
			if rt.ConsecutiveFailures >= 2 {
				return false
			}
			if rt.LastE2EOK != nil && !*rt.LastE2EOK {
				return false
			}
		}
		return true
	}

	var allCandidates []AuthorizedRoute

	// 1. Evaluate Iran Edge -> Foreign Exit routes (primary architecture).
	for i := range snap.Nodes {
		edge := &snap.Nodes[i]
		if edge.Role != "iran_edge" || !edge.IsActive || edge.IsKilled {
			continue
		}
		edgeRoutes := routesByIran[edge.ID]
		if len(edgeRoutes) > 0 {
			for idx := range edgeRoutes {
				rt := edgeRoutes[idx]
				if rt.LinkID != nil && !linkByID[*rt.LinkID].ServesRoute(rt) {
					continue
				}
				fg := nodeByID[rt.ForeignNodeID]
				if fg == nil || !fg.IsActive || fg.IsKilled {
					continue
				}
				if restricted && !allowedSet[edge.ID] && !allowedSet[fg.ID] {
					continue
				}
				tag := tagsByIran[edge.ID][rt.ID]
				if tag == "" {
					tag = InboundTagForRoute(idx, rt.ListenPort)
				}
				rtCopy := rt
				allCandidates = append(allCandidates, AuthorizedRoute{
					ListenerID:  ListenerID(edge.ID, tag),
					InboundTag:  tag,
					EntryNode:   edge,
					ExitNode:    fg,
					Route:       &rtCopy,
					ListenPort:  rt.ListenPort,
					DisplayName: rt.Name,
					Region:      fg.Region,
					Priority:    rt.Priority,
					Healthy:     isRouteHealthy(&rtCopy, fg),
				})
			}
		} else if edge.UpstreamNodeID != nil {
			fg := nodeByID[*edge.UpstreamNodeID]
			if fg == nil || fg.Role != "foreign_exit" || !fg.IsActive || fg.IsKilled {
				// Fail closed: Iran edge without an active non-killed exit is NEVER usable!
				continue
			}
			if restricted && !allowedSet[edge.ID] && !allowedSet[fg.ID] {
				continue
			}
			tag := "vless-in"
			allCandidates = append(allCandidates, AuthorizedRoute{
				ListenerID:  ListenerID(edge.ID, tag),
				InboundTag:  tag,
				EntryNode:   edge,
				ExitNode:    fg,
				ListenPort:  edge.XrayPort,
				DisplayName: edge.Name,
				Region:      fg.Region,
				Priority:    0,
				Healthy:     isRouteHealthy(nil, fg),
			})
		}
	}

	// 2. Explicit direct-exit routes ONLY if a foreign_exit explicitly opted in via AllowDirectExit=true (P0-04).
	// Never implicitly publish a bridge-only foreign_exit just because all Iran edges were killed!
	for i := range snap.Nodes {
		fg := &snap.Nodes[i]
		if fg.Role != "foreign_exit" || !fg.IsActive || fg.IsKilled || !fg.AllowDirectExit {
			continue
		}
		if restricted && !allowedSet[fg.ID] {
			continue
		}
		tag := "vless-in"
		allCandidates = append(allCandidates, AuthorizedRoute{
			ListenerID:  ListenerID(fg.ID, tag),
			InboundTag:  tag,
			EntryNode:   fg,
			ExitNode:    fg,
			ListenPort:  fg.XrayPort,
			DisplayName: fg.Name,
			Region:      fg.Region,
			Priority:    100,
			Healthy:     isRouteHealthy(nil, fg),
		})
	}

	// Apply auto-failover health filtering: never keep known-unhealthy routes when healthy ones exist,
	// and when ALL routes are unhealthy/offline, do NOT publish broken routes as healthy!
	var selected []AuthorizedRoute
	if snap.AutoFailover {
		for _, c := range allCandidates {
			if c.Healthy {
				selected = append(selected, c)
			}
		}
	} else {
		selected = allCandidates
	}

	if len(selected) == 0 {
		dec.EffectiveStatus = "unavailable"
		if len(allCandidates) > 0 {
			dec.Reason = "no_healthy_route"
		} else {
			dec.Reason = "no_authorized_route"
		}
		return dec
	}

	for _, r := range selected {
		dec.PermittedListenerIDs[r.ListenerID] = true
	}
	dec.PermittedRoutes = selected

	if sub.ProvisioningState == "pending" {
		dec.Allowed = true
		dec.EffectiveStatus = "pending"
		dec.Reason = "provisioning_pending"
		return dec
	}
	if sub.ProvisioningState == "failed" {
		dec.EffectiveStatus = "unavailable"
		dec.Reason = "provisioning_failed"
		return dec
	}

	dec.Allowed = true
	if snap.TimeFrozen {
		dec.EffectiveStatus = "frozen"
		dec.Reason = "time_frozen"
	} else {
		dec.EffectiveStatus = "active"
		dec.Reason = "ok"
	}
	return dec
}

// CalculateBilledBytes computes deterministic fixed-point billed bytes using 10,000 basis points
// so floating-point drift never causes billing discrepancies across nodes or replays (P0-06).
func CalculateBilledBytes(rawBytes int64, globalMult, nodeMult, subMult float64) (int64, float64) {
	if rawBytes <= 0 {
		return 0, 1.0
	}
	if globalMult <= 0 {
		globalMult = 1.0
	}
	if nodeMult <= 0 {
		nodeMult = 1.0
	}
	if subMult <= 0 {
		subMult = 1.0
	}
	combined := globalMult * nodeMult * subMult
	bps := int64(math.Round(combined * 10000.0))
	if bps <= 0 {
		bps = 10000
	}
	// Fixed-point round-half-up: (rawBytes * bps + 5000) / 10000
	billed := (rawBytes*bps + 5000) / 10000
	return billed, float64(bps) / 10000.0
}
