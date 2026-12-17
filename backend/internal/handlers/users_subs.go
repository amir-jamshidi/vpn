package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// --- Users ---

func (h *Handler) ListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT u.id, u.display_name, u.telegram_id, u.telegram_username, u.wallet_balance,
		       u.note, u.is_banned, u.created_at, u.updated_at,
		       (SELECT COUNT(*) FROM subscriptions s WHERE s.user_id = u.id)
		FROM users u
		ORDER BY u.created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var users []models.User
	for rows.Next() {
		var u models.User
		if err := rows.Scan(
			&u.ID, &u.DisplayName, &u.TelegramID, &u.TelegramUsername, &u.WalletBalance,
			&u.Note, &u.IsBanned, &u.CreatedAt, &u.UpdatedAt, &u.SubCount,
		); err == nil {
			users = append(users, u)
		}
	}
	if users == nil {
		users = []models.User{}
	}
	writeJSON(w, http.StatusOK, users)
}

func (h *Handler) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName      string  `json:"display_name"`
		TelegramID       *int64  `json:"telegram_id"`
		TelegramUsername *string `json:"telegram_username"`
		Note             string  `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.DisplayName) == "" {
		writeError(w, http.StatusBadRequest, "display_name is required")
		return
	}

	var u models.User
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO users (display_name, telegram_id, telegram_username, note)
		VALUES ($1, $2, $3, $4)
		RETURNING id, display_name, telegram_id, telegram_username, wallet_balance, note, is_banned, created_at, updated_at
	`, req.DisplayName, req.TelegramID, req.TelegramUsername, req.Note).Scan(
		&u.ID, &u.DisplayName, &u.TelegramID, &u.TelegramUsername, &u.WalletBalance, &u.Note, &u.IsBanned, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (h *Handler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	// Remove user's active subscriptions from Xray nodes first
	rows, _ := h.DB.Pool.Query(r.Context(), `SELECT id FROM subscriptions WHERE user_id = $1`, id)
	if rows != nil {
		for rows.Next() {
			var subID uuid.UUID
			if rows.Scan(&subID) == nil {
				h.VPN.BroadcastRemoveUser(r.Context(), subID)
			}
		}
		rows.Close()
	}

	_, err = h.DB.Pool.Exec(r.Context(), `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Plans ---

func (h *Handler) ListPlans(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, name, description, data_limit_bytes, duration_days, price,
		       traffic_multiplier, max_connections, is_active, created_at, updated_at
		FROM plans ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	var plans []models.Plan
	for rows.Next() {
		var p models.Plan
		if rows.Scan(&p.ID, &p.Name, &p.Description, &p.DataLimitBytes, &p.DurationDays,
			&p.Price, &p.TrafficMultiplier, &p.MaxConnections, &p.IsActive, &p.CreatedAt, &p.UpdatedAt) == nil {
			plans = append(plans, p)
		}
	}
	if plans == nil {
		plans = []models.Plan{}
	}
	writeJSON(w, http.StatusOK, plans)
}

func (h *Handler) CreatePlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string  `json:"name"`
		Description       string  `json:"description"`
		DataLimitGB       float64 `json:"data_limit_gb"`
		DurationDays      int     `json:"duration_days"`
		Price             int64   `json:"price"`
		TrafficMultiplier float64 `json:"traffic_multiplier"`
		MaxConnections    int     `json:"max_connections"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "plan name is required")
		return
	}
	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}
	if req.MaxConnections <= 0 {
		req.MaxConnections = 2
	}
	limitBytes := int64(req.DataLimitGB * 1024 * 1024 * 1024)

	var p models.Plan
	err := h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO plans (name, description, data_limit_bytes, duration_days, price, traffic_multiplier, max_connections)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		RETURNING id, name, description, data_limit_bytes, duration_days, price, traffic_multiplier, max_connections, is_active, created_at, updated_at
	`, req.Name, req.Description, limitBytes, req.DurationDays, req.Price, req.TrafficMultiplier, req.MaxConnections).Scan(
		&p.ID, &p.Name, &p.Description, &p.DataLimitBytes, &p.DurationDays, &p.Price,
		&p.TrafficMultiplier, &p.MaxConnections, &p.IsActive, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h *Handler) DeletePlan(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid plan id")
		return
	}
	_, err = h.DB.Pool.Exec(r.Context(), `DELETE FROM plans WHERE id = $1`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Subscriptions ---

func (h *Handler) ListSubscriptions(w http.ResponseWriter, r *http.Request) {
	baseURL, _, _ := h.VPN.GetSubSettings(r.Context())
	if baseURL == "" {
		baseURL = requestBaseURL(r)
	}

	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT s.id, s.user_id, u.display_name, s.plan_id, s.name, s.sub_token, s.xray_uuid,
		       s.status, s.data_limit_bytes, s.raw_used_bytes, s.billed_used_bytes,
		       s.traffic_multiplier, s.expires_at, s.max_connections,
		       s.last_online_at, s.online_ip_count, s.iran_direct,
		       s.note, s.created_at, s.updated_at
		FROM subscriptions s
		JOIN users u ON s.user_id = u.id
		ORDER BY s.created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var subs []models.Subscription
	for rows.Next() {
		var s models.Subscription
		if err := rows.Scan(
			&s.ID, &s.UserID, &s.UserDisplayName, &s.PlanID, &s.Name, &s.SubToken, &s.XrayUUID,
			&s.Status, &s.DataLimitBytes, &s.RawUsedBytes, &s.BilledUsedBytes,
			&s.TrafficMultiplier, &s.ExpiresAt, &s.MaxConnections,
			&s.LastOnlineAt, &s.OnlineIPCount, &s.IranDirect,
			&s.Note, &s.CreatedAt, &s.UpdatedAt,
		); err == nil {
			s.SubURL = fmt.Sprintf("%s/sub/%s", baseURL, s.SubToken)
			subs = append(subs, s)
		}
	}
	if subs == nil {
		subs = []models.Subscription{}
	}
	writeJSON(w, http.StatusOK, subs)
}

func (h *Handler) CreateSubscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID            *uuid.UUID `json:"user_id"`
		NewUserName       string     `json:"new_user_name"`
		PlanID            *uuid.UUID `json:"plan_id"`
		Name              string     `json:"name"`
		DataLimitGB       float64    `json:"data_limit_gb"`
		DurationDays      int        `json:"duration_days"`
		TrafficMultiplier float64    `json:"traffic_multiplier"`
		MaxConnections    int        `json:"max_connections"`
		Note              string     `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "subscription name is required")
		return
	}

	var userID uuid.UUID
	if req.UserID != nil {
		userID = *req.UserID
	} else {
		displayName := strings.TrimSpace(req.NewUserName)
		if displayName == "" {
			displayName = req.Name
		}
		if err := h.DB.Pool.QueryRow(r.Context(), `
			INSERT INTO users (display_name) VALUES ($1) RETURNING id
		`, displayName).Scan(&userID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed creating user: "+err.Error())
			return
		}
	}

	if req.TrafficMultiplier <= 0 {
		req.TrafficMultiplier = 1.0
	}
	if req.MaxConnections <= 0 {
		req.MaxConnections = 2
	}

	limitBytes := int64(req.DataLimitGB * 1024 * 1024 * 1024)
	var expiresAt *time.Time
	if req.DurationDays > 0 {
		t := time.Now().Add(time.Duration(req.DurationDays) * 24 * time.Hour)
		expiresAt = &t
	}

	subToken, err := auth.GenerateSecureToken(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "token gen error")
		return
	}

	var sub models.Subscription
	err = h.DB.Pool.QueryRow(r.Context(), `
		INSERT INTO subscriptions (
			user_id, plan_id, name, sub_token, data_limit_bytes, traffic_multiplier, expires_at, max_connections, note
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, user_id, plan_id, name, sub_token, xray_uuid, status,
		          data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
		          expires_at, max_connections, note, created_at, updated_at
	`, userID, req.PlanID, req.Name, subToken, limitBytes, req.TrafficMultiplier, expiresAt, req.MaxConnections, req.Note).Scan(
		&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
		&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
		&sub.ExpiresAt, &sub.MaxConnections, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Push live to all active Xray nodes
	go h.VPN.BroadcastAddUser(context.Background(), &sub)

	baseURL, _, _ := h.VPN.GetSubSettings(r.Context())
	if baseURL == "" {
		baseURL = requestBaseURL(r)
	}
	sub.SubURL = fmt.Sprintf("%s/sub/%s", baseURL, sub.SubToken)
	writeJSON(w, http.StatusCreated, sub)
}

func (h *Handler) UpdateSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}

	var req struct {
		Name              string     `json:"name"`
		DataLimitGB       *float64   `json:"data_limit_gb"`
		TrafficMultiplier *float64   `json:"traffic_multiplier"`
		ExpiresAt         *time.Time `json:"expires_at"`
		Status            string     `json:"status"`
		MaxConnections    *int       `json:"max_connections"`
		IranDirect        *bool      `json:"iran_direct"`
		Note              *string    `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var sub models.Subscription
	err = h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, user_id, plan_id, name, sub_token, xray_uuid, status,
		       data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
		       expires_at, max_connections, iran_direct, note, created_at, updated_at
		FROM subscriptions WHERE id = $1
	`, id).Scan(
		&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
		&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
		&sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}

	prevStatus := sub.Status
	prevIranDirect := sub.IranDirect
	if req.Name != "" {
		sub.Name = req.Name
	}
	if req.DataLimitGB != nil {
		sub.DataLimitBytes = int64(*req.DataLimitGB * 1024 * 1024 * 1024)
	}
	if req.TrafficMultiplier != nil && *req.TrafficMultiplier > 0 {
		sub.TrafficMultiplier = *req.TrafficMultiplier
	}
	if req.ExpiresAt != nil {
		sub.ExpiresAt = req.ExpiresAt
	}
	if req.Status != "" {
		sub.Status = req.Status
	}
	if req.MaxConnections != nil && *req.MaxConnections > 0 {
		sub.MaxConnections = *req.MaxConnections
	}
	if req.IranDirect != nil {
		sub.IranDirect = *req.IranDirect
	}
	if req.Note != nil {
		sub.Note = *req.Note
	}

	_, err = h.DB.Pool.Exec(r.Context(), `
		UPDATE subscriptions
		SET name=$1, data_limit_bytes=$2, traffic_multiplier=$3, expires_at=$4,
		    status=$5, max_connections=$6, iran_direct=$7, note=$8, updated_at=NOW()
		WHERE id=$9
	`, sub.Name, sub.DataLimitBytes, sub.TrafficMultiplier, sub.ExpiresAt, sub.Status, sub.MaxConnections, sub.IranDirect, sub.Note, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if prevIranDirect != sub.IranDirect {
		go h.VPN.SyncAllIranEdgeNodes(context.Background())
	} else if prevStatus != sub.Status {
		if sub.Status == "active" {
			go h.VPN.BroadcastAddUser(context.Background(), &sub)
		} else {
			go h.VPN.BroadcastRemoveUser(context.Background(), sub.ID)
		}
	}

	writeJSON(w, http.StatusOK, sub)
}

func (h *Handler) ToggleSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}

	var sub models.Subscription
	err = h.DB.Pool.QueryRow(r.Context(), `
		UPDATE subscriptions
		SET status = CASE WHEN status = 'active' THEN 'disabled' ELSE 'active' END,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, user_id, name, sub_token, xray_uuid, status, data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier, expires_at
	`, id).Scan(
		&sub.ID, &sub.UserID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
		&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier, &sub.ExpiresAt,
	)
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}

	if sub.Status == "active" {
		go h.VPN.BroadcastAddUser(context.Background(), &sub)
	} else {
		go h.VPN.BroadcastRemoveUser(context.Background(), sub.ID)
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *Handler) ResetSubscriptionTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	var sub models.Subscription
	err = h.DB.Pool.QueryRow(r.Context(), `
		UPDATE subscriptions
		SET raw_used_bytes = 0,
		    billed_used_bytes = 0,
		    status = CASE WHEN status = 'limited' THEN 'active' ELSE status END,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, xray_uuid, status
	`, id).Scan(&sub.ID, &sub.XrayUUID, &sub.Status)
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}
	if sub.Status == "active" {
		go h.VPN.BroadcastAddUser(context.Background(), &sub)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
}

func (h *Handler) ExtendSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	var req struct {
		AddDays int     `json:"add_days"`
		AddGB   float64 `json:"add_gb"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	addBytes := int64(req.AddGB * 1024 * 1024 * 1024)
	var sub models.Subscription
	err = h.DB.Pool.QueryRow(r.Context(), `
		UPDATE subscriptions
		SET expires_at = CASE
				WHEN $1 > 0 THEN GREATEST(COALESCE(expires_at, NOW()), NOW()) + ($1 || ' days')::interval
				ELSE expires_at
			END,
			data_limit_bytes = CASE
				WHEN $2 > 0 THEN data_limit_bytes + $2
				ELSE data_limit_bytes
			END,
			status = CASE WHEN status IN ('expired', 'limited') THEN 'active' ELSE status END,
			updated_at = NOW()
		WHERE id = $3
		RETURNING id, xray_uuid, status, data_limit_bytes, expires_at
	`, req.AddDays, addBytes, id).Scan(&sub.ID, &sub.XrayUUID, &sub.Status, &sub.DataLimitBytes, &sub.ExpiresAt)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if sub.Status == "active" {
		go h.VPN.BroadcastAddUser(context.Background(), &sub)
	}
	writeJSON(w, http.StatusOK, sub)
}

// BulkExtendSubscriptions adds days and/or GB to all active, non-expired subscriptions in a single atomic query.
func (h *Handler) BulkExtendSubscriptions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AddDays int     `json:"add_days"`
		AddGB   float64 `json:"add_gb"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AddDays <= 0 && req.AddGB <= 0 {
		writeError(w, http.StatusBadRequest, "مقدار روز یا حجم باید بزرگ‌تر از صفر باشد")
		return
	}

	var affected int64
	if req.AddDays > 0 {
		tag, err := h.DB.Pool.Exec(r.Context(), `
			UPDATE subscriptions
			SET expires_at = expires_at + ($1 || ' days')::interval,
			    updated_at = NOW()
			WHERE status = 'active'
			  AND expires_at IS NOT NULL
			  AND expires_at > NOW()
		`, req.AddDays)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		affected = tag.RowsAffected()
	}

	if req.AddGB > 0 {
		addBytes := int64(req.AddGB * 1024 * 1024 * 1024)
		tag, err := h.DB.Pool.Exec(r.Context(), `
			UPDATE subscriptions
			SET data_limit_bytes = data_limit_bytes + $1,
			    updated_at = NOW()
			WHERE status = 'active'
			  AND data_limit_bytes > 0
			  AND (expires_at IS NULL OR expires_at > NOW())
		`, addBytes)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if tag.RowsAffected() > affected {
			affected = tag.RowsAffected()
		}
	}

	h.VPN.CreateAlert(r.Context(), "info", "bulk_extend", nil,
		fmt.Sprintf("افزودن همگانی انجام شد (+%d روز، +%.1f GB برای %d اشتراک فعال)", req.AddDays, req.AddGB, affected))

	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"affected": affected,
	})
}

// SetTimeFreeze pauses or resumes subscription expiration globally without losing a single second.
func (h *Handler) SetTimeFreeze(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Freeze bool `json:"freeze"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	currentlyFrozen, frozenAt := h.VPN.GetTimeFreezeState(r.Context())

	if req.Freeze {
		if currentlyFrozen {
			writeJSON(w, http.StatusOK, map[string]any{"frozen": true, "frozen_at": frozenAt})
			return
		}
		now := time.Now().UTC()
		val, _ := json.Marshal(map[string]any{"frozen": true, "frozen_at": now})
		_, err := h.DB.Pool.Exec(r.Context(), `
			INSERT INTO system_settings (key, value, updated_at)
			VALUES ('time_freeze', $1, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		`, val)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		h.VPN.CreateAlert(r.Context(), "warning", "time_freeze_on", nil, "توقف همگانی زمان اشتراک‌ها فعال شد")
		writeJSON(w, http.StatusOK, map[string]any{"frozen": true, "frozen_at": now})
		return
	}

	// Unfreeze: shift all active timed subscriptions forward by exact elapsed pause duration
	var shiftedSec int64
	var affected int64
	if currentlyFrozen && frozenAt != nil {
		shiftedSec = int64(time.Since(*frozenAt).Seconds())
		if shiftedSec > 0 {
			tag, err := h.DB.Pool.Exec(r.Context(), `
				UPDATE subscriptions
				SET expires_at = expires_at + ($1 * INTERVAL '1 second'),
				    updated_at = NOW()
				WHERE status = 'active'
				  AND expires_at IS NOT NULL
			`, shiftedSec)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			affected = tag.RowsAffected()
		}
	}

	val, _ := json.Marshal(map[string]any{"frozen": false, "frozen_at": nil})
	_, err := h.DB.Pool.Exec(r.Context(), `
		INSERT INTO system_settings (key, value, updated_at)
		VALUES ('time_freeze', $1, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, val)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.VPN.CreateAlert(r.Context(), "info", "time_freeze_off", nil,
		fmt.Sprintf("زمان اشتراک‌ها از حالت توقف خارج شد (%d دقیقه به %d اشتراک اضافه شد)", shiftedSec/60, affected))

	writeJSON(w, http.StatusOK, map[string]any{
		"frozen":          false,
		"shifted_seconds": shiftedSec,
		"affected":        affected,
	})
}

func (h *Handler) RevokeSubscriptionToken(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	newToken, err := auth.GenerateSecureToken(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "token gen error")
		return
	}
	newUUID := uuid.New()
	var sub models.Subscription
	err = h.DB.Pool.QueryRow(r.Context(), `
		UPDATE subscriptions
		SET sub_token = $1, xray_uuid = $2, updated_at = NOW()
		WHERE id = $3
		RETURNING id, sub_token, xray_uuid, status
	`, newToken, newUUID, id).Scan(&sub.ID, &sub.SubToken, &sub.XrayUUID, &sub.Status)
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}
	go func() {
		ctx := context.Background()
		h.VPN.BroadcastRemoveUser(ctx, sub.ID)
		if sub.Status == "active" {
			h.VPN.BroadcastAddUser(ctx, &sub)
		}
	}()
	writeJSON(w, http.StatusOK, sub)
}

func (h *Handler) DeleteSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	go h.VPN.BroadcastRemoveUser(context.Background(), id)
	_, err = h.DB.Pool.Exec(r.Context(), `DELETE FROM subscriptions WHERE id = $1`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
