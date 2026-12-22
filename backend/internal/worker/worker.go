package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	go r.runBotSyncAndNotifyLoop(ctx)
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

// runBotSyncAndNotifyLoop drains bot_sync jobs directly from the Control Plane
// (so web panel actions sync Xray nodes even if the telegram container is stopped)
// and sends periodic traffic/expiry warnings to Telegram users.
func (r *Runner) runBotSyncAndNotifyLoop(ctx context.Context) {
	syncTicker := time.NewTicker(10 * time.Second)
	notifyTicker := time.NewTicker(15 * time.Minute)
	defer syncTicker.Stop()
	defer notifyTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTicker.C:
			r.drainBotSync(ctx)
		case <-notifyTicker.C:
			r.sendSubscriptionWarnings(ctx)
		}
	}
}

func (r *Runner) drainBotSync(ctx context.Context) {
	pool := r.VPN.DB.Pool
	for i := 0; i < 10 && ctx.Err() == nil; i++ {
		var nodeID, subID uuid.UUID
		var version int64
		err := pool.QueryRow(ctx, `SELECT node, subscription, version FROM bot_sync WHERE due <= NOW() ORDER BY due LIMIT 1`).Scan(&nodeID, &subID, &version)
		if err != nil {
			return
		}
		if err = r.provisionBotSyncJob(ctx, nodeID, subID); err == nil {
			_, _ = pool.Exec(ctx, `DELETE FROM bot_sync WHERE node=$1 AND subscription=$2 AND version=$3`, nodeID, subID, version)
		} else {
			slog.Warn("Worker bot_sync deferred", "node", nodeID, "error", err)
			_, _ = pool.Exec(ctx, `UPDATE bot_sync SET due=NOW()+interval '1 minute' WHERE node=$1 AND subscription=$2 AND version=$3`, nodeID, subID, version)
			return
		}
	}
}

func (r *Runner) provisionBotSyncJob(ctx context.Context, nodeID, subID uuid.UUID) error {
	n, err := r.VPN.GetNodeByID(ctx, nodeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.IsKilled || !n.IsActive {
		return nil
	}
	if subID != uuid.Nil {
		var credential uuid.UUID
		err = r.VPN.DB.Pool.QueryRow(ctx, `
			SELECT xray_uuid FROM subscriptions s JOIN users u ON u.id=s.user_id
			WHERE s.id=$1 AND NOT u.is_banned AND s.status='active'
			  AND (s.expires_at IS NULL OR s.expires_at>NOW())
			  AND (s.data_limit_bytes=0 OR s.billed_used_bytes<s.data_limit_bytes)
		`, subID).Scan(&credential)
		if err == nil {
			if err = r.VPN.Agent.AddUser(ctx, n, subID.String(), credential.String(), n.ParseRealityConfig().Flow); err == nil {
				return nil
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return r.VPN.SyncNodeConfig(ctx, nodeID)
}

func (r *Runner) sendSubscriptionWarnings(ctx context.Context) {
	pool := r.VPN.DB.Pool
	var enabled bool
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT value::text::boolean FROM system_settings WHERE key='bot_expiry_alerts'), true)
		  AND COALESCE((SELECT enabled FROM bot_runtime), false)
	`).Scan(&enabled); err != nil || !enabled {
		return
	}

	// 1. Remaining traffic <= 15% warning (>= 85% used)
	rows, err := pool.Query(ctx, `
		SELECT s.id, s.name, u.telegram_id, s.data_limit_bytes, s.billed_used_bytes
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
			id    uuid.UUID
			name  string
			tgID  int64
			limit int64
			used  int64
		}
		var list []item
		for rows.Next() {
			var it item
			if rows.Scan(&it.id, &it.name, &it.tgID, &it.limit, &it.used) == nil {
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
				"Text": fmt.Sprintf("⚠️ حجم اشتراکت داره تموم می‌شه!\n\n📦 اشتراک: «%s»\n🔋 حجم باقی‌مانده: %.2f گیگابایت (حدود %d٪)\n\nبرای اینکه اتصالت قطع نشه، همین الان می‌تونی خیلی سریع اشتراکت رو تمدید کنی 👇", it.name, remGB, remPct),
				"Buttons": []map[string]string{
					{"text": "🔄 تمدید اشتراک", "callback_data": "buy:" + key},
					{"text": "📦 مشاهده جزئیات اشتراک", "callback_data": "sub:" + key},
				},
			})
			if _, err := pool.Exec(ctx, `INSERT INTO bot_messages(chat, payload) VALUES($1, $2)`, it.tgID, payload); err == nil {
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
		SELECT s.id, s.name, u.telegram_id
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
			id   uuid.UUID
			name string
			tgID int64
		}
		var list []item
		for irows.Next() {
			var it item
			if irows.Scan(&it.id, &it.name, &it.tgID) == nil {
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
				"Text":    fmt.Sprintf("سلام رفیق 👋\n\nدیدیم ۳ روزه به اشتراک «%s» وصل نشدی!\nمشکلی توی اتصال پیش اومده یا نیاز به راهنمایی داری؟\n\nاگه موردی هست خیلی راحت با پشتیبانی در میون بذار تا سریع برات برطرف کنیم 💙", it.name),
				"Buttons": btns,
			})
			if _, err := pool.Exec(ctx, `INSERT INTO bot_messages(chat, payload) VALUES($1, $2)`, it.tgID, payload); err == nil {
				_, _ = pool.Exec(ctx, `UPDATE subscriptions SET warned_inactive_at = NOW() WHERE id = $1`, it.id)
			}
		}
	}

	// 3. Expiry <= 3 days warning (skip if global time freeze is active)
	if frozen, _ := r.VPN.GetTimeFreezeState(ctx); frozen {
		return
	}
	erows, err := pool.Query(ctx, `
		SELECT s.id, s.name, u.telegram_id, s.expires_at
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
			name    string
			tgID    int64
			expires time.Time
		}
		var list []item
		for erows.Next() {
			var it item
			if erows.Scan(&it.id, &it.name, &it.tgID, &it.expires) == nil {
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
				"Text": fmt.Sprintf("⏳ هشدار انقضای اشتراک\nکمتر از %d روز تا پایان اعتبار اشتراک «%s» باقی مانده است.\n\nبرای تمدید روی دکمه زیر بزنید.", daysLeft, it.name),
				"Buttons": []map[string]string{
					{"text": "🔄 تمدید اشتراک", "callback_data": "buy:" + key},
					{"text": "🏠 منوی اصلی", "callback_data": "home"},
				},
			})
			if _, err := pool.Exec(ctx, `INSERT INTO bot_messages(chat, payload) VALUES($1, $2)`, it.tgID, payload); err == nil {
				_, _ = pool.Exec(ctx, `UPDATE subscriptions SET warned_expiry_at = NOW() WHERE id = $1`, it.id)
			}
		}
	}
}
