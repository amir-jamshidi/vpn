package worker

import (
	"context"
	"log/slog"
	"math"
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
		if hasIranEdge && n.Role != "iran_edge" {
			continue
		}

		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		stats, err := r.VPN.Agent.PullStats(pctx, n)
		cancel()
		if err != nil {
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

	// Enforce expiration & data limits automatically
	rows, err := r.VPN.DB.Pool.Query(ctx, `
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
	if err != nil {
		slog.Error("Failed enforcing subscription limits", "error", err)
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
