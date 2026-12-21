package telegram

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

func (c *chat) apply(op change) {
	n, id := number(op.Value), number(op.Target)
	fields := strings.Fields(digits(op.Value))
	enabled := op.Value == "true"
	switch op.Kind {
	case "enabled":
		if c.webActor == uuid.Nil {
			c.invalid()
			return
		}
		c.exec("UPDATE bot_runtime SET enabled=$1", enabled)
		if !enabled {
			c.exec("UPDATE bot_accounts SET state='' WHERE state<>''")
			c.exec("UPDATE bot_orders SET cancelled=true WHERE test_confirmed_at IS NULL AND NOT cancelled")
		}
	case "add", "remove":
		if c.webActor == uuid.Nil && c.id != c.owner {
			c.invalid()
			return
		}
		if op.Kind == "add" {
			if n == 0 || n == c.owner {
				c.invalid()
				return
			}
			c.exec("INSERT INTO bot_admins VALUES($1) ON CONFLICT DO NOTHING", n)
			op.Target = fmt.Sprint(n)
		} else {
			c.exec("DELETE FROM bot_admins WHERE telegram_id=$1", id)
		}
	case "rate", "reward":
		if n < 1 || n > 1000000000 || op.Kind == "reward" && n > 300 {
			c.invalid()
			return
		}
		key := "bot_reward_gb"
		if op.Kind == "rate" {
			key = "price_per_gb_toman"
			c.exec("UPDATE plans SET price=data_limit_bytes/1073741824*$1::bigint,updated_at=now() WHERE bot_visible", n)
		}
		c.exec("UPDATE system_settings SET value=to_jsonb($1::bigint),updated_at=now() WHERE key=$2", n, key)
	case "refs", "custom":
		key := "bot_referrals"
		if op.Kind == "custom" {
			key = "bot_custom"
		}
		c.exec("UPDATE system_settings SET value=to_jsonb($1::boolean),updated_at=now() WHERE key=$2", enabled, key)
	case "support":
		name := strings.TrimPrefix(op.Value, "@")
		if !username.MatchString(name) {
			c.invalid()
			return
		}
		c.exec("UPDATE system_settings SET value=to_jsonb($1::text),updated_at=now() WHERE key='bot_support'", name)
	case "ban", "restore":
		var protected bool
		c.one("SELECT EXISTS(SELECT FROM bot_admins WHERE telegram_id=$1)", id)(&protected)
		if id == c.owner || protected || id <= 0 {
			c.invalid()
			return
		}
		c.exec("UPDATE users SET is_banned=$1 WHERE telegram_id=$2", op.Kind == "ban", id)
		if op.Kind == "ban" {
			c.exec("DELETE FROM bot_messages WHERE chat=$1", id)
		}
		c.resync(uuid.Nil)
	case "plan":
		if op.Value == "true" || op.Value == "false" {
			c.exec("UPDATE plans SET is_active=$1,updated_at=now() WHERE bot_visible AND id=$2", enabled, parse(op.Target))
			break
		}
		if len(fields) != 2 {
			c.invalid()
			return
		}
		d, g := number(fields[0]), number(fields[1])
		if d < 1 || d > 90 || g < 1 || g > 300 {
			c.invalid()
			return
		}
		if op.Target == "" {
			c.exec("INSERT INTO plans(name,duration_days,data_limit_bytes,price,bot_visible) VALUES($1,$2,$3,$4,true)", label(d, g), d, g*gb, g*c.rate)
		} else {
			c.exec("UPDATE plans SET name=$1,duration_days=$2,data_limit_bytes=$3,price=$4,updated_at=now() WHERE bot_visible AND id=$5", label(d, g), d, g*gb, g*c.rate, parse(op.Target))
		}
	case "delete":
		c.exec("DELETE FROM bot_cards WHERE id=$1", id)
	case "card":
		if op.Value == "true" || op.Value == "false" {
			c.exec("UPDATE bot_cards SET enabled=$1 WHERE id=$2", enabled, id)
			break
		}
		if len(fields) < 2 || len(fields[0]) != 16 || strings.Trim(fields[0], "0123456789") != "" || utf8.RuneCountInString(op.Value) > 70 {
			c.invalid()
			return
		}
		var exists bool
		c.one("SELECT EXISTS(SELECT FROM bot_cards WHERE number=$1 AND id<>$2)", fields[0], id)(&exists)
		if exists {
			c.invalid()
			return
		}
		holder := strings.Join(fields[1:], " ")
		if id == 0 {
			c.exec("INSERT INTO bot_cards(number,holder) VALUES($1,$2)", fields[0], holder)
		} else {
			c.exec("UPDATE bot_orders SET cancelled=true WHERE card=$1 AND test_confirmed_at IS NULL", id)
			c.exec("UPDATE bot_cards SET number=$1,holder=$2 WHERE id=$3", fields[0], holder, id)
		}
	case "discount":
		if n < 1 || n > 99 {
			c.invalid()
			return
		}
		c.exec(`UPDATE bot_accounts SET discount=$1,discount_version=discount_version+1 WHERE user_id=(SELECT id FROM users WHERE telegram_id=$2)`, n, id)
		c.queue(id, delivery{Text: "🎟 تخفیف سفارش بعدی شما: " + fa(n) + "٪"})
	case "gb", "days":
		if n < 1 || n > 300 || op.Kind == "days" && n > 90 {
			c.invalid()
			return
		}
		var user uuid.UUID
		var name, status string
		sid := parse(op.Target)
		if !c.one(`SELECT s.user_id,u.telegram_id,s.name,s.status FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE s.id=$1 AND s.status IN ('active','expired','limited') FOR UPDATE`, sid)(&user, &id, &name, &status) {
			c.invalid()
			return
		}
		var g, d int64
		if op.Kind == "gb" {
			g = n
		} else {
			d = n
		}
		c.exec(`UPDATE subscriptions SET
 data_limit_bytes=CASE WHEN data_limit_bytes=0 THEN 0 ELSE data_limit_bytes+$1 END,
 expires_at=CASE WHEN expires_at IS NULL OR $2::integer=0 THEN expires_at ELSE greatest(expires_at,now())+$2*interval '1 day' END,updated_at=now() WHERE id=$3`, g*gb, d, sid)
		c.exec(`UPDATE subscriptions SET status='active' WHERE id=$1 AND (expires_at IS NULL OR expires_at>now()) AND (data_limit_bytes=0 OR billed_used_bytes<data_limit_bytes)`, sid)
		c.exec("INSERT INTO bot_rewards(recipient,gb,days) VALUES($1,$2,$3)", user, g, d)
		c.queue(id, delivery{Text: "🎁 هدیه برای " + name + "\n" + label(d, g)})
		if status != "active" {
			c.resync(sid)
		}
	case "dm", "broadcast":
		if op.Kind == "dm" && id == 0 {
			c.invalid()
			return
		}
		c.exec(`INSERT INTO bot_messages(chat,payload) SELECT telegram_id,$1::jsonb FROM users JOIN bot_accounts ON user_id=id WHERE NOT is_banned AND ($2::bigint=0 OR telegram_id=$2)`, delivery{Text: "📢 پیام مدیریت\n" + op.Value}, id)
	default:
		c.invalid()
		return
	}
	if c.webActor != uuid.Nil {
		c.exec("INSERT INTO bot_audit(web_actor,action) VALUES($1,$2)", c.webActor, op.Kind+":"+op.Target)
		return
	}
	c.exec("INSERT INTO bot_audit(actor,action) VALUES($1,$2)", c.id, op.Kind+":"+op.Target)
	c.say("✅ عملیات انجام شد.", adminHome)
}
