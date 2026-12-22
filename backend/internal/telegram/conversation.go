package telegram

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	ptime "github.com/yaa110/go-persian-calendar"
)

const gb int64 = 1 << 30

var tehran, _ = time.LoadLocation("Asia/Tehran")

func date(t time.Time) string { return fa(ptime.New(t.In(tehran)).Format("yyyy/MM/dd")) }
func fa(v any) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r - '0' + '۰'
		}
		return r
	}, fmt.Sprint(v))
}
func digits(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '۰' && r <= '۹':
			return r - '۰' + '0'
		case r >= '٠' && r <= '٩':
			return r - '٠' + '0'
		}
		return r
	}, s)
}
func number(s string) int64 {
	v, e := strconv.ParseInt(digits(strings.TrimSpace(s)), 10, 64)
	if e != nil || v < 0 {
		return 0
	}
	return v
}
func money(v int64) string {
	s := fmt.Sprint(v)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "٬" + s[i:]
	}
	return fa(s) + " تومان"
}
func compact(id uuid.UUID) string { return base64.RawURLEncoding.EncodeToString(id[:]) }
func parse(s string) uuid.UUID {
	raw, _ := base64.RawURLEncoding.DecodeString(s)
	id, _ := uuid.FromBytes(raw)
	return id
}
func btn(text, data string) button { return button{Text: text, Data: data} }
func link(text, url string) button { return button{Text: text, URL: url} }

var home = btn("🏠 منوی اصلی", "home")
var adminHome = btn("🔙 مدیریت", "admin")

type chat struct {
	*bot
	ctx               context.Context
	tx                pgx.Tx
	err               error
	id                int64
	uid               uuid.UUID
	admin             bool
	webActor          uuid.UUID
	state, input      string
	photoFileID       string
	wallet            int64
	rate, reward      int64
	discount          int64
	version           int64
	referrals, custom bool
	base, contact     string
}

func (c *chat) exec(q string, args ...any) {
	if c.err == nil {
		_, c.err = c.tx.Exec(c.ctx, q, args...)
	}
}
func (c *chat) one(q string, args ...any) func(...any) bool {
	return func(dest ...any) bool {
		if c.err != nil {
			return false
		}
		err := c.tx.QueryRow(c.ctx, q, args...).Scan(dest...)
		if errors.Is(err, pgx.ErrNoRows) {
			return false
		}
		c.err = err
		return err == nil
	}
}
func (c *chat) list(q string, args ...any) []button {
	if c.err != nil {
		return nil
	}
	rows, err := c.tx.Query(c.ctx, q, args...)
	if err != nil {
		c.err = err
		return nil
	}
	defer rows.Close()
	var out []button
	for rows.Next() {
		var t, d string
		if c.err = rows.Scan(&t, &d); c.err != nil {
			return nil
		}
		out = append(out, btn(fa(t), d))
	}
	c.err = rows.Err()
	return out
}
func (c *chat) queue(id int64, d delivery) {
	c.exec("INSERT INTO bot_messages(chat,payload) VALUES($1,$2)", id, d)
}
func (c *chat) say(text string, buttons ...button) {
	c.queue(c.id, delivery{Text: text, Buttons: buttons})
}
func (c *chat) invalid() {
	if c.webActor != uuid.Nil {
		if c.err == nil {
			c.err = ErrInvalid
		}
		return
	}
	c.say("گزینه معتبر نیست یا دیگر در دسترس نیست.", home)
}
func (c *chat) ask(state, prompt string, back button) { c.state = state; c.say(prompt, back, home) }
func (c *chat) resync(subscription uuid.UUID) {
	c.exec(`INSERT INTO bot_sync(node,subscription) SELECT id,$1 FROM nodes WHERE is_active AND NOT is_killed
 ON CONFLICT(node,subscription) DO UPDATE SET version=bot_sync.version+1,due=now()`, subscription)
}
func (b *bot) process(ctx context.Context, u update) error {
	m := u.Message
	p := m.From
	action := ""
	if u.Callback.ID != "" {
		m = u.Callback.Message
		p = u.Callback.From
		action = u.Callback.Data
	}
	if p.ID <= 0 || m.Chat.Type != "private" || p.ID != m.Chat.ID {
		return nil
	}
	base, _, _ := b.vpn.GetSubSettings(ctx)
	if u, err := url.Parse(base); err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		base = ""
	}
	return pgx.BeginFunc(ctx, b.vpn.DB.Pool, func(tx pgx.Tx) error {
		c := &chat{bot: b, ctx: ctx, tx: tx, id: p.ID, base: base}
		tag, err := tx.Exec(ctx, "INSERT INTO bot_updates(id) VALUES($1) ON CONFLICT DO NOTHING", u.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		// Consume updates while paused so stale confirmations are never replayed.
		var enabled bool
		if !c.one("SELECT enabled FROM bot_runtime FOR SHARE")(&enabled) || !enabled {
			return c.err
		}
		c.admin = c.id == b.owner
		if !c.admin {
			c.one("SELECT EXISTS(SELECT FROM bot_admins WHERE telegram_id=$1)", c.id)(&c.admin)
		}
		if b.isTestMode() && !c.admin && !b.testers[c.id] {
			c.say("ربات در مرحلهٔ آزمایشی است. شناسه شما: " + fmt.Sprint(c.id))
			return c.err
		}
		var banned bool
		c.one(`INSERT INTO users(telegram_id,telegram_username,display_name) VALUES($1,$2,$3)
 ON CONFLICT(telegram_id) DO UPDATE SET telegram_username=excluded.telegram_username, display_name=CASE WHEN excluded.display_name<>'' THEN excluded.display_name ELSE users.display_name END RETURNING id,is_banned,wallet_balance`, p.ID, p.Username, p.Name)(&c.uid, &banned, &c.wallet)
		if banned {
			c.say("حساب شما غیرفعال است.")
			return c.err
		}
		c.one(`SELECT (SELECT value::text::bigint FROM system_settings WHERE key='price_per_gb_toman'),
 (SELECT value::text::bigint FROM system_settings WHERE key='bot_reward_gb'),
 (SELECT value::text::boolean FROM system_settings WHERE key='bot_referrals'),
 (SELECT value::text::boolean FROM system_settings WHERE key='bot_custom'),
 (SELECT value#>>'{}' FROM system_settings WHERE key='bot_support')`)(&c.rate, &c.reward, &c.referrals, &c.custom, &c.contact)
		if c.contact == "" {
			c.contact = b.support
		}
		inviter := uuid.Nil
		c.input = strings.TrimSpace(m.Text)
		if c.input == "" && m.Caption != "" {
			c.input = strings.TrimSpace(m.Caption)
		}
		if len(m.Photo) > 0 {
			c.photoFileID = m.Photo[len(m.Photo)-1].FileID
		}
		if action == "" && c.referrals && strings.HasPrefix(c.input, "/start ref_") {
			inviter = parse(strings.TrimPrefix(c.input, "/start ref_"))
		}
		c.exec(`INSERT INTO bot_accounts(user_id,inviter) VALUES($1,(SELECT user_id FROM bot_accounts WHERE invite=$2 AND user_id<>$1)) ON CONFLICT DO NOTHING`, c.uid, inviter)
		c.one("SELECT state,discount,discount_version FROM bot_accounts WHERE user_id=$1 FOR UPDATE", c.uid)(&c.state, &c.discount, &c.version)
		if c.err != nil {
			return c.err
		}
		if u.Callback.ID == "" {
			switch {
			case c.input == "/admin":
				action = "admin"
			case strings.HasPrefix(c.input, "/") || c.state == "":
				action = "home"
			default:
				action = c.state
			}
		} else {
			c.input = ""
		}
		c.route(action)
		c.exec("UPDATE bot_accounts SET state=$1 WHERE user_id=$2", c.state, c.uid)
		return c.err
	})
}

func (c *chat) route(action string) {
	old := c.state
	c.state = ""
	parts := strings.Split(action, ":")
	a := append(parts, "", "", "", "", "")
	if strings.HasPrefix(a[0], "a") {
		if !c.admin {
			c.invalid()
			return
		}
		c.manage(a, old)
		return
	}
	switch a[0] {
	case "buy":
		c.plans(a[1])
	case "month":
		c.options(number(a[1]), a[2])
	case "plan":
		c.quote(parse(a[1]), parse(a[2]), 0, 0)
	case "custom":
		if !c.custom {
			c.invalid()
			return
		}
		c.ask("days:"+a[1], "مدت اشتراک را از ۱ تا ۹۰ روز وارد کنید.", btn("🔙 بازگشت", "buy:"+a[1]))
	case "days":
		n := number(c.input)
		if n < 1 || n > 90 {
			c.route("custom:" + a[1])
			return
		}
		c.ask(fmt.Sprintf("traffic:%d:%s", n, a[1]), "حجم کل را از ۱ تا ۳۰۰ گیگابایت وارد کنید.", btn("🔙 بازگشت", "custom:"+a[1]))
	case "traffic":
		n := number(c.input)
		if n < 1 || n > 300 {
			c.ask(action, "عدد صحیح از ۱ تا ۳۰۰ وارد کنید.", btn("🔙 بازگشت", "custom:"+a[2]))
			return
		}
		c.quote(uuid.Nil, parse(a[2]), number(a[1]), n)
	case "pay":
		c.confirm(number(a[1]))
	case "wpay":
		c.walletPay(number(a[1]))
	case "receipt":
		c.askReceipt(number(a[1]))
	case "submit":
		c.submitReceipt(number(a[1]))
	case "cancel":
		c.exec("UPDATE bot_orders SET cancelled=true, status='cancelled' WHERE id=$1 AND buyer=$2 AND status='pending' AND test_confirmed_at IS NULL", number(a[1]), c.uid)
		c.say("سفارش لغو شد. به منوی خرید برگشتید.", btn("خرید اشتراک", "buy"), home)
	case "subs", "renew":
		prefix := "sub:"
		if a[0] == "renew" {
			prefix = "buy:"
		}
		page := min(number(a[1]), 100000)
		bs := c.list(`SELECT left(name,50),$2::text||translate(rtrim(encode(uuid_send(id),'base64'),'='),'+/','-_') FROM subscriptions WHERE user_id=$1 AND status NOT IN ('disabled','revoked') ORDER BY created_at DESC LIMIT 11 OFFSET $3`, c.uid, prefix, page*10)
		if len(bs) > 10 {
			bs = append(bs[:10], btn("صفحه بعد", fmt.Sprintf("%s:%d", a[0], page+1)))
		}
		if len(bs) == 0 {
			c.say("اشتراکی پیدا نشد.", btn("خرید", "buy"), home)
			return
		}
		c.say("اشتراک مورد نظر را انتخاب کنید.", append(bs, home)...)
	case "sub", "qr", "url":
		c.subscription(parse(a[1]), a[0])
	case "history":
		c.history(min(number(a[1]), 100000))
	case "gifts":
		var pending, earned int64
		c.one("SELECT pending_gb,(SELECT coalesce(sum(gb),0) FROM bot_rewards WHERE recipient=$1) FROM bot_accounts WHERE user_id=$1", c.uid)(&pending, &earned)
		c.say(fmt.Sprintf("💰 موجودی کیف پول: %s\n🎁 مجموع هدایا: %s گیگابایت\nدر انتظار فعال‌سازی: %s گیگابایت\nتخفیف سفارش بعدی: %s٪", money(c.wallet), fa(earned), fa(pending), fa(c.discount)), home)
	case "invite":
		if !c.referrals {
			c.invalid()
			return
		}
		var invite uuid.UUID
		var total, paid int
		c.one(`SELECT invite,(SELECT count(*) FROM bot_accounts WHERE inviter=$1),(SELECT count(*) FROM bot_rewards WHERE recipient=$1 AND friend IS NOT NULL) FROM bot_accounts WHERE user_id=$1`, c.uid)(&invite, &total, &paid)
		c.say(fa(fmt.Sprintf("با اولین خرید هر دوست %d گیگابایت هدیه بگیرید.\nدعوت‌ها: %d | خرید موفق: %d\n", c.reward, total, paid))+"https://t.me/"+c.username+"?start=ref_"+compact(invite), home)
	case "help":
		c.say("لینک اشتراک را از «اشتراک‌های من» کپی و در برنامه v2rayTun وارد کنید یا کد QR را اسکن کنید. لینک و کد خود را محرمانه نگه دارید.", home)
	default:
		bs := []button{btn("🛒 خرید اشتراک", "buy"), btn("📦 اشتراک‌های من", "subs"), btn("🔄 تمدید اشتراک", "renew"), btn("💳 سوابق پرداخت", "history"), btn("💰 کیف پول و تخفیف‌ها", "gifts"), btn("📖 راهنمای اتصال", "help")}
		if c.referrals {
			bs = append(bs, btn("🎁 دعوت دوستان", "invite"))
		}
		if c.contact != "" {
			bs = append(bs, link("💬 پشتیبانی", "https://t.me/"+c.contact))
		}
		if c.admin {
			bs = append(bs, adminHome)
		}
		welcome := "به اطلس خوش آمدید 👋\n"
		if c.isTestMode() {
			welcome += "نسخه آزمایشی • پول واقعی واریز نکنید.\n"
		} else if c.wallet > 0 {
			welcome += "موجودی کیف پول: " + money(c.wallet) + "\n"
		}
		welcome += "شناسه شما: " + fmt.Sprint(c.id)
		c.say(welcome, bs...)
	}
}
