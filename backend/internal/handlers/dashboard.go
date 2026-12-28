package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) DashboardStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var stats models.DashboardStats

	_ = h.DB.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&stats.TotalUsers)
	_ = h.DB.Pool.QueryRow(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE status = 'active'),
		       COALESCE(SUM(raw_used_bytes), 0),
		       COALESCE(SUM(billed_used_bytes), 0)
		FROM subscriptions
	`).Scan(&stats.TotalSubscriptions, &stats.ActiveSubscriptions, &stats.TotalRawTrafficBytes, &stats.TotalBilledBytes)

	_ = h.DB.Pool.QueryRow(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE status = 'online'),
		       COUNT(*) FILTER (WHERE is_killed = TRUE),
		       COALESCE(SUM(total_traffic_bytes) FILTER (WHERE role = 'iran_edge'), 0),
		       COALESCE(SUM(total_traffic_bytes) FILTER (WHERE role = 'foreign_exit'), 0)
		FROM nodes
	`).Scan(&stats.TotalNodes, &stats.OnlineNodes, &stats.KilledNodes, &stats.IranTotalTrafficBytes, &stats.ForeignTotalTrafficBytes)

	stats.GlobalMultiplier = h.VPN.GetGlobalMultiplier(ctx)
	stats.TimeFrozen, stats.TimeFrozenAt = h.VPN.GetTimeFreezeState(ctx)
	stats.GlobalKillSwitch = h.VPN.GetGlobalKillSwitchState(ctx)

	rows, err := h.DB.Pool.Query(ctx, `
		SELECT id, severity, event_type, node_id, message, notified_telegram, created_at
		FROM alert_events ORDER BY created_at DESC LIMIT 15
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var a models.AlertEvent
			if rows.Scan(&a.ID, &a.Severity, &a.EventType, &a.NodeID, &a.Message, &a.NotifiedTelegram, &a.CreatedAt) == nil {
				stats.RecentAlerts = append(stats.RecentAlerts, a)
			}
		}
	}
	if stats.RecentAlerts == nil {
		stats.RecentAlerts = []models.AlertEvent{}
	}

	writeJSON(w, http.StatusOK, stats)
}

func (h *Handler) DashboardTrafficChart(w http.ResponseWriter, r *http.Request) {
	type DayPoint struct {
		Date        string `json:"date"`
		RawBytes    int64  `json:"raw_bytes"`
		BilledBytes int64  `json:"billed_bytes"`
	}

	rows, err := h.DB.Pool.Query(r.Context(), `
		WITH days AS (
			SELECT generate_series(
				(CURRENT_DATE - INTERVAL '6 days')::date,
				CURRENT_DATE::date,
				INTERVAL '1 day'
			)::date AS day
		)
		SELECT to_char(d.day, 'YYYY-MM-DD') AS date,
		       COALESCE(SUM(t.raw_bytes), 0)::bigint AS raw_bytes,
		       COALESCE(SUM(t.billed_bytes), 0)::bigint AS billed_bytes
		FROM days d
		LEFT JOIN traffic_logs t ON t.recorded_at::date = d.day
		GROUP BY d.day
		ORDER BY d.day ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	points := make([]DayPoint, 0, 7)
	for rows.Next() {
		var p DayPoint
		if rows.Scan(&p.Date, &p.RawBytes, &p.BilledBytes) == nil {
			points = append(points, p)
		}
	}
	writeJSON(w, http.StatusOK, points)
}

func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `SELECT key, value FROM system_settings WHERE left(key,4)<>'bot_' AND key<>'price_per_gb_toman'`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	res := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v json.RawMessage
		if rows.Scan(&k, &v) == nil {
			res[k] = v
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid settings payload")
		return
	}
	for k, v := range req {
		if strings.HasPrefix(k, "bot_") || k == "price_per_gb_toman" {
			writeError(w, http.StatusForbidden, "از بخش مدیریت ربات استفاده کنید")
			return
		}
		if k == "subscription_config" {
			var sc struct {
				PublicBaseURL string `json:"public_base_url"`
			}
			if err := json.Unmarshal(v, &sc); err != nil {
				writeError(w, http.StatusBadRequest, "invalid subscription_config")
				return
			}
			if strings.TrimSpace(sc.PublicBaseURL) != "" {
				requireHTTPS := h.Cfg != nil && h.Cfg.IsProduction()
				if err := config.ValidatePublicBaseURL(sc.PublicBaseURL, requireHTTPS); err != nil {
					writeError(w, http.StatusBadRequest, "آدرس عمومی نامعتبر است: "+err.Error())
					return
				}
			}
		}
	}
	for k, v := range req {
		_, err := h.DB.Pool.Exec(r.Context(), `
			INSERT INTO system_settings (key, value, updated_at)
			VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		`, k, v)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	h.RecordAudit(r.Context(), "settings_updated", "system", "settings", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) EmergencyKillAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &req)
	err := h.VPN.SetGlobalKillSwitch(r.Context(), true, req.Reason)
	h.RecordAudit(r.Context(), "global_kill_switch_on", "system", "global", map[string]any{"reason": req.Reason, "warning": errString(err)})
	resp := map[string]any{"global_kill_switch": true}
	if err != nil {
		resp["warning"] = err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) EmergencyRestoreAll(w http.ResponseWriter, r *http.Request) {
	err := h.VPN.SetGlobalKillSwitch(r.Context(), false, "")
	h.RecordAudit(r.Context(), "global_kill_switch_off", "system", "global", map[string]any{"warning": errString(err)})
	resp := map[string]any{"global_kill_switch": false}
	if err != nil {
		resp["warning"] = err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// DownloadBackup is disabled in production per P1-11: the legacy JSON dump exposed secret-bearing
// tables, omitted orders/transactions/ledger, and could not restore the business.
// Operators must use deploy/scripts/backup-db.sh (encrypted off-host PostgreSQL backup + WAL).
func (h *Handler) DownloadBackup(w http.ResponseWriter, r *http.Request) {
	h.RecordAudit(r.Context(), "legacy_backup_export_blocked", "system", "backup", nil)
	writeError(w, http.StatusGone, "خروجی JSON قدیمی به دلایل امنیتی و نقص در بازیابی مالی غیرفعال شده است. از اسکریپت بکاپ رمزنگاری‌شده PostgreSQL (deploy/scripts/backup-db.sh) استفاده کنید.")
}

func (h *Handler) ListSyncJobs(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT j.id, j.node_id, COALESCE(n.name, ''), j.subscription_id, j.action,
		       j.desired_revision, j.status, j.attempts, j.max_attempts,
		       j.due_at, j.last_error, j.created_at, j.updated_at
		FROM node_sync_jobs j
		LEFT JOIN nodes n ON n.id = j.node_id
		ORDER BY (j.status = 'failed') DESC, j.id DESC
		LIMIT 100
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	type syncJobView struct {
		ID              int64     `json:"id"`
		NodeID          string    `json:"node_id"`
		NodeName        string    `json:"node_name"`
		SubscriptionID  *string   `json:"subscription_id,omitempty"`
		Action          string    `json:"action"`
		DesiredRevision int64     `json:"desired_revision"`
		Status          string    `json:"status"`
		Attempts        int       `json:"attempts"`
		MaxAttempts     int       `json:"max_attempts"`
		DueAt           time.Time `json:"due_at"`
		LastError       string    `json:"last_error"`
		CreatedAt       time.Time `json:"created_at"`
		UpdatedAt       time.Time `json:"updated_at"`
	}
	jobs := []syncJobView{}
	for rows.Next() {
		var j syncJobView
		if rows.Scan(&j.ID, &j.NodeID, &j.NodeName, &j.SubscriptionID, &j.Action,
			&j.DesiredRevision, &j.Status, &j.Attempts, &j.MaxAttempts,
			&j.DueAt, &j.LastError, &j.CreatedAt, &j.UpdatedAt) == nil {
			jobs = append(jobs, j)
		}
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (h *Handler) RetrySyncJob(w http.ResponseWriter, r *http.Request) {
	jobID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || jobID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid job id")
		return
	}
	tag, err := h.DB.Pool.Exec(r.Context(), `
		UPDATE node_sync_jobs
		SET status = 'pending', attempts = 0, due_at = NOW(), leased_until = NULL, last_error = '', updated_at = NOW()
		WHERE id = $1
	`, jobID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "sync job not found")
		return
	}
	h.RecordAudit(r.Context(), "sync_job_retried", "sync_job", strconv.FormatInt(jobID, 10), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "requeued"})
}

func (h *Handler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT a.id, COALESCE(ad.username, 'system'), a.action, a.target_type, a.target_id, a.details, a.created_at
		FROM admin_audit_logs a
		LEFT JOIN admins ad ON ad.id = a.admin_id
		ORDER BY a.id DESC
		LIMIT 100
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	type auditEntry struct {
		ID         int64           `json:"id"`
		Username   string          `json:"username"`
		Action     string          `json:"action"`
		TargetType string          `json:"target_type"`
		TargetID   string          `json:"target_id"`
		Details    json.RawMessage `json:"details"`
		CreatedAt  time.Time       `json:"created_at"`
	}
	entries := []auditEntry{}
	for rows.Next() {
		var e auditEntry
		if rows.Scan(&e.ID, &e.Username, &e.Action, &e.TargetType, &e.TargetID, &e.Details, &e.CreatedAt) == nil {
			entries = append(entries, e)
		}
	}
	writeJSON(w, http.StatusOK, entries)
}
