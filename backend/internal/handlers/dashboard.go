package handlers

import (
	"encoding/json"
	"net/http"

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
		       COUNT(*) FILTER (WHERE is_killed = TRUE)
		FROM nodes
	`).Scan(&stats.TotalNodes, &stats.OnlineNodes, &stats.KilledNodes)

	stats.GlobalMultiplier = h.VPN.GetGlobalMultiplier(ctx)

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

func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `SELECT key, value FROM system_settings`)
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
