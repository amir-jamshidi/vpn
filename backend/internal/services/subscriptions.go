package services

import (
	"context"
	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type SubscriptionDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// The caller can pass a transaction to atomically record the corresponding order.
func CreateSubscription(ctx context.Context, db SubscriptionDB, req models.Subscription) (models.Subscription, error) {
	subToken, err := auth.GenerateSecureToken(24)
	if err != nil {
		return models.Subscription{}, err
	}
	allowedNodes := req.AllowedNodeIDs
	if allowedNodes == nil {
		allowedNodes = []uuid.UUID{}
	}
	var sub models.Subscription
	err = db.QueryRow(ctx, `
		INSERT INTO subscriptions (
			user_id, plan_id, name, sub_token, data_limit_bytes, traffic_multiplier, expires_at, max_connections, note, allowed_node_ids
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING id, user_id, plan_id, name, sub_token, xray_uuid, status,
		          data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
		          expires_at, max_connections, note, created_at, updated_at
	`, req.UserID, req.PlanID, req.Name, subToken, req.DataLimitBytes, req.TrafficMultiplier, req.ExpiresAt, req.MaxConnections, req.Note, allowedNodes).Scan(
		&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
		&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
		&sub.ExpiresAt, &sub.MaxConnections, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
	)
	return sub, err
}
func ExtendSubscription(ctx context.Context, db SubscriptionDB, id uuid.UUID, days int, addBytes int64) (models.Subscription, error) {
	var sub models.Subscription
	err := db.QueryRow(ctx, `
		UPDATE subscriptions
		SET expires_at = CASE
				WHEN $1 > 0 THEN GREATEST(COALESCE(expires_at, NOW()), NOW()) + ($1 || ' days')::interval
				ELSE expires_at
			END,
			data_limit_bytes = CASE
				WHEN $2::bigint > 0 THEN data_limit_bytes + $2
				ELSE data_limit_bytes
			END,
			status = CASE WHEN status IN ('expired', 'limited') THEN 'active' ELSE status END,
			warned_expiry_at = CASE WHEN $1 > 0 THEN NULL ELSE warned_expiry_at END,
			warned_traffic_at = CASE WHEN $2::bigint > 0 THEN NULL ELSE warned_traffic_at END,
			updated_at = NOW()
		WHERE id = $3
		RETURNING id, xray_uuid, status, data_limit_bytes, expires_at
	`, days, addBytes, id).Scan(&sub.ID, &sub.XrayUUID, &sub.Status, &sub.DataLimitBytes, &sub.ExpiresAt)
	return sub, err
}
