package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrInvalid = errors.New("invalid Telegram action")

type Action struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Value  string `json:"value"`
}

// ApplyConsole runs the same operations as the Telegram confirmation handler,
// enforcing the exact same server-side bot_mode gating (P0-01).
func ApplyConsole(ctx context.Context, tx pgx.Tx, actor uuid.UUID, a Action) error {
	if actor == uuid.Nil || utf8.RuneCountInString(a.Value) > 1500 || len(a.Target) > 64 {
		return ErrInvalid
	}
	a.Value = strings.TrimSpace(a.Value)
	c := &chat{ctx: ctx, tx: tx, webActor: actor, bot: &bot{}}
	var rawMode string
	if !c.one(`SELECT coalesce(owner_id,0), COALESCE(bot_mode, 'disabled'),
 (SELECT value::text::bigint FROM system_settings WHERE key='price_per_gb_toman'),
 (SELECT value::text::bigint FROM system_settings WHERE key='bot_reward_gb'),
 (SELECT value::text::boolean FROM system_settings WHERE key='bot_referrals')
 FROM bot_runtime FOR UPDATE`)(&c.owner, &rawMode, &c.rate, &c.reward, &c.referrals) {
		if c.err == nil {
			return ErrInvalid
		}
		return c.err
	}
	mode, merr := ParseBotMode(rawMode)
	if merr != nil {
		mode = ModeDisabled
	}
	c.mode = mode

	id := number(a.Target)
	toggle := a.Value == "true" || a.Value == "false"
	switch a.Kind {
	case "enabled", "custom", "refs", "admin_alerts", "expiry_alerts":
		if !toggle {
			return ErrInvalid
		}
	case "approve", "reject", "refund":
		if id <= 0 {
			return ErrInvalid
		}
	case "wallet":
		if id <= 0 || a.Value == "" {
			return ErrInvalid
		}
		var exists bool
		if !c.one("SELECT EXISTS(SELECT FROM users JOIN bot_accounts ON id=user_id WHERE telegram_id=$1)", id)(&exists) || !exists {
			return ErrInvalid
		}
	case "retry_messages", "clear_failed":
		if a.Target != "" {
			return ErrInvalid
		}
	case "trial":
		if a.Target != "" || a.Value == "" {
			return ErrInvalid
		}
	case "reset_trial":
		if id <= 0 {
			return ErrInvalid
		}
	case "dm", "discount", "ban", "restore":
		var banned bool
		if id <= 0 || !c.one("SELECT is_banned FROM users JOIN bot_accounts ON id=user_id WHERE telegram_id=$1", id)(&banned) || banned != (a.Kind == "restore") {
			return ErrInvalid
		}
		if a.Kind == "dm" && a.Value == "" {
			return ErrInvalid
		}
	case "broadcast":
		if a.Value == "" || a.Target != "" {
			return ErrInvalid
		}
	case "add":
		if number(a.Value) > 1<<52 {
			return ErrInvalid
		}
	case "remove":
		var exists bool
		if !c.one("SELECT EXISTS(SELECT FROM bot_admins WHERE telegram_id=$1)", id)(&exists) || !exists {
			return ErrInvalid
		}
	case "card", "delete":
		if a.Target != "" {
			var exists bool
			if id <= 0 || !c.one("SELECT EXISTS(SELECT FROM bot_cards WHERE id=$1)", id)(&exists) || !exists {
				return ErrInvalid
			}
		} else if toggle || a.Kind == "delete" {
			return ErrInvalid
		}
	case "plan", "gb", "days", "del_sub":
		if a.Target == "" && a.Kind == "plan" && !toggle {
			break
		}
		sid, err := uuid.Parse(a.Target)
		if err != nil {
			return ErrInvalid
		}
		var exists bool
		query := "SELECT EXISTS(SELECT FROM plans WHERE id=$1 AND bot_visible)"
		if a.Kind == "del_sub" {
			query = "SELECT EXISTS(SELECT FROM subscriptions WHERE id=$1)"
		} else if a.Kind != "plan" {
			query = "SELECT EXISTS(SELECT FROM subscriptions JOIN bot_accounts USING(user_id) WHERE id=$1)"
		}
		if !c.one(query, sid)(&exists) || !exists {
			return ErrInvalid
		}
		a.Target = compact(sid)
	case "rate", "reward", "support":
	default:
		return ErrInvalid
	}
	c.apply(change{Kind: a.Kind, Target: a.Target, Value: a.Value})
	return c.err
}

const overview = `SELECT jsonb_build_object(
 'enabled',enabled,'online',coalesce(last_poll>now()-interval '90 seconds',false),
 'bot_mode',coalesce(bot_mode,'disabled'),
 'sales_enabled',coalesce(sales_enabled,false),
 'payment_mode',coalesce(payment_mode,'disabled'),
 'owner',owner_id::text,'username',username,
 'support',coalesce(nullif((SELECT value#>>'{}' FROM system_settings WHERE key='bot_support'),''),support,''),
 'rate',(SELECT value FROM system_settings WHERE key='price_per_gb_toman'),
 'custom',(SELECT value FROM system_settings WHERE key='bot_custom'),
 'refs',(SELECT value FROM system_settings WHERE key='bot_referrals'),
 'reward',(SELECT value FROM system_settings WHERE key='bot_reward_gb'),
 'admin_alerts',coalesce((SELECT value::text::boolean FROM system_settings WHERE key='bot_admin_alerts'),true),
 'expiry_alerts',coalesce((SELECT value::text::boolean FROM system_settings WHERE key='bot_expiry_alerts'),true),
 'trial',coalesce((SELECT value FROM system_settings WHERE key='bot_trial'),'{"enabled":false,"hours":24,"mb":500,"max_connections":1,"node_ids":[]}'::jsonb),
 'nodes',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'name',name,'role',role,'region',region,'is_active',is_active) ORDER BY role,name) FROM nodes WHERE is_active AND NOT is_killed),'[]'::jsonb),
 'users',(SELECT count(*) FROM bot_accounts),
 'active',(SELECT count(*) FROM subscriptions s JOIN bot_accounts USING(user_id) JOIN users u ON u.id=s.user_id WHERE status='active' AND NOT is_banned),
 'sales',(SELECT count(*) FROM bot_orders WHERE status='approved' OR test_confirmed_at IS NOT NULL),
 'amount',(SELECT coalesce(sum(amount),0) FROM bot_orders WHERE status='approved' OR test_confirmed_at IS NOT NULL),
 'pending_review',(SELECT count(*) FROM bot_orders WHERE status='submitted'),
 'invites',(SELECT count(*) FROM bot_rewards WHERE friend IS NOT NULL),
 'pending',(SELECT count(*) FROM bot_messages WHERE NOT failed),
 'failed',(SELECT count(*) FROM bot_messages WHERE failed)
 ) FROM bot_runtime`

var sections = map[string]string{
	"plans":  `SELECT id,duration_days AS days,data_limit_bytes/1073741824 AS gb,COALESCE(stars_price,0) AS stars_price,is_active AS enabled FROM plans WHERE bot_visible ORDER BY days,gb,id`,
	"cards":  `SELECT id::text,'****-****-****-'||right(number,4) AS number,holder,enabled FROM bot_cards ORDER BY bot_cards.id`,
	"admins": `SELECT telegram_id::text AS id FROM bot_admins ORDER BY telegram_id`,
	"orders": `SELECT o.id::text,coalesce(NULLIF(o.order_code,''),o.id::text) AS code,u.telegram_id::text AS customer,u.display_name AS customer_name,coalesce(u.telegram_username,'') AS customer_username,
 o.days,o.gb,o.amount,COALESCE(o.stars_amount,0) AS stars_amount,COALESCE(o.currency,'IRT') AS currency,o.created_at AS ordered,o.renewal IS NOT NULL AS renewal,o.order_kind,
 o.payment_method,left(o.receipt_text, 120) AS receipt_text,o.receipt_file_id<>'' AS has_receipt_photo,o.reject_reason,
 CASE WHEN coalesce(NULLIF(o.card_number,''),(SELECT number FROM bot_cards WHERE id=o.card),'')<>'' THEN '****-'||right(coalesce(NULLIF(o.card_number,''),(SELECT number FROM bot_cards WHERE id=o.card),''),4) ELSE '' END AS card_number,
 coalesce(NULLIF(o.card_holder,''),(SELECT holder FROM bot_cards WHERE id=o.card),'') AS card_holder,
 CASE
  WHEN o.status='refunded' THEN 'refunded'
  WHEN o.status='approved' OR o.test_confirmed_at IS NOT NULL THEN 'approved'
  WHEN o.status='submitted' THEN 'submitted'
  WHEN o.status='rejected' THEN 'rejected'
  WHEN o.cancelled OR o.status='cancelled' THEN 'cancelled'
  WHEN o.created_at<now()-interval '30 minutes' THEN 'expired'
  ELSE 'pending'
 END AS status_code,
 CASE
  WHEN o.status='refunded' THEN 'بازپرداخت شده'
  WHEN o.status='approved' OR o.test_confirmed_at IS NOT NULL THEN 'تأیید شده'
  WHEN o.status='submitted' THEN 'در انتظار تأیید'
  WHEN o.status='rejected' THEN 'رد شده'
  WHEN o.cancelled OR o.status='cancelled' THEN 'لغو شده'
  WHEN o.created_at<now()-interval '30 minutes' THEN 'منقضی'
  ELSE 'در انتظار پرداخت'
 END AS status
 FROM bot_orders o JOIN users u ON u.id=o.buyer ORDER BY (o.status='submitted') DESC, o.id DESC`,
	"rewards": `SELECT r.id::text,u.telegram_id::text AS customer,f.telegram_id::text AS friend,r.gb,r.days,r.created_at AS ordered
 FROM bot_rewards r LEFT JOIN users u ON u.id=r.recipient LEFT JOIN users f ON f.id=r.friend ORDER BY r.id DESC`,
	"users": `SELECT u.telegram_id::text AS id,u.display_name AS name,u.telegram_username AS username,u.is_banned AS banned,u.wallet_balance,b.discount,b.pending_gb,b.trial_claimed_at IS NOT NULL AS trial_claimed,
 coalesce((SELECT jsonb_agg(jsonb_build_object('id',s.id,'name',s.name,'gb',s.data_limit_bytes/1073741824,'status',s.status) ORDER BY s.created_at DESC) FROM subscriptions s WHERE s.user_id=u.id),'[]') AS subs
 FROM bot_accounts b JOIN users u ON u.id=b.user_id
 WHERE $2='' OR u.telegram_id::text=$2 OR u.telegram_username ILIKE '%'||$2||'%' OR u.display_name ILIKE '%'||$2||'%' ORDER BY started_at DESC,u.id`,
	"audit": `SELECT a.id::text,coalesce(a.actor::text,'') AS tg_actor,coalesce(ad.username,'') AS web_actor,a.action,a.created_at
 FROM bot_audit a LEFT JOIN admins ad ON ad.id=a.web_actor ORDER BY a.id DESC`,
}

func Console(ctx context.Context, tx pgx.Tx, section, search string, page int) (map[string]any, error) {
	var summary json.RawMessage
	if err := tx.QueryRow(ctx, overview).Scan(&summary); err != nil {
		return nil, err
	}
	items := []json.RawMessage{}
	if section != "" && section != "settings" && section != "messages" {
		q, ok := sections[section]
		if !ok || page < 0 || page > 1000000 {
			return nil, ErrInvalid
		}
		args := []any{page * 20}
		if section == "users" {
			args = append(args, digits(strings.TrimPrefix(strings.TrimSpace(search), "@")))
		}
		rows, err := tx.Query(ctx, "SELECT to_jsonb(t) FROM ("+q+" LIMIT 21 OFFSET $1) t", args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var item json.RawMessage
			if err = rows.Scan(&item); err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return map[string]any{"summary": summary, "items": items[:min(20, len(items))], "more": len(items) > 20}, nil
}

func Report(ctx context.Context, tx pgx.Tx, fromStr, toStr string) (map[string]any, error) {
	var summary json.RawMessage
	if err := tx.QueryRow(ctx, overview).Scan(&summary); err != nil {
		return nil, err
	}
	var fromTime, toTime *time.Time
	loc := tehran
	if loc == nil {
		loc = time.UTC
	}
	if s := strings.TrimSpace(fromStr); s != "" {
		t, err := time.ParseInLocation("2006-01-02", s, loc)
		if err != nil {
			return nil, ErrInvalid
		}
		fromTime = &t
	}
	if s := strings.TrimSpace(toStr); s != "" {
		t, err := time.ParseInLocation("2006-01-02", s, loc)
		if err != nil {
			return nil, ErrInvalid
		}
		end := t.Add(24 * time.Hour)
		toTime = &end
	}

	var totals json.RawMessage
	err := tx.QueryRow(ctx, `
		WITH paid AS (
			SELECT o.id, o.amount, o.renewal IS NOT NULL AS renewal, o.payment_method, o.order_kind,
			       coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) AS paid_at
			FROM bot_orders o
			WHERE (o.status = 'approved' OR o.test_confirmed_at IS NOT NULL)
			  AND ($1::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) >= $1)
			  AND ($2::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) < $2)
		)
		SELECT jsonb_build_object(
			'total_orders', count(*),
			'total_amount', coalesce(sum(amount), 0),
			'cash_in_orders', count(*) FILTER (WHERE payment_method = 'card'),
			'cash_in_amount', coalesce(sum(amount) FILTER (WHERE payment_method = 'card'), 0),
			'sub_orders', count(*) FILTER (WHERE order_kind <> 'topup'),
			'sub_amount', coalesce(sum(amount) FILTER (WHERE order_kind <> 'topup'), 0),
			'new_orders', count(*) FILTER (WHERE order_kind <> 'topup' AND NOT renewal),
			'new_amount', coalesce(sum(amount) FILTER (WHERE order_kind <> 'topup' AND NOT renewal), 0),
			'renewal_orders', count(*) FILTER (WHERE order_kind <> 'topup' AND renewal),
			'renewal_amount', coalesce(sum(amount) FILTER (WHERE order_kind <> 'topup' AND renewal), 0),
			'topup_orders', count(*) FILTER (WHERE order_kind = 'topup'),
			'topup_amount', coalesce(sum(amount) FILTER (WHERE order_kind = 'topup'), 0),
			'card_orders', count(*) FILTER (WHERE payment_method = 'card'),
			'card_amount', coalesce(sum(amount) FILTER (WHERE payment_method = 'card'), 0),
			'wallet_orders', count(*) FILTER (WHERE payment_method = 'wallet'),
			'wallet_amount', coalesce(sum(amount) FILTER (WHERE payment_method = 'wallet'), 0),
			'test_orders', count(*) FILTER (WHERE payment_method = 'test'),
			'test_amount', coalesce(sum(amount) FILTER (WHERE payment_method = 'test'), 0),
			'wallet_liability', coalesce((SELECT sum(wallet_balance) FROM users), 0),
			'pending_review', (SELECT count(*) FROM bot_orders WHERE status = 'submitted'),
			'rejected_orders', (SELECT count(*) FROM bot_orders WHERE status = 'rejected'
				AND ($1::timestamptz IS NULL OR coalesce(reviewed_at, created_at) >= $1)
				AND ($2::timestamptz IS NULL OR coalesce(reviewed_at, created_at) < $2))
		) FROM paid
	`, fromTime, toTime).Scan(&totals)
	if err != nil {
		return nil, err
	}

	byCard := []json.RawMessage{}
	rows, err := tx.Query(ctx, `
		SELECT to_jsonb(t) FROM (
			SELECT
				CASE WHEN coalesce(NULLIF(o.card_number, ''), c.number, '')<>'' THEN '****-'||right(coalesce(NULLIF(o.card_number, ''), c.number, ''),4) ELSE 'نامشخص' END AS card_number,
				coalesce(NULLIF(o.card_holder, ''), c.holder, '—') AS card_holder,
				count(*) AS orders,
				coalesce(sum(o.amount) FILTER (WHERE o.order_kind <> 'topup'), 0) AS sub_amount,
				coalesce(sum(o.amount) FILTER (WHERE o.order_kind = 'topup'), 0) AS topup_amount,
				coalesce(sum(o.amount), 0) AS amount
			FROM bot_orders o
			LEFT JOIN bot_cards c ON c.id = o.card
			WHERE (o.status = 'approved' OR o.test_confirmed_at IS NOT NULL)
			  AND o.payment_method IN ('card', 'test')
			  AND ($1::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) >= $1)
			  AND ($2::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) < $2)
			GROUP BY 1, 2
			ORDER BY amount DESC, orders DESC
		) t
	`, fromTime, toTime)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item json.RawMessage
		if err = rows.Scan(&item); err != nil {
			rows.Close()
			return nil, err
		}
		byCard = append(byCard, item)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}

	byDay := []json.RawMessage{}
	drows, err := tx.Query(ctx, `
		SELECT to_jsonb(t) FROM (
			SELECT
				to_char(coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) AT TIME ZONE 'Asia/Tehran', 'YYYY-MM-DD') AS day,
				count(*) AS orders,
				coalesce(sum(o.amount), 0) AS amount
			FROM bot_orders o
			WHERE (o.status = 'approved' OR o.test_confirmed_at IS NOT NULL)
			  AND ($1::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) >= $1)
			  AND ($2::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) < $2)
			GROUP BY 1
			ORDER BY 1 DESC
			LIMIT 90
		) t
	`, fromTime, toTime)
	if err != nil {
		return nil, err
	}
	for drows.Next() {
		var item json.RawMessage
		if err = drows.Scan(&item); err != nil {
			drows.Close()
			return nil, err
		}
		byDay = append(byDay, item)
	}
	drows.Close()
	if err = drows.Err(); err != nil {
		return nil, err
	}

	orders := []json.RawMessage{}
	orows, err := tx.Query(ctx, `
		SELECT to_jsonb(t) FROM (
			SELECT
				o.id::text,
				coalesce(NULLIF(o.order_code, ''), o.id::text) AS code,
				u.telegram_id::text AS customer,
				u.display_name AS customer_name,
				coalesce(u.telegram_username, '') AS customer_username,
				o.days, o.gb, o.amount,
				o.renewal IS NOT NULL AS renewal,
				o.order_kind,
				o.payment_method,
				CASE WHEN coalesce(NULLIF(o.card_number, ''), c.number, '')<>'' THEN '****-'||right(coalesce(NULLIF(o.card_number, ''), c.number, ''),4) ELSE '' END AS card_number,
				coalesce(NULLIF(o.card_holder, ''), c.holder, '') AS card_holder,
				coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) AS paid_at
			FROM bot_orders o
			JOIN users u ON u.id = o.buyer
			LEFT JOIN bot_cards c ON c.id = o.card
			WHERE (o.status = 'approved' OR o.test_confirmed_at IS NOT NULL)
			  AND ($1::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) >= $1)
			  AND ($2::timestamptz IS NULL OR coalesce(o.reviewed_at, o.test_confirmed_at, o.created_at) < $2)
			ORDER BY paid_at DESC, o.id DESC
			LIMIT 1000
		) t
	`, fromTime, toTime)
	if err != nil {
		return nil, err
	}
	for orows.Next() {
		var item json.RawMessage
		if err = orows.Scan(&item); err != nil {
			orows.Close()
			return nil, err
		}
		orders = append(orders, item)
	}
	orows.Close()
	if err = orows.Err(); err != nil {
		return nil, err
	}

	return map[string]any{
		"summary": summary,
		"report": map[string]any{
			"from":    strings.TrimSpace(fromStr),
			"to":      strings.TrimSpace(toStr),
			"totals":  totals,
			"by_card": byCard,
			"by_day":  byDay,
			"orders":  orders,
		},
		"items": []any{},
		"more":  false,
	}, nil
}
