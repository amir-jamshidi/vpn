package worker

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
)

type Runner struct {
	VPN             *services.VPNService
	HealthInterval  time.Duration
	TrafficInterval time.Duration
}

func NewRunner(vpn *services.VPNService, healthInterval, trafficInterval time.Duration) *Runner {
	return &Runner{
		VPN:             vpn,
		HealthInterval:  healthInterval,
		TrafficInterval: trafficInterval,
	}
}

func (r *Runner) Start(ctx context.Context) {
	go r.runHealthLoop(ctx)
	go r.runTrafficLoop(ctx)
	go r.runOnlineAndDeviceLimitLoop(ctx)
}

func (r *Runner) runHealthLoop(ctx context.Context) {
	// Initial check shortly after boot
	time.Sleep(5 * time.Second)
	r.checkAllNodes(ctx)

	ticker := time.NewTicker(r.HealthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.checkAllNodes(ctx)
		}
	}
}

func (r *Runner) checkAllNodes(ctx context.Context) {
	nodes, err := r.VPN.ListNodes(ctx, true)
	if err != nil {
		slog.Error("Health worker failed to list nodes", "error", err)
		return
	}
	for i := range nodes {
		n := &nodes[i]
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = r.VPN.CheckNodeHealth(cctx, n)
		if n.Role == "iran_edge" {
			r.VPN.ProbeIranRoutes(cctx, n)
		}
		cancel()
	}
}

func (r *Runner) runTrafficLoop(ctx context.Context) {
	ticker := time.NewTicker(r.TrafficInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.pollTrafficAndEnforceLimits(ctx)
		}
	}
}

func (r *Runner) pollTrafficAndEnforceLimits(ctx context.Context) {
	nodes, err := r.VPN.ListNodes(ctx, true)
	if err != nil {
		slog.Error("Traffic worker failed to list nodes", "error", err)
		return
	}

	globalMult := r.VPN.GetGlobalMultiplier(ctx)

	// Poll traffic from iran_edge nodes (or foreign_exit if no iran_edge nodes exist)
	hasIranEdge := false
	for _, n := range nodes {
		if n.Role == "iran_edge" {
			hasIranEdge = true
			break
		}
	}

	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled || n.Status == "offline" {
			continue
		}

		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		stats, err := r.VPN.Agent.PullStats(pctx, n)
		cancel()
		if err != nil {
			continue
		}

		// Immutable per-server traffic accounting (both Iran Edge and Foreign Exit nodes)
		nodeBytes := stats.NodeTotalBytes
		if nodeBytes <= 0 {
			for _, u := range stats.Users {
				nodeBytes += u.Uplink + u.Downlink
			}
		}
		if nodeBytes > 0 {
			_, _ = r.VPN.DB.Pool.Exec(ctx, `
				UPDATE nodes SET total_traffic_bytes = total_traffic_bytes + $1 WHERE id = $2
			`, nodeBytes, n.ID)
		}

		// Bill subscription usage only from Iran Edge nodes (avoid double-counting on Foreign Exit)
		if hasIranEdge && n.Role != "iran_edge" {
			continue
		}

		nodeMult := n.TrafficMultiplier
		if nodeMult <= 0 {
			nodeMult = 1.0
		}

		for _, u := range stats.Users {
			rawBytes := u.Uplink + u.Downlink
			if rawBytes <= 0 {
				continue
			}
			subID, err := uuid.Parse(u.Email)
			if err != nil {
				continue
			}

			var subMult float64
			err = r.VPN.DB.Pool.QueryRow(ctx, `SELECT traffic_multiplier FROM subscriptions WHERE id = $1`, subID).Scan(&subMult)
			if err != nil {
				continue
			}
			if subMult <= 0 {
				subMult = 1.0
			}

			appliedMult := globalMult * nodeMult * subMult
			billedBytes := int64(math.Round(float64(rawBytes) * appliedMult))

			_, err = r.VPN.DB.Pool.Exec(ctx, `
				UPDATE subscriptions
				SET raw_used_bytes = raw_used_bytes + $1,
				    billed_used_bytes = billed_used_bytes + $2,
				    last_online_at = NOW(),
				    updated_at = NOW()
				WHERE id = $3
			`, rawBytes, billedBytes, subID)
			if err != nil {
				slog.Error("Failed updating subscription traffic", "sub_id", subID, "error", err)
				continue
			}

			_, _ = r.VPN.DB.Pool.Exec(ctx, `
				INSERT INTO traffic_logs (subscription_id, node_id, uplink_bytes, downlink_bytes, raw_bytes, billed_bytes, applied_multiplier)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
			`, subID, n.ID, u.Uplink, u.Downlink, rawBytes, billedBytes, appliedMult)
		}
	}

	// Enforce expiration & data limits automatically (respecting global Time Freeze!)
	timeFrozen, _ := r.VPN.GetTimeFreezeState(ctx)
	var rowsErr error
	var rows interface {
		Next() bool
		Scan(...any) error
		Close()
	}
	if timeFrozen {
		// While time is frozen, NEVER expire subscriptions by time — only enforce data_limit_bytes
		rows, rowsErr = r.VPN.DB.Pool.Query(ctx, `
			UPDATE subscriptions
			SET status = 'limited', updated_at = NOW()
			WHERE status = 'active'
			  AND data_limit_bytes > 0 AND billed_used_bytes >= data_limit_bytes
			RETURNING id
		`)
	} else {
		rows, rowsErr = r.VPN.DB.Pool.Query(ctx, `
			UPDATE subscriptions
			SET status = CASE
					WHEN expires_at IS NOT NULL AND expires_at <= NOW() THEN 'expired'
					WHEN data_limit_bytes > 0 AND billed_used_bytes >= data_limit_bytes THEN 'limited'
					ELSE status
				END,
				updated_at = NOW()
			WHERE status = 'active'
			  AND (
					(expires_at IS NOT NULL AND expires_at <= NOW())
					OR (data_limit_bytes > 0 AND billed_used_bytes >= data_limit_bytes)
			  )
			RETURNING id
		`)
	}
	if rowsErr != nil {
		slog.Error("Failed enforcing subscription limits", "error", rowsErr)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var expiredID uuid.UUID
		if err := rows.Scan(&expiredID); err == nil {
			slog.Info("Auto-disabled exhausted/expired subscription", "sub_id", expiredID)
			r.VPN.BroadcastRemoveUser(ctx, expiredID)
		}
	}
}

// runOnlineAndDeviceLimitLoop checks online devices every 2 minutes from Xray's in-memory IP table,
// updates last_online_at/online_ip_count, and surgically disconnects only excess device IP(s) via Xray sib.
func (r *Runner) runOnlineAndDeviceLimitLoop(ctx context.Context) {
	time.Sleep(15 * time.Second)
	r.syncOnlineAndEnforceDeviceLimits(ctx)

	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.syncOnlineAndEnforceDeviceLimits(ctx)
		}
	}
}

func (r *Runner) syncOnlineAndEnforceDeviceLimits(ctx context.Context) {
	nodes, err := r.VPN.ListNodes(ctx, true)
	if err != nil {
		return
	}

	// Load max_connections & name for active subscriptions
	subLimits := map[uuid.UUID]struct {
		maxConn int
		name    string
	}{}
	srows, err := r.VPN.DB.Pool.Query(ctx, `SELECT id, name, max_connections FROM subscriptions WHERE status = 'active'`)
	if err == nil {
		for srows.Next() {
			var id uuid.UUID
			var name string
			var maxC int
			if srows.Scan(&id, &name, &maxC) == nil {
				if maxC <= 0 {
					maxC = 2
				}
				subLimits[id] = struct {
					maxConn int
					name    string
				}{maxConn: maxC, name: name}
			}
		}
		srows.Close()
	}

	hasIranEdge := false
	for _, n := range nodes {
		if n.Role == "iran_edge" {
			hasIranEdge = true
			break
		}
	}

	// Track aggregate online IP count per subscription across edge nodes
	onlineCounts := map[uuid.UUID]int{}

	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled || n.Status == "offline" {
			continue
		}
		if hasIranEdge && n.Role != "iran_edge" {
			continue
		}

		octx, cancel := context.WithTimeout(ctx, 8*time.Second)
		res, err := r.VPN.Agent.PullOnlineIPs(octx, n)
		cancel()
		if err != nil {
			continue
		}

		var excessIPs []string
		for email, ipMap := range res.Users {
			subID, err := uuid.Parse(email)
			if err != nil || len(ipMap) == 0 {
				continue
			}
			onlineCounts[subID] += len(ipMap)

			info, ok := subLimits[subID]
			if !ok || len(ipMap) <= info.maxConn {
				continue
			}

			// Sort IPs by access timestamp ascending: keep the earliest maxConn devices, block newest excess IP(s)
			type ipTS struct {
				ip string
				ts int64
			}
			arr := make([]ipTS, 0, len(ipMap))
			for ip, ts := range ipMap {
				arr = append(arr, ipTS{ip: ip, ts: ts})
			}
			sort.Slice(arr, func(a, b int) bool { return arr[a].ts < arr[b].ts })
			for _, ex := range arr[info.maxConn:] {
				excessIPs = append(excessIPs, ex.ip)
			}
			r.VPN.CreateAlert(ctx, "warning", "device_limit_exceeded", &n.ID,
				fmt.Sprintf("اشتراک %s با %d دستگاه متصل بود (حد مجاز: %d) — %d دستگاه اضافی قطع شد",
					info.name, len(ipMap), info.maxConn, len(ipMap)-info.maxConn))
		}

		// Apply or clear surgical source-IP block on this node
		bctx, bcancel := context.WithTimeout(ctx, 8*time.Second)
		if err := r.VPN.Agent.BlockSourceIPs(bctx, n, excessIPs); err != nil {
			slog.Warn("BlockSourceIPs failed", "node", n.Name, "error", err)
		}
		bcancel()
	}

	// Reset online_ip_count to 0 for all subs, then set current counts & last_online_at for online ones
	_, _ = r.VPN.DB.Pool.Exec(ctx, `UPDATE subscriptions SET online_ip_count = 0 WHERE online_ip_count > 0`)
	for subID, cnt := range onlineCounts {
		_, _ = r.VPN.DB.Pool.Exec(ctx, `
			UPDATE subscriptions
			SET online_ip_count = $1, last_online_at = NOW()
			WHERE id = $2
		`, cnt, subID)
	}
}
