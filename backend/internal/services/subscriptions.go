package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type SubscriptionDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func GenerateSupportRef() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "SUP-" + strings.ToUpper(hex.EncodeToString(b))
}

// CreateSubscription inserts a subscription atomically within the caller's pool or transaction.
func CreateSubscription(ctx context.Context, db SubscriptionDB, req models.Subscription) (models.Subscription, error) {
	subToken, err := auth.GenerateSecureToken(24)
	if err != nil {
		return models.Subscription{}, err
	}
	allowedNodes := req.AllowedNodeIDs
	if allowedNodes == nil {
		allowedNodes = []uuid.UUID{}
	}
	provState := req.ProvisioningState
	if provState == "" {
		provState = "pending"
	}
	supportRef := req.SupportRef
	if supportRef == "" {
		supportRef = GenerateSupportRef()
	}

	var sub models.Subscription
	err = db.QueryRow(ctx, `
		INSERT INTO subscriptions (
			user_id, plan_id, name, sub_token, data_limit_bytes, traffic_multiplier,
			expires_at, max_connections, note, allowed_node_ids, provisioning_state, support_ref, is_trial
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id, user_id, plan_id, name, sub_token, xray_uuid, status, provisioning_state,
		          data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
		          expires_at, max_connections, iran_direct, is_trial, allowed_node_ids, support_ref, note, created_at, updated_at
	`, req.UserID, req.PlanID, req.Name, subToken, req.DataLimitBytes, req.TrafficMultiplier,
		req.ExpiresAt, req.MaxConnections, req.Note, allowedNodes, provState, supportRef, req.IsTrial).Scan(
		&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status, &sub.ProvisioningState,
		&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
		&sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.IsTrial, &sub.AllowedNodeIDs, &sub.SupportRef, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
	)
	return sub, err
}

// ExtendSubscription extends time/quota while:
// 1. Preserving an unlimited plan (data_limit_bytes=0) unless explicitly changed (P0-06).
// 2. Re-evaluating BOTH time and quota limits before flipping status back to 'active' (P0-06).
// 3. Clearing trial restrictions when converting a trial to a paid subscription if clearTrial is true (P0-07).
func ExtendSubscription(ctx context.Context, db SubscriptionDB, id uuid.UUID, days int, addBytes int64) (models.Subscription, error) {
	return ExtendSubscriptionWithOptions(ctx, db, id, days, addBytes, false)
}

func ExtendSubscriptionWithOptions(ctx context.Context, db SubscriptionDB, id uuid.UUID, days int, addBytes int64, clearTrial bool) (models.Subscription, error) {
	var sub models.Subscription
	err := db.QueryRow(ctx, `
		WITH updated AS (
			UPDATE subscriptions
			SET expires_at = CASE
					WHEN $1 > 0 THEN GREATEST(COALESCE(expires_at, NOW()), NOW()) + ($1 || ' days')::interval
					ELSE expires_at
				END,
				data_limit_bytes = CASE
					WHEN data_limit_bytes = 0 THEN 0
					WHEN $2::bigint > 0 THEN data_limit_bytes + $2
					ELSE data_limit_bytes
				END,
				is_trial = CASE WHEN $4 THEN FALSE ELSE is_trial END,
				allowed_node_ids = CASE WHEN $4 THEN '{}'::uuid[] ELSE allowed_node_ids END,
				warned_expiry_at = CASE WHEN $1 > 0 THEN NULL ELSE warned_expiry_at END,
				warned_traffic_at = CASE WHEN $2::bigint > 0 THEN NULL ELSE warned_traffic_at END,
				updated_at = NOW()
			WHERE id = $3
			RETURNING *
		)
		UPDATE subscriptions s
		SET status = CASE
				WHEN s.status IN ('expired', 'limited')
				  AND (u.expires_at IS NULL OR u.expires_at > NOW())
				  AND (u.data_limit_bytes = 0 OR u.billed_used_bytes < u.data_limit_bytes)
				THEN 'active'
				WHEN s.status = 'active' AND u.data_limit_bytes > 0 AND u.billed_used_bytes >= u.data_limit_bytes
				THEN 'limited'
				WHEN s.status = 'active' AND u.expires_at IS NOT NULL AND u.expires_at <= NOW()
				THEN 'expired'
				ELSE s.status
			END
		FROM updated u
		WHERE s.id = u.id
		RETURNING s.id, s.xray_uuid, s.status, s.data_limit_bytes, s.expires_at, s.is_trial
	`, days, addBytes, id, clearTrial).Scan(&sub.ID, &sub.XrayUUID, &sub.Status, &sub.DataLimitBytes, &sub.ExpiresAt, &sub.IsTrial)
	return sub, err
}

// EnqueueSyncJobTx stores a durable desired-state sync job and bumps nodes.desired_revision
// atomically inside the caller's transaction (P0-05).
func EnqueueSyncJobTx(ctx context.Context, db SubscriptionDB, nodeID *uuid.UUID, subID *uuid.UUID, action string) error {
	if nodeID != nil && *nodeID != uuid.Nil {
		_, err := db.Exec(ctx, `
			WITH bumped AS (
				UPDATE nodes SET desired_revision = desired_revision + 1, updated_at = NOW()
				WHERE id = $1
				RETURNING id, desired_revision
			)
			INSERT INTO node_sync_jobs (node_id, subscription_id, action, desired_revision, status, due_at)
			SELECT id, $2, $3, desired_revision, 'pending', NOW()
			FROM bumped
		`, *nodeID, subID, action)
		return err
	}

	_, err := db.Exec(ctx, `
		WITH bumped AS (
			UPDATE nodes SET desired_revision = desired_revision + 1, updated_at = NOW()
			WHERE is_active = TRUE
			RETURNING id, desired_revision
		)
		INSERT INTO node_sync_jobs (node_id, subscription_id, action, desired_revision, status, due_at)
		SELECT id, $1, $2, desired_revision, 'pending', NOW()
		FROM bumped
	`, subID, action)
	return err
}

// RecordTombstoneTx records a revocation tombstone across active nodes until every affected node acknowledges (P0-05).
func RecordTombstoneTx(ctx context.Context, db SubscriptionDB, subID, xrayUUID uuid.UUID, reason string) error {
	_, err := db.Exec(ctx, `
		INSERT INTO subscription_tombstones (subscription_id, node_id, xray_uuid, reason, created_at, acked_at)
		SELECT $1, id, $2, $3, NOW(), NULL
		FROM nodes
		WHERE is_active = TRUE
		ON CONFLICT (subscription_id, node_id)
		DO UPDATE SET xray_uuid = EXCLUDED.xray_uuid, reason = EXCLUDED.reason, created_at = NOW(), acked_at = NULL
	`, subID, xrayUUID, reason)
	return err
}

// CreateSubscriptionProfile creates a named installation credential with its own UUID and sub_token
// sharing the parent subscription's quota and expiry (P0-06).
func CreateSubscriptionProfile(ctx context.Context, db SubscriptionDB, subID uuid.UUID, name string) (models.SubscriptionProfile, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return models.SubscriptionProfile{}, fmt.Errorf("profile name is required")
	}
	tok, err := auth.GenerateSecureToken(24)
	if err != nil {
		return models.SubscriptionProfile{}, err
	}
	var p models.SubscriptionProfile
	err = db.QueryRow(ctx, `
		INSERT INTO subscription_profiles (subscription_id, name, sub_token)
		VALUES ($1, $2, $3)
		RETURNING id, subscription_id, name, xray_uuid, sub_token, is_active, created_at, revoked_at
	`, subID, name, tok).Scan(&p.ID, &p.SubscriptionID, &p.Name, &p.XrayUUID, &p.SubToken, &p.IsActive, &p.CreatedAt, &p.RevokedAt)
	return p, err
}
