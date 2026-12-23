package telegram

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
func copyBtn(text, value string) button {
	return button{Text: text, CopyText: &copyText{Text: value}}
}

var home = btn("🏠 بازگشت به منوی اصلی", "home")
var adminHome = btn("👑 بازگشت به پنل مدیریت", "admin")

const (
	kbBuy      = "🟢 خرید اشتراک"
	kbSubs     = "🔵 اشتراک‌های من"
	kbRenew    = "🟣 تمدید اشتراک"
	kbGifts    = "🟡 کیف پول و هدایا"
	kbInvite   = "🟠 دعوت دوستان"
	kbHistory  = "💳 سوابق پرداخت"
	kbHelp     = "📖 راهنمای اتصال"
	kbSupport  = "💬 پشتیبانی"
	kbTrial    = "⚡ دریافت اشتراک تست رایگان"
	kbAdmin    = "👑 پنل مدیریت"
)

type trialConfig struct {
	Enabled        bool     `json:"enabled"`
	Hours          int      `json:"hours"`
	MB             int64    `json:"mb"`
	MaxConnections int      `json:"max_connections"`
	NodeIDs        []string `json:"node_ids"`
}

type chat struct {
	*bot
	ctx               context.Context
	tx                pgx.Tx
	err               error
	id                int64
	editMsgID         int64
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
	trial             trialConfig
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
func (c *chat) mainKeyboard() [][]string {
	rows := [][]string{
		{kbBuy, kbSubs},
		{kbRenew, kbGifts},
	}
	if c.referrals {
		rows = append(rows, []string{kbInvite, kbHistory})
	} else {
		rows = append(rows, []string{kbHistory})
	}
	if c.contact != "" {
		rows = append(rows, []string{kbHelp, kbSupport})
	} else {
		rows = append(rows, []string{kbHelp})
	}
	if c.trial.Enabled {
		rows = append(rows, []string{kbTrial})
	}
	if c.admin {
		rows = append(rows, []string{kbAdmin})
	}
	return rows
}
func (c *chat) sayMenu(text string) {
	c.editMsgID = 0
	c.queue(c.id, delivery{Text: text, ReplyKeyboard: c.mainKeyboard()})
}
func (c *chat) say(text string, buttons ...button) {
	d := delivery{Text: text, Buttons: buttons}
	if c.editMsgID > 0 {
		d.EditMessageID = c.editMsgID
		c.editMsgID = 0
	}
	c.queue(c.id, d)
}
func (c *chat) sayRows(text string, rows ...[]button) {
	d := delivery{Text: text, ButtonRows: rows}
	if c.editMsgID > 0 {
		d.EditMessageID = c.editMsgID
		c.editMsgID = 0
	}
	c.queue(c.id, d)
}
func (c *chat) sayHTMLRows(text string, rows ...[]button) {
	d := delivery{Text: text, HTML: true, ButtonRows: rows}
	if c.editMsgID > 0 {
		d.EditMessageID = c.editMsgID
		c.editMsgID = 0
	}
	c.queue(c.id, d)
}
func (c *chat) invalid() {
	if c.webActor != uuid.Nil {
		if c.err == nil {
			c.err = ErrInvalid
		}
		return
	}
	c.say("⚠️ این گزینه دیگه معتبر نیست یا منقضی شده.\nلطفاً از منوی پایین یا دکمه زیر دوباره انتخاب کن.", home)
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
		if u.Callback.ID != "" {
			c.editMsgID = u.Callback.Message.MessageID
		}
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
		var banned bool
		c.one(`INSERT INTO users(telegram_id,telegram_username,display_name) VALUES($1,$2,$3)
 ON CONFLICT(telegram_id) DO UPDATE SET telegram_username=excluded.telegram_username, display_name=CASE WHEN excluded.display_name<>'' THEN excluded.display_name ELSE users.display_name END RETURNING id,is_banned,wallet_balance`, p.ID, p.Username, p.Name)(&c.uid, &banned, &c.wallet)
		if banned {
			c.say("حساب شما غیرفعال است.")
			return c.err
		}
		var trialRaw []byte
		c.one(`SELECT (SELECT value::text::bigint FROM system_settings WHERE key='price_per_gb_toman'),
 (SELECT value::text::bigint FROM system_settings WHERE key='bot_reward_gb'),
 (SELECT value::text::boolean FROM system_settings WHERE key='bot_referrals'),
 (SELECT value::text::boolean FROM system_settings WHERE key='bot_custom'),
 (SELECT value#>>'{}' FROM system_settings WHERE key='bot_support'),
 COALESCE((SELECT value FROM system_settings WHERE key='bot_trial'), '{"enabled":true,"hours":24,"mb":500,"max_connections":1,"node_ids":[]}'::jsonb)`)(&c.rate, &c.reward, &c.referrals, &c.custom, &c.contact, &trialRaw)
		if len(trialRaw) > 0 {
			_ = json.Unmarshal(trialRaw, &c.trial)
		}
		if c.trial.Hours <= 0 {
			c.trial.Hours = 24
		}
		if c.trial.MB <= 0 {
			c.trial.MB = 500
		}
		if c.trial.MaxConnections <= 0 {
			c.trial.MaxConnections = 1
		}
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
			switch c.input {
			case "/admin", kbAdmin:
				action = "admin"
			case kbBuy:
				action = "buy"
			case kbSubs:
				action = "subs"
			case kbRenew:
				action = "renew"
			case kbGifts:
				action = "gifts"
			case kbInvite:
				action = "invite"
			case kbHistory:
				action = "history"
			case kbHelp:
				action = "help"
			case kbSupport:
				action = "support"
			case kbTrial:
				action = "trial"
			default:
				switch {
				case strings.HasPrefix(c.input, "/") || c.state == "":
					action = "home"
				default:
					action = c.state
				}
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
		c.ask("days:"+a[1], "⚙️ ساخت اشتراک دلخواه\n\nاینجا می‌تونی دقیقاً همون مدت و حجمی که نیاز داری رو انتخاب کنی.\n\n📅 قدم اول: تعداد روز اشتراک رو بین ۱ تا ۹۰ روز بنویس و بفرست (مثلاً ۳۰ یا ۴۵):", btn("🔙 بازگشت", "buy:"+a[1]))
	case "days":
		n := number(c.input)
		if n < 1 || n > 90 {
			c.ask("days:"+a[1], "❗️ عدد وارد شده معتبر نیست.\nلطفاً یک عدد صحیح بین ۱ تا ۹۰ روز وارد کن (مثلاً ۳۰):", btn("🔙 بازگشت", "buy:"+a[1]))
			return
		}
		c.ask(fmt.Sprintf("traffic:%d:%s", n, a[1]), fmt.Sprintf("✅ مدت انتخابی: %s روز\n\n📊 قدم دوم: حالا حجم کل مورد نظرت برای کل این دوره رو بین ۱ تا ۳۰۰ گیگابایت بنویس و بفرست (مثلاً ۵۰ یا ۱۰۰):", fa(n)), btn("🔙 بازگشت", "custom:"+a[1]))
	case "traffic":
		n := number(c.input)
		if n < 1 || n > 300 {
			c.ask(action, "❗️ عدد وارد شده معتبر نیست.\nلطفاً یک عدد صحیح بین ۱ تا ۳۰۰ گیگابایت وارد کن (مثلاً ۵۰):", btn("🔙 بازگشت", "custom:"+a[2]))
			return
		}
		c.quote(uuid.Nil, parse(a[2]), number(a[1]), n)
	case "wpay":
		c.walletPay(number(a[1]))
	case "topup":
		c.topupMenu()
	case "topup_amt":
		c.topupQuote(number(a[1]))
	case "topup_custom":
		c.ask("topup_in", "💳 شارژ کیف پول با مبلغ دلخواه\n\nمبلغ مورد نظرت رو به تومان بنویس و بفرست (از ۱۰٬۰۰۰ تا ۵۰٬۰۰۰٬۰۰۰ تومان، مثلاً ۲۵۰۰۰۰):", btn("🔙 بازگشت", "topup"))
	case "topup_in":
		amt := number(c.input)
		if amt < 10000 || amt > 50000000 {
			c.ask("topup_in", "❗️ مبلغ وارد شده معتبر نیست.\nلطفاً عددی بین ۱۰٬۰۰۰ تا ۵۰٬۰۰۰٬۰۰۰ تومان وارد کن (مثلاً ۳۰۰۰۰۰):", btn("🔙 بازگشت", "topup"))
			return
		}
		c.topupQuote(amt)
	case "receipt":
		c.askReceipt(number(a[1]))
	case "rcard":
		c.selectReceiptCard(number(a[1]), number(a[2]))
	case "submit":
		c.submitReceipt(number(a[1]))
	case "cancel":
		c.exec("UPDATE bot_orders SET cancelled=true, status='cancelled' WHERE id=$1 AND buyer=$2 AND status='pending'", number(a[1]), c.uid)
		c.say("🗑 سفارشت لغو شد.\nهر وقت خواستی می‌تونی دوباره از بخش خرید اشتراک، پلن دلخواهت رو انتخاب کنی.", btn("🟢 خرید اشتراک", "buy"), home)
	case "subs", "renew":
		prefix := "sub:"
		if a[0] == "renew" {
			prefix = "buy:"
		}
		page := min(number(a[1]), 100000)
		bs := c.list(`SELECT left(name,50),$2::text||translate(rtrim(encode(uuid_send(id),'base64'),'='),'+/','-_') FROM subscriptions WHERE user_id=$1 AND status NOT IN ('disabled','revoked') ORDER BY created_at DESC LIMIT 11 OFFSET $3`, c.uid, prefix, page*10)
		hasNext := len(bs) > 10
		if hasNext {
			bs = bs[:10]
		}
		if len(bs) == 0 {
			c.say("📦 هنوز هیچ اشتراکی برات ثبت نشده!\n\nخیلی راحت می‌تونی همین الان اولین اشتراک پرسرعتت رو تهیه کنی و در چند ثانیه وصل بشی 👇", btn("🟢 خرید اشتراک جدید", "buy"), home)
			return
		}
		title := "📦 لیست اشتراک‌های تو\n\nروی هر اشتراک بزنی می‌تونی وضعیت مصرف، تاریخ انقضا، لینک اتصال، کد QR و پنل اختصاصی رو ببینی:"
		if a[0] == "renew" {
			title = "🔄 تمدید اشتراک\n\nکدوم اشتراک رو می‌خوای تمدید کنی؟\nوقتی تمدید می‌کنی، زمان و حجم جدید روی همون لینک فعلیت اضافه می‌شه و اصلاً نیازی به تعویض کانفیگ نداری:"
		}
		var rows [][]button
		for _, b := range bs {
			rows = append(rows, []button{b})
		}
		var nav []button
		if page > 0 {
			nav = append(nav, btn("➡️ صفحه قبل", fmt.Sprintf("%s:%d", a[0], page-1)))
		}
		if hasNext {
			nav = append(nav, btn("⬅️ صفحه بعد", fmt.Sprintf("%s:%d", a[0], page+1)))
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
		rows = append(rows, []button{home})
		c.sayRows(title, rows...)
	case "sub", "qr", "url":
		c.subscription(parse(a[1]), a[0])
	case "history":
		c.history(min(number(a[1]), 100000))
	case "gifts":
		var pending, earned int64
		c.one("SELECT pending_gb,(SELECT coalesce(sum(gb),0) FROM bot_rewards WHERE recipient=$1) FROM bot_accounts WHERE user_id=$1", c.uid)(&pending, &earned)
		c.sayRows(fmt.Sprintf("🟡 کیف پول، هدایا و تخفیف‌های تو\n\n💰 موجودی کیف پول: %s\n(اگه موجودی کیف پولت کافی باشه، موقع خرید می‌تونی بدون کارت‌به‌کارت و به صورت آنی اشتراک بگیری!)\n\n🎁 مجموع حجم هدیه دریافتی: %s گیگابایت\n⏳ هدیه در انتظار فعال‌سازی: %s گیگابایت\n🎟 تخفیف سفارش بعدی تو: %s٪", money(c.wallet), fa(earned), fa(pending), fa(c.discount)),
			[]button{btn("➕ شارژ کیف پول", "topup"), btn("🟢 خرید اشتراک", "buy")},
			[]button{home},
		)
	case "invite":
		if !c.referrals {
			c.invalid()
			return
		}
		var invite uuid.UUID
		var total, paid int
		c.one(`SELECT invite,(SELECT count(*) FROM bot_accounts WHERE inviter=$1),(SELECT count(*) FROM bot_rewards WHERE recipient=$1 AND friend IS NOT NULL) FROM bot_accounts WHERE user_id=$1`, c.uid)(&invite, &total, &paid)
		c.say(fmt.Sprintf("🟠 دعوت از دوستان و دریافت حجم رایگان!\n\nدوستات رو با لینک اختصاصی زیر به اطلس دعوت کن؛ به محض اینکه اولین خریدشون رو انجام بدن، %s گیگابایت حجم هدیه خودکار به اشتراک فعالت اضافه می‌شه (یا برای خرید بعدیت ذخیره می‌شه) 🎉\n\n👥 تعداد دعوت‌های تو: %s نفر\n✅ خریدهای موفق: %s نفر\n\n🔗 لینک اختصاصی دعوت تو:\nhttps://t.me/%s?start=ref_%s", fa(c.reward), fa(total), fa(paid), c.username, compact(invite)), home)
	case "help":
		c.say("📖 راهنمای سریع اتصال به اطلس\n\n۱️⃣ از منوی پایین وارد «🔵 اشتراک‌های من» شو و اشتراکت رو انتخاب کن.\n۲️⃣ روی «🔗 دریافت لینک اشتراک» بزن و لینک رو کپی کن (یا «📲 کد QR» رو اسکن کن).\n۳️⃣ برنامه v2rayTun (برای اندروید، آیفون، ویندوز و مک) رو باز کن، روی علامت + بزن و لینک رو Import کن.\n۴️⃣ دکمه اتصال رو بزن و تمام! 🚀\n\n💡 نکته: از دکمه «👤 پنل اشتراک» هم می‌تونی با یک کلیک مستقیم وارد v2rayTun بشی و مصرف لحظه‌ای خودت رو ببینی.\n🔒 لینک اشتراک کاملاً شخصیه، لطفاً با کسی به اشتراک نذار.", btn("🔵 اشتراک‌های من", "subs"), home)
	case "support":
		if c.contact == "" {
			c.say("💬 در حال حاضر حساب پشتیبانی ثبت نشده است.", home)
			return
		}
		c.say("💬 پشتیبانی اطلس\n\nسوالی داری، توی اتصال مشکلی پیش اومده یا درباره سفارش و پرداختت راهنمایی می‌خوای؟\nخیلی راحت روی دکمه زیر بزن تا مستقیم به پشتیبانی پیام بدی.\n\n🆔 شناسه کاربری تو (برای پیگیری سریع‌تر بفرست): "+fmt.Sprint(c.id), link("💬 پیام به پشتیبانی (@"+c.contact+")", "https://t.me/"+c.contact), home)
	case "trial":
		c.claimTrial()
	default:
		welcome := fmt.Sprintf("سلام رفیق! به ربات رسمی اطلس خوش اومدی 👋🚀\n\nاینجا می‌تونی خیلی سریع و راحت اشتراک پرسرعت و پایدار بگیری، حجم و زمانت رو آنلاین چک کنی و با یک کلیک روی همه گوشی‌ها و سیستم‌ها وصل بشی.\n\n💰 موجودی کیف پولت: %s\n🆔 شناسه کاربری تو: %d\n\n👇 از دکمه‌های رنگی پایین صفحه هر بخشی که می‌خوای رو انتخاب کن:", money(c.wallet), c.id)
		c.sayMenu(welcome)
	}
}
