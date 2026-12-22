package telegram

import (
	"encoding/json"
	"fmt"
	"strconv"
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
			c.exec("UPDATE bot_orders SET cancelled=true, status='cancelled' WHERE status='pending' AND test_confirmed_at IS NULL AND NOT cancelled")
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
	case "refs", "custom", "admin_alerts", "expiry_alerts":
		key := map[string]string{
			"refs":          "bot_referrals",
			"custom":        "bot_custom",
			"admin_alerts":  "bot_admin_alerts",
			"expiry_alerts": "bot_expiry_alerts",
		}[op.Kind]
		c.exec("INSERT INTO system_settings(key,value,updated_at) VALUES($2,to_jsonb($1::boolean),now()) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=now()", enabled, key)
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
		cardNum, holder := parseCardInput(op.Value)
		if cardNum == "" || holder == "" || utf8.RuneCountInString(holder) > 80 {
			if c.webActor != uuid.Nil {
				c.invalid()
			} else {
				c.say("❌ فرمت کارت صحیح نیست. لطفاً شماره کارت ۱۶ رقمی و نام صاحب کارت را وارد کنید.\nمثال:\n6037991234567890 علی رضایی", adminHome)
			}
			return
		}
		var exists bool
		c.one("SELECT EXISTS(SELECT FROM bot_cards WHERE number=$1 AND id<>$2)", cardNum, id)(&exists)
		if exists {
			if c.webActor != uuid.Nil {
				c.invalid()
			} else {
				c.say("❌ این شماره کارت قبلاً ثبت شده است.", adminHome)
			}
			return
		}
		if id == 0 {
			c.exec("INSERT INTO bot_cards(number,holder) VALUES($1,$2)", cardNum, holder)
		} else {
			c.exec("UPDATE bot_orders SET cancelled=true, status='cancelled' WHERE card=$1 AND status='pending'", id)
			c.exec("UPDATE bot_cards SET number=$1,holder=$2 WHERE id=$3", cardNum, holder, id)
		}
	case "discount":
		if n < 1 || n > 99 {
			c.invalid()
			return
		}
		c.exec(`UPDATE bot_accounts SET discount=$1,discount_version=discount_version+1 WHERE user_id=(SELECT id FROM users WHERE telegram_id=$2)`, n, id)
		c.queue(id, delivery{Text: fmt.Sprintf("🎟 یه هدیه ویژه برای تو!\n\nتخفیف %s٪ روی سفارش بعدی تو فعال شد 🎉\nهر وقت بخوای اشتراک جدید بخری یا تمدید کنی، این تخفیف خودکار روی فاکتورت اعمال می‌شه.", fa(n)), Buttons: []button{btn("🟢 خرید اشتراک", "buy"), home}})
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
 expires_at=CASE WHEN expires_at IS NULL OR $2::integer=0 THEN expires_at ELSE greatest(expires_at,now())+$2*interval '1 day' END,
 warned_traffic_at=CASE WHEN $1>0 THEN NULL ELSE warned_traffic_at END,
 warned_expiry_at=CASE WHEN $2>0 THEN NULL ELSE warned_expiry_at END,
 updated_at=now() WHERE id=$3`, g*gb, d, sid)
		c.exec(`UPDATE subscriptions SET status='active' WHERE id=$1 AND (expires_at IS NULL OR expires_at>now()) AND (data_limit_bytes=0 OR billed_used_bytes<data_limit_bytes)`, sid)
		c.exec("INSERT INTO bot_rewards(recipient,gb,days) VALUES($1,$2,$3)", user, g, d)
		c.queue(id, delivery{Text: fmt.Sprintf("🎁 هدیه مدیریت برای اشتراک «%s»!\n\n✨ مقدار هدیه: %s\nهمین الان روی اشتراکت اعمال شد، نوش جونت 🚀", name, label(d, g)), Buttons: []button{btn("🔵 اشتراک‌های من", "subs"), home}})
		if status != "active" {
			c.resync(sid)
		}
	case "approve":
		if id <= 0 {
			c.invalid()
			return
		}
		var st string
		if !c.one("SELECT status FROM bot_orders WHERE id=$1 FOR UPDATE", id)(&st) || (st != "submitted" && st != "pending") {
			c.invalid()
			return
		}
		var revTG *int64
		var revWeb *uuid.UUID
		if c.webActor != uuid.Nil {
			w := c.webActor
			revWeb = &w
		} else {
			t := c.id
			revTG = &t
		}
		if _, ok := c.fulfillOrder(id, "card", revTG, revWeb); !ok {
			return
		}
	case "reject":
		if id <= 0 {
			c.invalid()
			return
		}
		var st, orderCode string
		var buyerTG int64
		if !c.one("SELECT o.status, u.telegram_id, coalesce(NULLIF(o.order_code,''),o.id::text) FROM bot_orders o JOIN users u ON u.id=o.buyer WHERE o.id=$1 FOR UPDATE OF o", id)(&st, &buyerTG, &orderCode) || (st != "submitted" && st != "pending") {
			c.invalid()
			return
		}
		reason := strings.TrimSpace(op.Value)
		if reason == "" {
			reason = "پرداخت تأیید نشد"
		}
		var revTG *int64
		var revWeb *uuid.UUID
		if c.webActor != uuid.Nil {
			w := c.webActor
			revWeb = &w
		} else {
			t := c.id
			revTG = &t
		}
		c.exec("UPDATE bot_orders SET status='rejected', reject_reason=$1, reviewed_at=now(), reviewed_by_tg=$2, reviewed_by_web=$3 WHERE id=$4", reason, revTG, revWeb, id)
		if buyerTG > 0 {
			c.queue(buyerTG, delivery{
				Text:    fmt.Sprintf("❌ متأسفانه سفارش #%s تأیید نشد.\n\n📌 دلیل: %s\n\nاگه فکر می‌کنی اشتباهی شده، خیلی راحت به پشتیبانی پیام بده تا سریع برات بررسی کنیم، یا دوباره ثبت سفارش کن.", fa(orderCode), reason),
				Buttons: []button{btn("🟢 ثبت سفارش جدید", "buy"), home},
			})
		}
	case "wallet":
		delta, err := strconv.ParseInt(digits(strings.TrimSpace(op.Value)), 10, 64)
		if err != nil || delta == 0 || delta > 1000000000 || delta < -1000000000 || id <= 0 {
			c.invalid()
			return
		}
		var userID uuid.UUID
		var newBal int64
		if !c.one(`UPDATE users SET wallet_balance=greatest(0, wallet_balance+$1), updated_at=now() WHERE telegram_id=$2 RETURNING id, wallet_balance`, delta, id)(&userID, &newBal) {
			c.invalid()
			return
		}
		typ := "deposit"
		note := "شارژ کیف پول توسط مدیر"
		if delta < 0 {
			typ = "admin_adjustment"
			note = "کسر از کیف پول توسط مدیر"
		}
		c.exec(`INSERT INTO transactions(user_id,type,amount,balance_after,reference_id,note) VALUES($1,$2,$3,$4,'admin:wallet',$5)`, userID, typ, delta, newBal, note)
		if delta > 0 {
			c.queue(id, delivery{Text: fmt.Sprintf("💰 کیف پولت شارژ شد!\n\n➕ مبلغ شارژ: %s\n💳 موجودی فعلی تو: %s\n\nالان می‌تونی بدون کارت‌به‌کارت و به صورت آنی از کیف پولت اشتراک بگیری 🚀", money(delta), money(newBal)), Buttons: []button{btn("🟢 خرید اشتراک", "buy"), home}})
		} else {
			c.queue(id, delivery{Text: fmt.Sprintf("💰 تغییر موجودی کیف پول\n\n➖ مبلغ کسرشده: %s\n💳 موجودی فعلی تو: %s", money(-delta), money(newBal)), Buttons: []button{home}})
		}
	case "retry_messages":
		c.exec("UPDATE bot_messages SET failed=false, attempts=0, due=now() WHERE failed AND payload <> '{}'::jsonb")
		c.exec("DELETE FROM bot_messages WHERE failed AND payload = '{}'::jsonb")
	case "clear_failed":
		c.exec("DELETE FROM bot_messages WHERE failed")
	case "del_sub":
		sid := parse(op.Target)
		if sid == uuid.Nil {
			c.invalid()
			return
		}
		// Payments in transactions (ON DELETE SET NULL) and bot_orders (no FK) remain intact.
		c.exec("DELETE FROM subscriptions WHERE id=$1", sid)
		c.resync(uuid.Nil)
	case "trial":
		var cfg trialConfig
		if err := json.Unmarshal([]byte(op.Value), &cfg); err != nil {
			c.invalid()
			return
		}
		if cfg.Hours < 1 || cfg.Hours > 720 || cfg.MB < 50 || cfg.MB > 102400 || cfg.MaxConnections < 1 || cfg.MaxConnections > 10 {
			c.invalid()
			return
		}
		cleanNodes := []string{}
		for _, raw := range cfg.NodeIDs {
			if uid, err := uuid.Parse(strings.TrimSpace(raw)); err == nil && uid != uuid.Nil {
				cleanNodes = append(cleanNodes, uid.String())
			}
		}
		cfg.NodeIDs = cleanNodes
		raw, _ := json.Marshal(cfg)
		c.exec("INSERT INTO system_settings(key,value,updated_at) VALUES('bot_trial',$1::jsonb,now()) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=now()", raw)
	case "reset_trial":
		if id <= 0 {
			c.invalid()
			return
		}
		c.exec("UPDATE bot_accounts SET trial_claimed_at=NULL WHERE user_id=(SELECT id FROM users WHERE telegram_id=$1)", id)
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

// parseCardInput extracts a 16-digit card number (ignoring spaces, dashes, Persian/Arabic digits)
// and returns the normalized 16-digit card number and trimmed card holder name.
func parseCardInput(raw string) (string, string) {
	s := strings.TrimSpace(digits(raw))
	var num strings.Builder
	var rest strings.Builder
	collecting := true
	for _, r := range s {
		if collecting && r >= '0' && r <= '9' {
			num.WriteRune(r)
			if num.Len() == 16 {
				collecting = false
			}
			continue
		}
		if collecting && (r == ' ' || r == '-' || r == '_' || r == 'ـ' || r == '—' || r == '\t' || r == '\n' || r == '\r') {
			continue
		}
		if collecting && num.Len() > 0 {
			collecting = false
		}
		rest.WriteRune(r)
	}
	if num.Len() != 16 {
		return "", ""
	}
	holder := strings.TrimSpace(strings.TrimLeft(rest.String(), "-_ـ—:•| \t\n\r"))
	holder = strings.Join(strings.Fields(holder), " ")
	return num.String(), holder
}
