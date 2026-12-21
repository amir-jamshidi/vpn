package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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

// ApplyConsole runs the same operations as the Telegram confirmation handler.
// Browser forms use ordinary UUIDs and never supply the actor or bot credentials.
func ApplyConsole(ctx context.Context, tx pgx.Tx, actor uuid.UUID, a Action) error {
	if actor == uuid.Nil || utf8.RuneCountInString(a.Value) > 1500 || len(a.Target) > 64 {
		return ErrInvalid
	}
	a.Value = strings.TrimSpace(a.Value)
	c := &chat{ctx: ctx, tx: tx, webActor: actor, bot: &bot{}}
	if !c.one(`SELECT coalesce(owner_id,0),(SELECT value::text::bigint FROM system_settings WHERE key='price_per_gb_toman') FROM bot_runtime FOR UPDATE`)(&c.owner, &c.rate) {
		if c.err == nil {
			return ErrInvalid
		}
		return c.err
	}
	id := number(a.Target)
	toggle := a.Value == "true" || a.Value == "false"
	switch a.Kind {
	case "enabled", "custom", "refs":
		if !toggle {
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
	case "plan", "gb", "days":
		if a.Target == "" && a.Kind == "plan" && !toggle {
			break
		}
		sid, err := uuid.Parse(a.Target)
		if err != nil {
			return ErrInvalid
		}
		var exists bool
		query := "SELECT EXISTS(SELECT FROM plans WHERE id=$1 AND bot_visible)"
		if a.Kind != "plan" {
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
 'owner',owner_id::text,'username',username,
 'support',coalesce(nullif((SELECT value#>>'{}' FROM system_settings WHERE key='bot_support'),''),support,''),
 'rate',(SELECT value FROM system_settings WHERE key='price_per_gb_toman'),
 'custom',(SELECT value FROM system_settings WHERE key='bot_custom'),
 'refs',(SELECT value FROM system_settings WHERE key='bot_referrals'),
 'reward',(SELECT value FROM system_settings WHERE key='bot_reward_gb'),
 'users',(SELECT count(*) FROM bot_accounts),
 'active',(SELECT count(*) FROM subscriptions s JOIN bot_accounts USING(user_id) JOIN users u ON u.id=s.user_id WHERE status='active' AND NOT is_banned),
 'sales',(SELECT count(*) FROM bot_orders WHERE test_confirmed_at IS NOT NULL),
 'amount',(SELECT coalesce(sum(amount),0) FROM bot_orders WHERE test_confirmed_at IS NOT NULL),
 'invites',(SELECT count(*) FROM bot_rewards WHERE friend IS NOT NULL),
 'pending',(SELECT count(*) FROM bot_messages WHERE NOT failed),
 'failed',(SELECT count(*) FROM bot_messages WHERE failed)
 ) FROM bot_runtime`

var sections = map[string]string{
	"plans":  `SELECT id,duration_days AS days,data_limit_bytes/1073741824 AS gb,is_active AS enabled FROM plans WHERE bot_visible ORDER BY days,gb,id`,
	"cards":  `SELECT id::text,number,holder,enabled FROM bot_cards ORDER BY bot_cards.id`,
	"admins": `SELECT telegram_id::text AS id FROM bot_admins ORDER BY telegram_id`,
	"orders": `SELECT o.id::text,u.telegram_id::text AS customer,o.days,o.gb,o.amount,o.created_at AS ordered,o.renewal IS NOT NULL AS renewal,
 CASE WHEN test_confirmed_at IS NOT NULL THEN 'تأیید آزمایشی' WHEN cancelled THEN 'لغو شده' WHEN o.created_at<now()-interval '30 minutes' THEN 'منقضی' ELSE 'در انتظار' END AS status
 FROM bot_orders o JOIN users u ON u.id=o.buyer ORDER BY o.id DESC`,
	"rewards": `SELECT r.id::text,u.telegram_id::text AS customer,f.telegram_id::text AS friend,r.gb,r.days,r.created_at AS ordered
 FROM bot_rewards r LEFT JOIN users u ON u.id=r.recipient LEFT JOIN users f ON f.id=r.friend ORDER BY r.id DESC`,
	"users": `SELECT u.telegram_id::text AS id,u.display_name AS name,u.telegram_username AS username,u.is_banned AS banned,b.discount,b.pending_gb,
 coalesce((SELECT jsonb_agg(jsonb_build_object('id',s.id,'name',s.name,'gb',s.data_limit_bytes/1073741824,'status',s.status) ORDER BY s.created_at DESC) FROM subscriptions s WHERE s.user_id=u.id),'[]') AS subs
 FROM bot_accounts b JOIN users u ON u.id=b.user_id
 WHERE $2='' OR u.telegram_id::text=$2 OR u.telegram_username ILIKE '%'||$2||'%' OR u.display_name ILIKE '%'||$2||'%' ORDER BY started_at DESC,u.id`,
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
