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
	"github.com/atlasvpn/backend/internal/services"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

	type subRef struct {
		id       uuid.UUID
		xrayUUID uuid.UUID
	}
	var removed []subRef

	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		rows, qerr := tx.Query(r.Context(), `SELECT id, xray_uuid FROM subscriptions WHERE user_id = $1`, id)
		if qerr != nil {
			return qerr
		}
		for rows.Next() {
			var sr subRef
			if rows.Scan(&sr.id, &sr.xrayUUID) == nil {
				removed = append(removed, sr)
			}
		}
		rows.Close()
		for _, sr := range removed {
			if err := services.RecordTombstoneTx(r.Context(), tx, sr.id, sr.xrayUUID, "user_deleted"); err != nil {
				return err
			}
			sid := sr.id
			if err := services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "remove_user"); err != nil {
				return err
			}
		}
		_, err := tx.Exec(r.Context(), `DELETE FROM users WHERE id = $1`, id)
		return err
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "user_deleted", "user", id.String(), map[string]any{"subscriptions_removed": len(removed)})
	for _, sr := range removed {
		go h.VPN.BroadcastRemoveUser(context.Background(), sr.id)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Plans ---

func (h *Handler) ListPlans(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, name, description, data_limit_bytes, duration_days, price,
		       COALESCE(stars_price, 0), traffic_multiplier, max_connections, is_active, created_at, updated_at
		FROM plans WHERE NOT bot_visible ORDER BY created_at DESC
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
			&p.Price, &p.StarsPrice, &p.TrafficMultiplier, &p.MaxConnections, &p.IsActive, &p.CreatedAt, &p.UpdatedAt) == nil {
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
		StarsPrice        int64   `json:"stars_price"`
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
		INSERT INTO plans (name, description, data_limit_bytes, duration_days, price, stars_price, traffic_multiplier, max_connections)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING id, name, description, data_limit_bytes, duration_days, price, COALESCE(stars_price,0), traffic_multiplier, max_connections, is_active, created_at, updated_at
	`, req.Name, req.Description, limitBytes, req.DurationDays, req.Price, req.StarsPrice, req.TrafficMultiplier, req.MaxConnections).Scan(
		&p.ID, &p.Name, &p.Description, &p.DataLimitBytes, &p.DurationDays, &p.Price, &p.StarsPrice,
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
	deleted, err := h.DB.Pool.Exec(r.Context(), `DELETE FROM plans WHERE id = $1 AND NOT bot_visible`, id)
	if err == nil && deleted.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "طرح پنل یافت نشد")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Subscriptions ---

func (h *Handler) ListSubscriptions(w http.ResponseWriter, r *http.Request) {
	baseURL := h.canonicalPublicBaseURL(r.Context(), r)
	claims := auth.GetClaims(r.Context())
	isSuperAdmin := claims != nil && claims.Role == "superadmin"

	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT s.id, s.user_id, u.display_name, s.plan_id, s.name, s.sub_token, s.xray_uuid,
		       s.status, COALESCE(s.provisioning_state, 'ready'),
		       s.data_limit_bytes, s.raw_used_bytes, s.billed_used_bytes,
		       s.traffic_multiplier, s.expires_at, s.max_connections,
		       s.last_online_at, s.online_ip_count, s.iran_direct,
		       COALESCE(s.support_ref, ''), s.note, s.created_at, s.updated_at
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
			&s.Status, &s.ProvisioningState,
			&s.DataLimitBytes, &s.RawUsedBytes, &s.BilledUsedBytes,
			&s.TrafficMultiplier, &s.ExpiresAt, &s.MaxConnections,
			&s.LastOnlineAt, &s.OnlineIPCount, &s.IranDirect,
			&s.SupportRef, &s.Note, &s.CreatedAt, &s.UpdatedAt,
		); err == nil {
			if isSuperAdmin {
				s.SubURL = fmt.Sprintf("%s/sub/%s", baseURL, s.SubToken)
			} else {
				// P0-03: Redact raw subscription credentials from non-superadmin list views.
				s.SubToken = ""
				s.XrayUUID = uuid.Nil
				s.SubURL = ""
			}
			subs = append(subs, s)
		}
	}
	if subs == nil {
		subs = []models.Subscription{}
	}
	writeJSON(w, http.StatusOK, subs)
}

func (h *Handler) RevealSubscriptionCredentials(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	var token string
	var xrayUUID uuid.UUID
	var name string
	err = h.DB.Pool.QueryRow(r.Context(), `SELECT name, sub_token, xray_uuid FROM subscriptions WHERE id = $1`, id).Scan(&name, &token, &xrayUUID)
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}
	h.RecordAudit(r.Context(), "subscription_credentials_revealed", "subscription", id.String(), map[string]any{"name": name})
	baseURL := h.canonicalPublicBaseURL(r.Context(), r)
	writeJSON(w, http.StatusOK, map[string]string{
		"id":        id.String(),
		"sub_token": token,
		"xray_uuid": xrayUUID.String(),
		"sub_url":   fmt.Sprintf("%s/sub/%s", baseURL, token),
	})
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

	var sub models.Subscription
	err := pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var userID uuid.UUID
		if req.UserID != nil {
			userID = *req.UserID
		} else {
			displayName := strings.TrimSpace(req.NewUserName)
			if displayName == "" {
				displayName = req.Name
			}
			if err := tx.QueryRow(r.Context(), `INSERT INTO users (display_name) VALUES ($1) RETURNING id`, displayName).Scan(&userID); err != nil {
				return err
			}
		}
		var cerr error
		sub, cerr = services.CreateSubscription(r.Context(), tx, models.Subscription{
			UserID: userID, PlanID: req.PlanID, Name: req.Name, DataLimitBytes: limitBytes,
			TrafficMultiplier: req.TrafficMultiplier, ExpiresAt: expiresAt, MaxConnections: req.MaxConnections,
			ProvisioningState: "pending", Note: req.Note,
		})
		if cerr != nil {
			return cerr
		}
		// P0-05: Atomically record durable desired-state sync job in the same DB transaction.
		sid := sub.ID
		return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "add_user")
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "subscription_created", "subscription", sub.ID.String(), map[string]any{"name": sub.Name})
	// Immediate best-effort live push (durable sync queue guarantees convergence even if this fails)
	go h.VPN.BroadcastAddUser(context.Background(), &sub)

	baseURL := h.canonicalPublicBaseURL(r.Context(), r)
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
	var prevStatus string
	var prevIranDirect bool

	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			SELECT id, user_id, plan_id, name, sub_token, xray_uuid, status,
			       data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
			       expires_at, max_connections, iran_direct, note, created_at, updated_at
			FROM subscriptions WHERE id = $1 FOR UPDATE
		`, id).Scan(
			&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
			&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
			&sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
		); err != nil {
			return err
		}

		prevStatus = sub.Status
		prevIranDirect = sub.IranDirect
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

		if _, err := tx.Exec(r.Context(), `
			UPDATE subscriptions
			SET name=$1, data_limit_bytes=$2, traffic_multiplier=$3, expires_at=$4,
			    status=$5, max_connections=$6, iran_direct=$7, note=$8, updated_at=NOW()
			WHERE id=$9
		`, sub.Name, sub.DataLimitBytes, sub.TrafficMultiplier, sub.ExpiresAt, sub.Status, sub.MaxConnections, sub.IranDirect, sub.Note, id); err != nil {
			return err
		}

		sid := sub.ID
		if prevIranDirect != sub.IranDirect {
			return services.EnqueueSyncJobTx(r.Context(), tx, nil, nil, "full_sync")
		}
		if prevStatus != sub.Status {
			if sub.Status == "active" {
				return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "add_user")
			}
			_ = services.RecordTombstoneTx(r.Context(), tx, sub.ID, sub.XrayUUID, "status_"+sub.Status)
			return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "remove_user")
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	if prevIranDirect != sub.IranDirect {
		// P0-04: Record policy audit entry for Iran Direct toggle while preserving the hidden 10-click UI trigger!
		h.RecordAudit(r.Context(), "subscription_iran_direct_changed", "subscription", sub.ID.String(), map[string]any{
			"from": prevIranDirect,
			"to":   sub.IranDirect,
		})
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
	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			UPDATE subscriptions
			SET status = CASE WHEN status = 'active' THEN 'disabled' ELSE 'active' END,
			    updated_at = NOW()
			WHERE id = $1
			RETURNING id, user_id, name, sub_token, xray_uuid, status, data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier, expires_at
		`, id).Scan(
			&sub.ID, &sub.UserID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
			&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier, &sub.ExpiresAt,
		); err != nil {
			return err
		}
		sid := sub.ID
		if sub.Status == "active" {
			return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "add_user")
		}
		_ = services.RecordTombstoneTx(r.Context(), tx, sub.ID, sub.XrayUUID, "admin_disabled")
		return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "remove_user")
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}

	h.RecordAudit(r.Context(), "subscription_toggled", "subscription", sub.ID.String(), map[string]any{"status": sub.Status})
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
	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		// P0-06: Re-evaluate BOTH time and quota limits on reset — do not reactivate an expired subscription!
		if err := tx.QueryRow(r.Context(), `
			UPDATE subscriptions
			SET raw_used_bytes = 0,
			    billed_used_bytes = 0,
			    warned_traffic_at = NULL,
			    status = CASE
			        WHEN status = 'limited' AND (expires_at IS NULL OR expires_at > NOW()) THEN 'active'
			        WHEN status = 'limited' AND expires_at IS NOT NULL AND expires_at <= NOW() THEN 'expired'
			        ELSE status
			    END,
			    updated_at = NOW()
			WHERE id = $1
			RETURNING id, xray_uuid, status
		`, id).Scan(&sub.ID, &sub.XrayUUID, &sub.Status); err != nil {
			return err
		}
		if sub.Status == "active" {
			sid := sub.ID
			return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "add_user")
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}
	h.RecordAudit(r.Context(), "subscription_traffic_reset", "subscription", sub.ID.String(), map[string]any{"status": sub.Status})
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
	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var eerr error
		sub, eerr = services.ExtendSubscription(r.Context(), tx, id, req.AddDays, addBytes)
		if eerr != nil {
			return eerr
		}
		if sub.Status == "active" {
			sid := sub.ID
			return services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "add_user")
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "subscription_extended", "subscription", id.String(), map[string]any{"add_days": req.AddDays, "add_gb": req.AddGB})
	if sub.Status == "active" {
		go h.VPN.BroadcastAddUser(context.Background(), &sub)
	}
	writeJSON(w, http.StatusOK, sub)
}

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
	err := pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if req.AddDays > 0 {
			tag, err := tx.Exec(r.Context(), `
				UPDATE subscriptions
				SET expires_at = expires_at + ($1 || ' days')::interval,
				    updated_at = NOW()
				WHERE status = 'active'
				  AND expires_at IS NOT NULL
				  AND expires_at > NOW()
			`, req.AddDays)
			if err != nil {
				return err
			}
			affected = tag.RowsAffected()
		}
		if req.AddGB > 0 {
			addBytes := int64(req.AddGB * 1024 * 1024 * 1024)
			tag, err := tx.Exec(r.Context(), `
				UPDATE subscriptions
				SET data_limit_bytes = data_limit_bytes + $1,
				    updated_at = NOW()
				WHERE status = 'active'
				  AND data_limit_bytes > 0
				  AND (expires_at IS NULL OR expires_at > NOW())
			`, addBytes)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > affected {
				affected = tag.RowsAffected()
			}
		}
		return services.EnqueueSyncJobTx(r.Context(), tx, nil, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "subscriptions_bulk_extended", "subscription", "bulk", map[string]any{"add_days": req.AddDays, "add_gb": req.AddGB, "affected": affected})
	h.VPN.CreateAlert(r.Context(), "info", "bulk_extend", nil,
		fmt.Sprintf("افزودن همگانی انجام شد (+%d روز، +%.1f GB برای %d اشتراک فعال)", req.AddDays, req.AddGB, affected))

	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"affected": affected,
	})
}

// SetTimeFreeze pauses or resumes subscription expiration transactionally and idempotently,
// crediting ONLY overlapping paused time per subscription (including subscriptions created mid-freeze) (P0-06).
func (h *Handler) SetTimeFreeze(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Freeze bool `json:"freeze"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var resp map[string]any
	err := pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var raw []byte
		var cur struct {
			Frozen   bool       `json:"frozen"`
			FrozenAt *time.Time `json:"frozen_at"`
		}
		if err := tx.QueryRow(r.Context(), `SELECT value FROM system_settings WHERE key = 'time_freeze' FOR UPDATE`).Scan(&raw); err == nil {
			_ = json.Unmarshal(raw, &cur)
		}

		if req.Freeze {
			if cur.Frozen {
				resp = map[string]any{"frozen": true, "frozen_at": cur.FrozenAt}
				return nil
			}
			now := time.Now().UTC()
			val, _ := json.Marshal(map[string]any{"frozen": true, "frozen_at": now})
			if _, err := tx.Exec(r.Context(), `
				INSERT INTO system_settings (key, value, updated_at)
				VALUES ('time_freeze', $1, NOW())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
			`, val); err != nil {
				return err
			}
			resp = map[string]any{"frozen": true, "frozen_at": now}
			return nil
		}

		// Idempotent unfreeze: if already unfrozen, do nothing!
		if !cur.Frozen || cur.FrozenAt == nil {
			resp = map[string]any{"frozen": false, "shifted_seconds": int64(0), "affected": int64(0)}
			return nil
		}

		now := time.Now().UTC()
		totalPauseSec := int64(now.Sub(*cur.FrozenAt).Seconds())
		if totalPauseSec < 0 {
			totalPauseSec = 0
		}

		var affected int64
		if totalPauseSec > 0 {
			// Credit ONLY overlapping paused time: from GREATEST(created_at, frozen_at) to NOW(),
			// for active timed subscriptions whose expiry had not passed before the pause began (P0-06).
			tag, err := tx.Exec(r.Context(), `
				UPDATE subscriptions
				SET expires_at = expires_at + GREATEST(INTERVAL '0 seconds', ($2::timestamptz - GREATEST(created_at, $1::timestamptz))),
				    frozen_credit_seconds = frozen_credit_seconds + GREATEST(0, EXTRACT(EPOCH FROM ($2::timestamptz - GREATEST(created_at, $1::timestamptz)))::bigint),
				    updated_at = NOW()
				WHERE status = 'active'
				  AND expires_at IS NOT NULL
				  AND expires_at >= GREATEST(created_at, $1::timestamptz)
			`, *cur.FrozenAt, now)
			if err != nil {
				return err
			}
			affected = tag.RowsAffected()
		}

		val, _ := json.Marshal(map[string]any{"frozen": false, "frozen_at": nil})
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO system_settings (key, value, updated_at)
			VALUES ('time_freeze', $1, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		`, val); err != nil {
			return err
		}
		if err := services.EnqueueSyncJobTx(r.Context(), tx, nil, nil, "full_sync"); err != nil {
			return err
		}
		resp = map[string]any{
			"frozen":          false,
			"shifted_seconds": totalPauseSec,
			"affected":        affected,
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if req.Freeze {
		h.RecordAudit(r.Context(), "time_freeze_on", "system", "time_freeze", nil)
		h.VPN.CreateAlert(r.Context(), "warning", "time_freeze_on", nil, "توقف همگانی زمان اشتراک‌ها فعال شد")
	} else {
		h.RecordAudit(r.Context(), "time_freeze_off", "system", "time_freeze", resp)
		h.VPN.CreateAlert(r.Context(), "info", "time_freeze_off", nil, "زمان اشتراک‌ها از حالت توقف خارج شد")
	}
	writeJSON(w, http.StatusOK, resp)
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
	var oldUUID uuid.UUID

	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `SELECT xray_uuid FROM subscriptions WHERE id = $1 FOR UPDATE`, id).Scan(&oldUUID); err != nil {
			return err
		}
		if err := tx.QueryRow(r.Context(), `
			UPDATE subscriptions
			SET sub_token = $1, xray_uuid = $2, updated_at = NOW()
			WHERE id = $3
			RETURNING id, sub_token, xray_uuid, status
		`, newToken, newUUID, id).Scan(&sub.ID, &sub.SubToken, &sub.XrayUUID, &sub.Status); err != nil {
			return err
		}
		if err := services.RecordTombstoneTx(r.Context(), tx, sub.ID, oldUUID, "credential_rotated"); err != nil {
			return err
		}
		return services.EnqueueSyncJobTx(r.Context(), tx, nil, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "subscription not found")
		return
	}

	h.RecordAudit(r.Context(), "subscription_credentials_rotated", "subscription", id.String(), nil)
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
	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var xrayUUID uuid.UUID
		if err := tx.QueryRow(r.Context(), `SELECT xray_uuid FROM subscriptions WHERE id = $1 FOR UPDATE`, id).Scan(&xrayUUID); err != nil {
			return err
		}
		if err := services.RecordTombstoneTx(r.Context(), tx, id, xrayUUID, "subscription_deleted"); err != nil {
			return err
		}
		sid := id
		if err := services.EnqueueSyncJobTx(r.Context(), tx, nil, &sid, "remove_user"); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `DELETE FROM subscriptions WHERE id = $1`, id)
		return err
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.RecordAudit(r.Context(), "subscription_deleted", "subscription", id.String(), nil)
	go h.VPN.BroadcastRemoveUser(context.Background(), id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Named Installation Profiles under one Subscription (P0-06) ---

func (h *Handler) ListSubscriptionProfiles(w http.ResponseWriter, r *http.Request) {
	subID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	rows, err := h.DB.Pool.Query(r.Context(), `
		SELECT id, subscription_id, name, xray_uuid, is_active, created_at, revoked_at
		FROM subscription_profiles WHERE subscription_id = $1 ORDER BY created_at ASC
	`, subID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	profiles := []models.SubscriptionProfile{}
	for rows.Next() {
		var p models.SubscriptionProfile
		if rows.Scan(&p.ID, &p.SubscriptionID, &p.Name, &p.XrayUUID, &p.IsActive, &p.CreatedAt, &p.RevokedAt) == nil {
			profiles = append(profiles, p)
		}
	}
	writeJSON(w, http.StatusOK, profiles)
}

func (h *Handler) CreateSubscriptionProfile(w http.ResponseWriter, r *http.Request) {
	subID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "profile name is required")
		return
	}
	var prof models.SubscriptionProfile
	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var maxConn, currentCount int
		if err := tx.QueryRow(r.Context(), `
			SELECT max_connections, (SELECT COUNT(*) FROM subscription_profiles WHERE subscription_id = $1 AND is_active = TRUE)
			FROM subscriptions WHERE id = $1 FOR UPDATE
		`, subID).Scan(&maxConn, &currentCount); err != nil {
			return err
		}
		if maxConn > 0 && currentCount >= maxConn {
			return fmt.Errorf("حداکثر تعداد پروفایل‌های مجاز (%d) تکمیل شده است", maxConn)
		}
		var perr error
		prof, perr = services.CreateSubscriptionProfile(r.Context(), tx, subID, req.Name)
		if perr != nil {
			return perr
		}
		return services.EnqueueSyncJobTx(r.Context(), tx, nil, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.RecordAudit(r.Context(), "subscription_profile_created", "subscription", subID.String(), map[string]any{"profile_id": prof.ID.String(), "name": prof.Name})
	writeJSON(w, http.StatusCreated, prof)
}

func (h *Handler) RevokeSubscriptionProfile(w http.ResponseWriter, r *http.Request) {
	subID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid subscription id")
		return
	}
	profID, err := uuid.Parse(chi.URLParam(r, "profileId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid profile id")
		return
	}
	err = pgx.BeginFunc(r.Context(), h.DB.Pool, func(tx pgx.Tx) error {
		var xuid uuid.UUID
		if err := tx.QueryRow(r.Context(), `
			UPDATE subscription_profiles SET is_active = FALSE, revoked_at = NOW()
			WHERE id = $1 AND subscription_id = $2
			RETURNING xray_uuid
		`, profID, subID).Scan(&xuid); err != nil {
			return err
		}
		if err := services.RecordTombstoneTx(r.Context(), tx, subID, xuid, "profile_revoked"); err != nil {
			return err
		}
		return services.EnqueueSyncJobTx(r.Context(), tx, nil, nil, "full_sync")
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	h.RecordAudit(r.Context(), "subscription_profile_revoked", "subscription", subID.String(), map[string]any{"profile_id": profID.String()})
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}
