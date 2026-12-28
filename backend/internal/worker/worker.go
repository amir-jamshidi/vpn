package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"sync"
	"time"

	"github.com/atlasvpn/backend/internal/agentclient"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	maxNodePollConcurrency = 8
	workerLeaseTTL         = 90 * time.Second
)

type Runner struct {
	VPN             *services.VPNService
	HealthInterval  time.Duration
	TrafficInterval time.Duration
	OwnerID         string
}

func NewRunner(vpn *services.VPNService, healthInterval, trafficInterval time.Duration) *Runner {
	owner := "control-plane"
	if vpn != nil && vpn.Cfg != nil && vpn.Cfg.WorkerInstanceID != "" {
		owner = vpn.Cfg.WorkerInstanceID
	}
	return &Runner{
		VPN:             vpn,
		HealthInterval:  healthInterval,
		TrafficInterval: trafficInterval,
		OwnerID:         owner,
	}
}

func (r *Runner) Start(ctx context.Context) {
	go r.runHealthLoop(ctx)
	go r.runTrafficLoop(ctx)
	go r.runOnlineObservationLoop(ctx)
	go r.runSyncAndNotifyLoop(ctx)
	go r.runTunnelLoop(ctx)
}

// acquireLease ensures only one Control Plane replica executes a given worker loop at a time (P1-11).
func (r *Runner) acquireLease(ctx context.Context, loopName string, ttl time.Duration) bool {
	var owner string
	err := r.VPN.DB.Pool.QueryRow(ctx, `
		INSERT INTO worker_leases (loop_name, owner_id, leased_until, updated_at)
		VALUES ($1, $2, NOW() + ($3 * INTERVAL '1 second'), NOW())
		ON CONFLICT (loop_name) DO UPDATE
		SET owner_id = EXCLUDED.owner_id,
		    leased_until = EXCLUDED.leased_until,
		    updated_at = NOW()
		WHERE worker_leases.owner_id = EXCLUDED.owner_id
		   OR worker_leases.leased_until < NOW()
		RETURNING owner_id
	`, loopName, r.OwnerID, int(ttl.Seconds())).Scan(&owner)
	return err == nil && owner == r.OwnerID
}

func (r *Runner) runHealthLoop(ctx context.Context) {
	time.Sleep(5 * time.Second)
	if r.acquireLease(ctx, "health", workerLeaseTTL) {
		r.checkAllNodes(ctx)
	}

	ticker := time.NewTicker(r.HealthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if r.acquireLease(ctx, "health", workerLeaseTTL) {
				r.checkAllNodes(ctx)
			}
		}
	}
}

// checkAllNodes polls node health with bounded concurrency and per-node deadlines (P1-11).
func (r *Runner) checkAllNodes(ctx context.Context) {
	nodes, err := r.VPN.ListNodes(ctx, true)
	if err != nil {
		slog.Error("Health worker failed to list nodes", "error", err)
		return
	}
	sem := make(chan struct{}, maxNodePollConcurrency)
	var wg sync.WaitGroup
	for i := range nodes {
		n := nodes[i]
		sem <- struct{}{}
		wg.Add(1)
		go func(node models.Node) {
			defer wg.Done()
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			_ = r.VPN.CheckNodeHealth(cctx, &node)
			if node.Role == "iran_edge" {
				r.VPN.ProbeIranRoutes(cctx, &node)
			}
		}(n)
	}
	wg.Wait()
}

func (r *Runner) runTrafficLoop(ctx context.Context) {
	ticker := time.NewTicker(r.TrafficInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if r.acquireLease(ctx, "traffic", workerLeaseTTL) {
				r.pollTrafficAndEnforceLimits(ctx)
			}
		}
	}
}

// pollTrafficAndEnforceLimits uses non-destructive cumulative counters per process epoch +
// persistent checkpoints and atomic batch deduplication (P0-06).
func (r *Runner) pollTrafficAndEnforceLimits(ctx context.Context) {
	nodes, err := r.VPN.ListNodes(ctx, true)
	if err != nil {
		slog.Error("Traffic worker failed to list nodes", "error", err)
		return
	}

	globalMult := r.VPN.GetGlobalMultiplier(ctx)

	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled || n.Status == "offline" {
			continue
		}

		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		stats, err := r.VPN.Agent.PullStats(pctx, n)
		cancel()
		if err != nil {
			// P0-06: Never silently treat parse/pull errors as zero usage; log and surface telemetry gap.
			slog.Warn("Stats pull failed (telemetry gap flagged)", "node", n.Name, "error", err)
			continue
		}

		if err := r.applyStatsSnapshotAtomic(ctx, n, stats, globalMult); err != nil {
			slog.Error("Failed committing traffic batch", "node", n.Name, "error", err)
		}
	}

	// Enforce expiration & data limits automatically using authoritative freeze rules (P0-06).
	r.enforceSubscriptionLimits(ctx)
}

// applyStatsSnapshotAtomic atomically deduplicates (node, epoch, seq), computes cumulative deltas
// from node_stats_checkpoints, updates node totals separately from billable ingress, and bills
// exactly one ingress (iran_edge, or foreign_exit ONLY if AllowDirectExit=true) (P0-06).
func (r *Runner) applyStatsSnapshotAtomic(ctx context.Context, n *models.Node, stats *agentclient.StatsResponse, globalMult float64) error {
	if stats == nil {
		return nil
	}
	epoch := stats.EpochID
	if epoch == "" {
		epoch = fmt.Sprintf("legacy-%d", time.Now().UnixNano())
	}
	seq := stats.Seq

	return pgx.BeginFunc(ctx, r.VPN.DB.Pool, func(tx pgx.Tx) error {
		if stats.Cumulative && seq > 0 {
			tag, err := tx.Exec(ctx, `
				INSERT INTO traffic_batches (node_id, epoch_id, seq)
				VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING
			`, n.ID, epoch, seq)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				// Duplicate replay of an already-committed batch: idempotent no-op!
				return nil
			}
		}

		computeDelta := func(metricKey string, observed int64) (int64, error) {
			if observed <= 0 {
				return 0, nil
			}
			if !stats.Cumulative {
				return observed, nil
			}
			var prev int64
			err := tx.QueryRow(ctx, `
				SELECT last_value FROM node_stats_checkpoints
				WHERE node_id = $1 AND epoch_id = $2 AND metric_key = $3
				FOR UPDATE
			`, n.ID, epoch, metricKey).Scan(&prev)
			if errors.Is(err, pgx.ErrNoRows) {
				_, err = tx.Exec(ctx, `
					INSERT INTO node_stats_checkpoints (node_id, epoch_id, metric_key, last_value, last_seq, updated_at)
					VALUES ($1, $2, $3, $4, $5, NOW())
				`, n.ID, epoch, metricKey, observed, seq)
				return observed, err
			}
			if err != nil {
				return 0, err
			}
			delta := observed - prev
			if delta < 0 {
				// Counter reset within same epoch (should not happen): treat observed as new baseline safely.
				delta = observed
			}
			_, err = tx.Exec(ctx, `
				UPDATE node_stats_checkpoints
				SET last_value = $4, last_seq = $5, updated_at = NOW()
				WHERE node_id = $1 AND epoch_id = $2 AND metric_key = $3
			`, n.ID, epoch, metricKey, observed, seq)
			return delta, err
		}

		// 1. Node total accounting (always tracked separately from billable ingress).
		nodeObserved := stats.NodeTotalBytes
		if nodeObserved <= 0 {
			for _, u := range stats.Users {
				nodeObserved += u.Uplink + u.Downlink
			}
		}
		nodeDelta, err := computeDelta("node:total", nodeObserved)
		if err != nil {
			return err
		}
		if nodeDelta > 0 {
			if _, err := tx.Exec(ctx, `UPDATE nodes SET total_traffic_bytes = total_traffic_bytes + $1 WHERE id = $2`, nodeDelta, n.ID); err != nil {
				return err
			}
		}

		// 2. Single-ingress billing rule (P0-06):
		// Bill usage from iran_edge nodes, OR from foreign_exit nodes ONLY if AllowDirectExit is explicitly enabled.
		// Bridge-only foreign exits NEVER bill user subscriptions (avoiding double-counting).
		isBillableIngress := n.Role == "iran_edge" || (n.Role == "foreign_exit" && n.AllowDirectExit)
		if !isBillableIngress {
			return nil
		}

		nodeMult := n.TrafficMultiplier
		if nodeMult <= 0 {
			nodeMult = 1.0
		}

		for _, u := range stats.Users {
			subID, err := uuid.Parse(u.Email)
			if err != nil {
				continue
			}
			upDelta, err := computeDelta("user:"+subID.String()+":up", u.Uplink)
			if err != nil {
				return err
			}
			downDelta, err := computeDelta("user:"+subID.String()+":down", u.Downlink)
			if err != nil {
				return err
			}
			rawDelta := upDelta + downDelta
			if rawDelta <= 0 {
				continue
			}

			var subMult float64
			err = tx.QueryRow(ctx, `SELECT traffic_multiplier FROM subscriptions WHERE id = $1`, subID).Scan(&subMult)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}

			billedDelta, appliedMult := services.CalculateBilledBytes(rawDelta, globalMult, nodeMult, subMult)

			if _, err := tx.Exec(ctx, `
				UPDATE subscriptions
				SET raw_used_bytes = raw_used_bytes + $1,
				    billed_used_bytes = billed_used_bytes + $2,
				    last_online_at = NOW(),
				    updated_at = NOW()
				WHERE id = $3
			`, rawDelta, billedDelta, subID); err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO traffic_logs (subscription_id, node_id, uplink_bytes, downlink_bytes, raw_bytes, billed_bytes, applied_multiplier)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
			`, subID, n.ID, upDelta, downDelta, rawDelta, billedDelta, appliedMult); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Runner) enforceSubscriptionLimits(ctx context.Context) {
	timeFrozen, _ := r.VPN.GetTimeFreezeState(ctx)
	var rows pgx.Rows
	var rowsErr error

	if timeFrozen {
		// While time is frozen, NEVER expire subscriptions by time — ONLY enforce data_limit_bytes (P0-06).
		rows, rowsErr = r.VPN.DB.Pool.Query(ctx, `
			UPDATE subscriptions
			SET status = 'limited', updated_at = NOW()
			WHERE status = 'active'
			  AND data_limit_bytes > 0 AND billed_used_bytes >= data_limit_bytes
			RETURNING id, xray_uuid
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
			RETURNING id, xray_uuid
		`)
	}
	if rowsErr != nil {
		slog.Error("Failed enforcing subscription limits", "error", rowsErr)
		return
	}
	defer rows.Close()

	type expiredSub struct {
		id       uuid.UUID
		xrayUUID uuid.UUID
	}
	var list []expiredSub
	for rows.Next() {
		var item expiredSub
		if rows.Scan(&item.id, &item.xrayUUID) == nil {
			list = append(list, item)
		}
	}
	for _, item := range list {
		slog.Info("Auto-disabled exhausted/expired subscription", "sub_id", item.id)
		_ = services.RecordTombstoneTx(ctx, r.VPN.DB.Pool, item.id, item.xrayUUID, "auto_limit_enforced")
		r.VPN.BroadcastRemoveUser(ctx, item.id)
	}
}

// runOnlineObservationLoop observes ephemeral online device counts every 2 minutes and emits warnings ONLY.
// Automatic node-wide source-IP blocking is DISABLED to avoid affecting unrelated customers behind shared CGNAT (P0-06).
func (r *Runner) runOnlineObservationLoop(ctx context.Context) {
	time.Sleep(15 * time.Second)
	if r.acquireLease(ctx, "online_observe", 180*time.Second) {
		r.observeOnlineDevices(ctx)
	}

	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if r.acquireLease(ctx, "online_observe", 180*time.Second) {
				r.observeOnlineDevices(ctx)
			}
		}
	}
}

func (r *Runner) observeOnlineDevices(ctx context.Context) {
	nodes, err := r.VPN.ListNodes(ctx, true)
	if err != nil {
		return
	}

	subLimits := map[uuid.UUID]struct {
		maxConn int
		name    string
	}{}
	if srows, err := r.VPN.DB.Pool.Query(ctx, `SELECT id, name, max_connections FROM subscriptions WHERE status = 'active'`); err == nil {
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

	onlineCounts := map[uuid.UUID]int{}

	for i := range nodes {
		n := &nodes[i]
		if n.IsKilled || n.Status == "offline" {
			continue
		}
		if n.Role != "iran_edge" && !n.AllowDirectExit {
			continue
		}

		octx, cancel := context.WithTimeout(ctx, 8*time.Second)
		res, err := r.VPN.Agent.PullOnlineIPs(octx, n)
		cancel()
		if err != nil {
			continue
		}

		for email, ipMap := range res.Users {
			subID, err := uuid.Parse(email)
			if err != nil || len(ipMap) == 0 {
				continue
			}
			onlineCounts[subID] += len(ipMap)
			if info, ok := subLimits[subID]; ok && len(ipMap) > info.maxConn {
				// P0-06: Warning only — do NOT submit unscoped source-IP blocks!
				r.VPN.CreateAlert(ctx, "warning", "device_limit_warning", &n.ID,
					fmt.Sprintf("هشدار تعدد اتصال: اشتراک %s با %d آی‌پی همزمان مشاهده شد (حد پروفایل مجاز: %d) — مسدودسازی خودکار IP غیرفعال است",
						info.name, len(ipMap), info.maxConn))
			}
		}

		// Ensure any legacy excessDeviceBlock rule is cleared
		bctx, bcancel := context.WithTimeout(ctx, 5*time.Second)
		_ = r.VPN.Agent.BlockSourceIPs(bctx, n, nil)
		bcancel()
	}

	_, _ = r.VPN.DB.Pool.Exec(ctx, `UPDATE subscriptions SET online_ip_count = 0 WHERE online_ip_count > 0`)
	for subID, cnt := range onlineCounts {
		_, _ = r.VPN.DB.Pool.Exec(ctx, `
			UPDATE subscriptions
			SET online_ip_count = $1, last_online_at = NOW()
			WHERE id = $2
		`, cnt, subID)
	}
}

// runSyncAndNotifyLoop makes the Control Plane backend the SOLE provisioning owner (P0-05).
func (r *Runner) runSyncAndNotifyLoop(ctx context.Context) {
	syncTicker := time.NewTicker(5 * time.Second)
	notifyTicker := time.NewTicker(15 * time.Minute)
	defer syncTicker.Stop()
	defer notifyTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTicker.C:
			if r.acquireLease(ctx, "sync_queue", workerLeaseTTL) {
				r.drainDurableSyncQueue(ctx)
				r.drainLegacyBotSync(ctx)
			}
		case <-notifyTicker.C:
			if r.acquireLease(ctx, "reminders", workerLeaseTTL) {
				r.sendSubscriptionWarnings(ctx)
			}
		}
	}
}

// drainDurableSyncQueue claims leased jobs from node_sync_jobs using FOR UPDATE SKIP LOCKED,
// serializing mutations per node with bounded retries and jitter (P0-05).
func (r *Runner) drainDurableSyncQueue(ctx context.Context) {
	pool := r.VPN.DB.Pool
	for i := 0; i < 20 && ctx.Err() == nil; i++ {
		var jobID, rev int64
		var nodeID uuid.UUID
		var subID *uuid.UUID
		var action string
		var attempts, maxAttempts int

		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			err := tx.QueryRow(ctx, `
				SELECT id, node_id, subscription_id, action, desired_revision, attempts, max_attempts
				FROM node_sync_jobs
				WHERE (status = 'pending' AND due_at <= NOW())
				   OR (status = 'leased' AND leased_until < NOW())
				ORDER BY due_at ASC, id ASC
				FOR UPDATE SKIP LOCKED
				LIMIT 1
			`).Scan(&jobID, &nodeID, &subID, &action, &rev, &attempts, &maxAttempts)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				UPDATE node_sync_jobs
				SET status = 'leased',
				    lease_owner = $2,
				    leased_until = NOW() + interval '45 seconds',
				    attempts = attempts + 1,
				    updated_at = NOW()
				WHERE id = $1
			`, jobID, r.OwnerID)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		if err != nil {
			slog.Warn("Failed claiming node_sync_jobs", "error", err)
			return
		}

		execErr := r.executeSyncJob(ctx, nodeID, subID, action)
		if execErr == nil {
			_, _ = pool.Exec(ctx, `
				UPDATE node_sync_jobs SET status = 'done', last_error = '', updated_at = NOW() WHERE id = $1
			`, jobID)
			// Collapse older superseded pending full_sync jobs for the same node
			if action == "full_sync" {
				_, _ = pool.Exec(ctx, `
					UPDATE node_sync_jobs SET status = 'done', updated_at = NOW()
					WHERE node_id = $1 AND status = 'pending' AND desired_revision <= $2
				`, nodeID, rev)
			}
			continue
		}

		nextAttempts := attempts + 1
		if nextAttempts >= maxAttempts {
			_, _ = pool.Exec(ctx, `
				UPDATE node_sync_jobs SET status = 'failed', last_error = $2, updated_at = NOW() WHERE id = $1
			`, jobID, execErr.Error())
			r.VPN.CreateAlert(ctx, "critical", "node_sync_failed", &nodeID,
				fmt.Sprintf("همگام‌سازی پایدار سرور پس از %d تلاش ناموفق بود (%s): %s", nextAttempts, action, execErr.Error()))
		} else {
			backoffSec := (1 << min(nextAttempts, 6)) * 10
			jitterSec := rand.Intn(10)
			_, _ = pool.Exec(ctx, `
				UPDATE node_sync_jobs
				SET status = 'pending',
				    last_error = $2,
				    due_at = NOW() + ($3 * INTERVAL '1 second'),
				    leased_until = NULL,
				    updated_at = NOW()
				WHERE id = $1
			`, jobID, execErr.Error(), backoffSec+jitterSec)
		}
	}
}

func (r *Runner) executeSyncJob(ctx context.Context, nodeID uuid.UUID, subID *uuid.UUID, action string) error {
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	switch action {
	case "kill_on":
		return r.VPN.SetNodeKillSwitch(pctx, nodeID, true)
	case "kill_off":
		return r.VPN.SetNodeKillSwitch(pctx, nodeID, false)
	case "remove_user":
		if subID != nil && *subID != uuid.Nil {
			n, err := r.VPN.GetNodeByID(pctx, nodeID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := r.VPN.Agent.RemoveUser(pctx, n, subID.String()); err == nil {
				_, _ = r.VPN.DB.Pool.Exec(pctx, `
					UPDATE subscription_tombstones SET acked_at = NOW()
					WHERE subscription_id = $1 AND node_id = $2 AND acked_at IS NULL
				`, *subID, nodeID)
				return nil
			}
		}
		return r.VPN.SyncNodeConfig(pctx, nodeID)
	case "add_user":
		if subID != nil && *subID != uuid.Nil {
			return r.VPN.SyncNodeConfig(pctx, nodeID)
		}
		return r.VPN.SyncNodeConfig(pctx, nodeID)
	default:
		return r.VPN.SyncNodeConfig(pctx, nodeID)
	}
}

// drainLegacyBotSync migrates any rows inserted into legacy bot_sync into the authoritative SyncNodeConfig path.
func (r *Runner) drainLegacyBotSync(ctx context.Context) {
	pool := r.VPN.DB.Pool
	for i := 0; i < 10 && ctx.Err() == nil; i++ {
		var nodeID, subID uuid.UUID
		var version int64
		err := pool.QueryRow(ctx, `
			SELECT node, subscription, version
			FROM bot_sync
			WHERE due <= NOW()
			ORDER BY due
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		`).Scan(&nodeID, &subID, &version)
		if err != nil {
			return
		}
		var syncErr error
		n, nerr := r.VPN.GetNodeByID(ctx, nodeID)
		if errors.Is(nerr, pgx.ErrNoRows) || (nerr == nil && (n.IsKilled || !n.IsActive)) {
			syncErr = nil
		} else if nerr != nil {
			syncErr = nerr
		} else {
			syncErr = r.VPN.SyncNodeConfig(ctx, nodeID)
		}
		if syncErr == nil {
			_, _ = pool.Exec(ctx, `DELETE FROM bot_sync WHERE node=$1 AND subscription=$2 AND version=$3`, nodeID, subID, version)
		} else {
			slog.Warn("Legacy bot_sync deferred", "node", nodeID, "error", syncErr)
			_, _ = pool.Exec(ctx, `UPDATE bot_sync SET due=NOW()+interval '1 minute' WHERE node=$1 AND subscription=$2 AND version=$3`, nodeID, subID, version)
			return
		}
	}
}

func (r *Runner) sendSubscriptionWarnings(ctx context.Context) {
	pool := r.VPN.DB.Pool
	// Quiet reminders during global kill switch / major outages (P0-07).
	if r.VPN.GetGlobalKillSwitchState(ctx) {
		return
	}
	var enabled bool
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT value::text::boolean FROM system_settings WHERE key='bot_expiry_alerts'), true)
		  AND COALESCE((SELECT enabled AND COALESCE(bot_mode, 'disabled') <> 'disabled' FROM bot_runtime), false)
	`).Scan(&enabled); err != nil || !enabled {
		return
	}

	// 1. Remaining traffic <= 15% warning (>= 85% used)
	rows, err := pool.Query(ctx, `
		SELECT s.id, s.user_id, s.name, u.telegram_id, s.data_limit_bytes, s.billed_used_bytes
		FROM subscriptions s
		JOIN users u ON u.id = s.user_id
		JOIN bot_accounts b ON b.user_id = u.id
		WHERE s.status = 'active'
		  AND NOT u.is_banned
		  AND u.telegram_id IS NOT NULL
		  AND s.data_limit_bytes > 0
		  AND s.billed_used_bytes >= (s.data_limit_bytes * 85 / 100)
		  AND s.billed_used_bytes < s.data_limit_bytes
		  AND s.warned_traffic_at IS NULL
		LIMIT 50
	`)
	if err == nil {
		type item struct {
			id     uuid.UUID
			userID uuid.UUID
			name   string
			tgID   int64
			limit  int64
			used   int64
		}
		var list []item
		for rows.Next() {
			var it item
			if rows.Scan(&it.id, &it.userID, &it.name, &it.tgID, &it.limit, &it.used) == nil {
				list = append(list, it)
			}
		}
		rows.Close()
		for _, it := range list {
			remBytes := it.limit - it.used
			if remBytes < 0 {
				remBytes = 0
			}
			remGB := float64(remBytes) / float64(1<<30)
			remPct := int(math.Round(float64(remBytes) * 100 / float64(it.limit)))
			key := base64.RawURLEncoding.EncodeToString(it.id[:])
			payload, _ := json.Marshal(map[string]any{
				"Text": fmt.Sprintf("⚠️ حجم اشتراکت داره تموم می‌شه!\n\n📦 اشتراک: «%s»\n🔋 حجم باقی‌مانده: %.2f گیگابایت (حدود %d٪)\n\nبرای بررسی جزئیات روی دکمه زیر بزن:", it.name, remGB, remPct),
				"Buttons": []map[string]string{
					{"text": "📦 مشاهده جزئیات اشتراک", "callback_data": "sub:" + key},
				},
			})
			if _, err := pool.Exec(ctx, `INSERT INTO bot_messages(chat, payload, priority, target_user_id) VALUES($1, $2, 6, $3)`, it.tgID, payload, it.userID); err == nil {
				_, _ = pool.Exec(ctx, `UPDATE subscriptions SET warned_traffic_at = NOW() WHERE id = $1`, it.id)
			}
		}
	}

	// 2. 3-day inactivity check-in for valid active subscriptions
	var supportUser string
	_ = pool.QueryRow(ctx, `
		SELECT COALESCE(NULLIF((SELECT value#>>'{}' FROM system_settings WHERE key='bot_support'), ''), (SELECT support FROM bot_runtime), '')
	`).Scan(&supportUser)

	irows, err := pool.Query(ctx, `
		SELECT s.id, s.user_id, s.name, u.telegram_id
		FROM subscriptions s
		JOIN users u ON u.id = s.user_id
		JOIN bot_accounts b ON b.user_id = u.id
		WHERE s.status = 'active'
		  AND NOT u.is_banned
		  AND u.telegram_id IS NOT NULL
		  AND (s.expires_at IS NULL OR s.expires_at > NOW())
		  AND (s.data_limit_bytes = 0 OR s.billed_used_bytes < s.data_limit_bytes)
		  AND COALESCE(s.last_online_at, s.created_at) <= NOW() - interval '3 days'
		  AND (s.warned_inactive_at IS NULL OR s.warned_inactive_at < COALESCE(s.last_online_at, s.created_at))
		LIMIT 50
	`)
	if err == nil {
		type item struct {
			id     uuid.UUID
			userID uuid.UUID
			name   string
			tgID   int64
		}
		var list []item
		for irows.Next() {
			var it item
			if irows.Scan(&it.id, &it.userID, &it.name, &it.tgID) == nil {
				list = append(list, it)
			}
		}
		irows.Close()
		for _, it := range list {
			key := base64.RawURLEncoding.EncodeToString(it.id[:])
			btns := []map[string]string{}
			if supportUser != "" {
				btns = append(btns, map[string]string{"text": "💬 ارتباط با پشتیبانی", "url": "https://t.me/" + supportUser})
			}
			btns = append(btns,
				map[string]string{"text": "📖 راهنمای اتصال", "callback_data": "help"},
				map[string]string{"text": "📦 وضعیت اشتراک", "callback_data": "sub:" + key},
			)
			payload, _ := json.Marshal(map[string]any{
				"Text":    fmt.Sprintf("سلام رفیق 👋\n\nدیدیم ۳ روزه به اشتراک «%s» وصل نشدی!\nمشکلی توی اتصال پیش اومده یا نیاز به راهنمایی داری؟\n\nاگه موردی هست با پشتیبانی در میون بذار (هرگز لینک کامل اشتراکت رو نفرست، فقط کد پیگیری کافیه) 💙", it.name),
				"Buttons": btns,
			})
			if _, err := pool.Exec(ctx, `INSERT INTO bot_messages(chat, payload, priority, target_user_id) VALUES($1, $2, 12, $3)`, it.tgID, payload, it.userID); err == nil {
				_, _ = pool.Exec(ctx, `UPDATE subscriptions SET warned_inactive_at = NOW() WHERE id = $1`, it.id)
			}
		}
	}

	// 3. Expiry <= 3 days warning (skip if global time freeze is active)
	if frozen, _ := r.VPN.GetTimeFreezeState(ctx); frozen {
		return
	}
	erows, err := pool.Query(ctx, `
		SELECT s.id, s.user_id, s.name, u.telegram_id, s.expires_at
		FROM subscriptions s
		JOIN users u ON u.id = s.user_id
		JOIN bot_accounts b ON b.user_id = u.id
		WHERE s.status = 'active'
		  AND NOT u.is_banned
		  AND u.telegram_id IS NOT NULL
		  AND s.expires_at IS NOT NULL
		  AND s.expires_at > NOW()
		  AND s.expires_at <= NOW() + interval '3 days'
		  AND s.warned_expiry_at IS NULL
		LIMIT 50
	`)
	if err == nil {
		type item struct {
			id      uuid.UUID
			userID  uuid.UUID
			name    string
			tgID    int64
			expires time.Time
		}
		var list []item
		for erows.Next() {
			var it item
			if erows.Scan(&it.id, &it.userID, &it.name, &it.tgID, &it.expires) == nil {
				list = append(list, it)
			}
		}
		erows.Close()
		for _, it := range list {
			daysLeft := int(math.Ceil(time.Until(it.expires).Hours() / 24))
			if daysLeft < 1 {
				daysLeft = 1
			}
			key := base64.RawURLEncoding.EncodeToString(it.id[:])
			payload, _ := json.Marshal(map[string]any{
				"Text": fmt.Sprintf("⏳ هشدار انقضای اشتراک\nکمتر از %d روز تا پایان اعتبار اشتراک «%s» باقی مانده است.", daysLeft, it.name),
				"Buttons": []map[string]string{
					{"text": "📦 جزئیات اشتراک", "callback_data": "sub:" + key},
					{"text": "🏠 منوی اصلی", "callback_data": "home"},
				},
			})
			if _, err := pool.Exec(ctx, `INSERT INTO bot_messages(chat, payload, priority, target_user_id) VALUES($1, $2, 6, $3)`, it.tgID, payload, it.userID); err == nil {
				_, _ = pool.Exec(ctx, `UPDATE subscriptions SET warned_expiry_at = NOW() WHERE id = $1`, it.id)
			}
		}
	}
}
