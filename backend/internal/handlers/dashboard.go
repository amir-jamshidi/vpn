package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/models"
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

	var ksRaw []byte
	if err := h.DB.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'global_kill_switch'`).Scan(&ksRaw); err == nil {
		var ks struct {
			Enabled bool `json:"enabled"`
		}
		if json.Unmarshal(ksRaw, &ks) == nil {
			stats.GlobalKillSwitch = ks.Enabled
		}
	}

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
	for k := range req {
		if strings.HasPrefix(k, "bot_") || k == "price_per_gb_toman" {
			writeError(w, http.StatusForbidden, "از بخش مدیریت ربات استفاده کنید")
			return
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
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) EmergencyKillAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &req)
	if err := h.VPN.SetGlobalKillSwitch(r.Context(), true, req.Reason); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"global_kill_switch": true})
}

func (h *Handler) EmergencyRestoreAll(w http.ResponseWriter, r *http.Request) {
	if err := h.VPN.SetGlobalKillSwitch(r.Context(), false, ""); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"global_kill_switch": false})
}

func (h *Handler) DownloadBackup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	exportTable := func(table string) json.RawMessage {
		var raw []byte
		q := fmt.Sprintf(`SELECT COALESCE(json_agg(t), '[]'::json) FROM %s t`, table)
		if err := h.DB.Pool.QueryRow(ctx, q).Scan(&raw); err != nil {
			return json.RawMessage("[]")
		}
		return json.RawMessage(raw)
	}

	payload := map[string]any{
		"exported_at":     time.Now().UTC().Format(time.RFC3339),
		"version":         "atlasvpn-v1",
		"nodes":           exportTable("nodes"),
		"node_routes":     exportTable("node_routes"),
		"users":           exportTable("users"),
		"plans":           exportTable("plans"),
		"subscriptions":   exportTable("subscriptions"),
		"system_settings": exportTable("system_settings"),
	}

	filename := fmt.Sprintf("atlas-backup-%s.json", time.Now().UTC().Format("20060102-1504"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}
