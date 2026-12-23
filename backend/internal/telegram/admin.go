package telegram

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var username = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]{3,31}$")

type change struct{ Nonce, Kind, Target, Value string }

func (c *chat) preview(kind, target, value, summary string) {
	op := change{compact(uuid.New()), kind, target, value}
	data, _ := json.Marshal(op)
	c.state = "await:" + string(data)
	c.say("تأیید عملیات؟\n"+summary, btn("✅ تأیید", "apply:"+op.Nonce), adminHome)
}
func (c *chat) manage(a []string, old string) {
	switch a[0] {
	case "admin":
		var pendingReview int64
		c.one("SELECT count(*) FROM bot_orders WHERE status='submitted'")(&pendingReview)
		reviewLabel := "📥 در انتظار تأیید"
		if pendingReview > 0 {
			reviewLabel += " (" + fa(pendingReview) + ")"
		}
		rows := [][]button{
			{btn(reviewLabel, "apending"), btn("📊 آمار و سفارش‌ها", "astats")},
			{btn("📦 مدیریت طرح‌ها", "aplans"), btn("💳 کارت‌های بانکی", "acards")},
			{btn("💰 قیمت هر گیگ: "+money(c.rate), "aask:rate"), btn("👥 کاربران و هدایا", "ausers")},
			{btn("🎁 دعوت دوستان", "arefs"), btn("📢 پیام همگانی", "aask:broadcast")},
			{btn("💬 پشتیبانی", "aask:support")},
		}
		if c.id == c.owner {
			rows[len(rows)-1] = append(rows[len(rows)-1], btn("🛡 مدیران", "aadmins"))
		}
		rows = append(rows, []button{home})
		c.sayRows("👑 پنل مدیریت ربات اطلس\n\nاز این بخش می‌تونی رسیدهای واریزی رو تأیید یا رد کنی، کارت‌ها و طرح‌ها رو مدیریت کنی و به کاربران هدیه یا پیام بفرستی:", rows...)
	case "astats":
		var users, active, orders, amount, rewards, failed, pending, review int64
		c.one(`SELECT (SELECT count(*) FROM bot_accounts),(SELECT count(*) FROM subscriptions s JOIN bot_accounts b USING(user_id) JOIN users u ON u.id=s.user_id WHERE status='active' AND NOT is_banned),
 count(*),coalesce(sum(amount),0),(SELECT count(*) FROM bot_rewards WHERE friend IS NOT NULL),
 (SELECT count(*) FROM bot_messages WHERE failed),(SELECT count(*) FROM bot_messages WHERE NOT failed),
 (SELECT count(*) FROM bot_orders WHERE status='submitted')
 FROM bot_orders WHERE status='approved' OR test_confirmed_at IS NOT NULL`)(&users, &active, &orders, &amount, &rewards, &failed, &pending, &review)
		c.say(fa(fmt.Sprintf("📊 آمار کلی ربات اطلس\n\n👥 تعداد کاربران: %d نفر\n🟢 اشتراک‌های فعال: %d عدد\n⏳ در انتظار تأیید پرداخت: %d سفارش\n✅ کل فروش‌های موفق: %d سفارش\n💰 مجموع فروش کل: %s\n🎁 دعوت‌های موفق: %d مورد\n📨 پیام در صف: %d | ناموفق: %d", users, active, review, orders, money(amount), rewards, pending, failed)), btn("📥 سفارش‌های در انتظار تأیید", "apending"), btn("🧾 آخرین سفارش‌ها", "aorders"), adminHome)
	case "apending", "aorders", "ausers", "acards", "aplans", "aadmins":
		c.directory(a[0], min(number(a[1]), 100000))
	case "aapprove":
		oid := number(a[1])
		if oid <= 0 {
			c.invalid()
			return
		}
		c.preview("approve", fmt.Sprint(oid), "", "تأیید پرداخت و فعال‌سازی اشتراک برای سفارش #"+fa(oid))
	case "areject":
		oid := number(a[1])
		if oid <= 0 {
			c.invalid()
			return
		}
		c.ask("ain:reject:"+fmt.Sprint(oid), "دلیل رد سفارش #"+fa(oid)+" را وارد کنید (مثلاً: واریزی یافت نشد):", adminHome)
	case "aorder":
		var detail, st string
		oid := number(a[1])
		if c.one(`SELECT concat('#',coalesce(NULLIF(o.order_code,''),o.id::text),' • ',u.telegram_id,' (',u.display_name,')', E'\n',
 CASE WHEN o.order_kind='topup' THEN 'شارژ کیف پول' ELSE concat(o.days,' روز • ',o.gb,' گیگابایت') END,' • ',amount,' تومان',
 CASE WHEN o.receipt_text<>'' THEN E'\nرسید: '||o.receipt_text ELSE '' END,
 CASE WHEN o.reject_reason<>'' THEN E'\nدلیل رد: '||o.reject_reason ELSE '' END,
 E'\nوضعیت: ',CASE WHEN o.status='approved' OR o.test_confirmed_at IS NOT NULL THEN 'تأیید شده' WHEN o.status='submitted' THEN 'در انتظار تأیید' WHEN o.status='rejected' THEN 'رد شده' WHEN o.cancelled OR o.status='cancelled' THEN 'لغو شده' WHEN o.created_at<now()-interval '30 minutes' THEN 'منقضی' ELSE 'در انتظار پرداخت' END),
 o.status FROM bot_orders o JOIN users u ON u.id=buyer WHERE o.id=$1`, oid)(&detail, &st) {
			var bs []button
			if st == "submitted" || st == "pending" {
				bs = append(bs, btn("✅ تأیید و فعال‌سازی", fmt.Sprint("aapprove:", oid)), btn("❌ رد سفارش", fmt.Sprint("areject:", oid)))
			}
			c.say(fa(detail), append(bs, btn("🔙 بازگشت به سفارش‌ها", "aorders"), adminHome)...)
		} else {
			c.invalid()
		}
	case "arefs":
		bs := c.list(`SELECT concat(u.telegram_id,' ← ',f.telegram_id,' • ',r.gb,' گیگابایت'),'auser:'||u.telegram_id FROM bot_rewards r JOIN users u ON u.id=recipient JOIN users f ON f.id=friend ORDER BY r.id DESC LIMIT 10`)
		c.say("پاداش هر دعوت: "+fa(c.reward)+" گیگابایت\nآخرین دعوت‌های موفق", append([]button{btn("تغییر مقدار", "aask:reward"), toggle(c.referrals, "refs", ""), adminHome}, bs...)...)
	case "auser":
		c.user(a[1])
	case "aplan":
		var days, g int64
		var on bool
		if !c.one("SELECT duration_days,data_limit_bytes/$2::bigint,is_active FROM plans WHERE id=$1 AND bot_visible", parse(a[1]), gb)(&days, &g, &on) {
			c.invalid()
			return
		}
		c.say(label(days, g)+" • "+money(price(c.rate, g, 0)), btn("ویرایش", "aask:plan:"+a[1]), toggle(on, "plan", a[1]), btn("🔙 بازگشت به طرح‌ها", "aplans"), adminHome)
	case "acard":
		var num, holder string
		var on bool
		if !c.one("SELECT number,holder,enabled FROM bot_cards WHERE id=$1", number(a[1]))(&num, &holder, &on) {
			c.invalid()
			return
		}
		c.say(num+" • "+holder, btn("ویرایش", "aask:card:"+a[1]), toggle(on, "card", a[1]), btn("حذف", "achange:delete:"+a[1]), btn("🔙 بازگشت به کارت‌ها", "acards"), adminHome)
	case "agift":
		var name string
		if !c.one("SELECT name FROM subscriptions WHERE id=$1", parse(a[1]))(&name) {
			c.invalid()
			return
		}
		c.say(name, btn("حجم هدیه", "aask:gb:"+a[1]), btn("روز هدیه", "aask:days:"+a[1]), btn("🔙 بازگشت به کاربران", "ausers"), adminHome)
	case "achange":
		labels := map[string]string{
			"refs":    "دعوت دوستان",
			"custom":  "اشتراک دلخواه",
			"card":    "کارت",
			"delete":  "حذف کارت",
			"plan":    "طرح",
			"ban":     "مسدود کردن کاربر",
			"restore": "رفع مسدودی",
			"remove":  "حذف مدیر",
		}
		if labels[a[1]] == "" {
			c.invalid()
			return
		}
		c.preview(a[1], a[2], a[3], labels[a[1]]+" "+a[2]+" "+map[string]string{"true": "فعال", "false": "غیرفعال"}[a[3]])
	case "aask":
		prompts := map[string]string{
			"plan":      "مدت به روز و حجم کل به گیگابایت را با فاصله وارد کنید. نمونه: ۴۵ ۸۰",
			"card":      "شماره کارت ۱۶ رقمی و سپس نام صاحب کارت را وارد کنید.\nمثال:\n6037991234567890 علی رضایی",
			"find":      "شناسه عددی یا نام کاربری تلگرام را وارد کنید.",
			"rate":      "قیمت هر گیگابایت به تومان را وارد کنید.",
			"reward":    "پاداش دعوت به گیگابایت را وارد کنید.",
			"gb":        "حجم هدیه را به گیگابایت وارد کنید.",
			"days":      "تعداد روز هدیه را وارد کنید.",
			"discount":  "درصد تخفیف یک‌بار مصرف (۱ تا ۹۹) را وارد کنید.",
			"dm":        "متن پیام خصوصی را وارد کنید.",
			"broadcast": "متن پیام برای همه کاربران را وارد کنید.",
			"support":   "نام کاربری عمومی پشتیبانی را وارد کنید.",
			"add":       "شناسه عددی مدیر جدید را وارد کنید.",
			"wallet":    "مبلغ تغییر کیف پول به تومان را وارد کنید (مثلاً 500000 برای شارژ یا -100000 برای کسر).",
			"reject":    "دلیل رد سفارش را وارد کنید.",
		}
		if prompts[a[1]] == "" {
			c.invalid()
			return
		}
		c.ask("ain:"+a[1]+":"+a[2], prompts[a[1]], adminHome)
	case "ain":
		if c.input == "" || utf8.RuneCountInString(c.input) > 1500 {
			c.invalid()
			return
		}
		if a[1] == "find" {
			c.user(c.input)
			return
		}
		summary := c.input
		if a[2] != "" {
			summary = "مقصد: " + a[2] + "\n" + summary
		}
		if a[1] == "broadcast" {
			summary = "📢 ارسال به همه کاربران\n" + summary
		}
		if a[1] == "dm" {
			summary = "پیام خصوصی\n" + summary
		}
		if a[1] == "rate" {
			summary = "قیمت جدید هر گیگابایت به تومان\n" + summary
		}
		c.preview(a[1], a[2], c.input, summary)
	case "apply":
		var op change
		if !strings.HasPrefix(old, "await:") || json.Unmarshal([]byte(strings.TrimPrefix(old, "await:")), &op) != nil || op.Nonce != a[1] {
			c.invalid()
			return
		}
		c.apply(op)
	default:
		c.invalid()
	}
}
func toggle(on bool, kind, id string) button {
	text := "فعال کردن"
	if on {
		text = "غیرفعال کردن"
	}
	return btn(text, fmt.Sprintf("achange:%s:%s:%t", kind, id, !on))
}
func (c *chat) directory(kind string, page int64) {
	var q, title string
	var head []button
	switch kind {
	case "aplans":
		title = "طرح‌های ربات"
		q = `SELECT concat(CASE WHEN is_active THEN '🟢 ' ELSE '🔴 ' END,name),'aplan:'||translate(rtrim(encode(uuid_send(id),'base64'),'='),'+/','-_') FROM plans WHERE bot_visible ORDER BY duration_days,data_limit_bytes,id`
		head = []button{btn("افزودن طرح", "aask:plan"), toggle(c.custom, "custom", "")}
		title += " • اشتراک دلخواه"
	case "acards":
		title = "کارت‌های بانکی"
		q = `SELECT concat(CASE WHEN enabled THEN '🟢 ' ELSE '🔴 ' END,holder,' • ',right(number,4)),'acard:'||id FROM bot_cards ORDER BY id`
		head = []button{btn("افزودن کارت", "aask:card")}
	case "ausers":
		title = "کاربران"
		q = `SELECT concat(left(display_name,25),' • ',telegram_id),'auser:'||telegram_id FROM users JOIN bot_accounts ON user_id=id ORDER BY started_at DESC`
		head = []button{btn("جستجو", "aask:find")}
	case "aadmins":
		if c.id != c.owner {
			c.invalid()
			return
		}
		title = "برای حذف مدیر انتخاب کنید."
		q = "SELECT telegram_id::text,'achange:remove:'||telegram_id FROM bot_admins ORDER BY telegram_id"
		head = []button{btn("افزودن مدیر", "aask:add")}
	case "apending":
		title = "سفارش‌های در انتظار تأیید"
		q = "SELECT concat('⏳ #',coalesce(NULLIF(o.order_code,''),o.id::text),' • ',u.display_name,' • ',o.amount,' تومان'),'aorder:'||o.id FROM bot_orders o JOIN users u ON u.id=o.buyer WHERE o.status='submitted' ORDER BY o.id DESC"
	case "aorders":
		title = "سفارش‌ها"
		q = "SELECT concat('#',coalesce(NULLIF(order_code,''),id::text),' • ',amount,' تومان'),'aorder:'||id FROM bot_orders ORDER BY id DESC"
	}
	items := c.list(q+" LIMIT 16 OFFSET $1", page*15)
	hasNext := len(items) > 15
	if hasNext {
		items = items[:15]
	}
	var nav []button
	if page > 0 {
		nav = append(nav, btn("➡️ صفحه قبل", fmt.Sprint(kind, ":", page-1)))
	}
	if hasNext {
		nav = append(nav, btn("⬅️ صفحه بعد", fmt.Sprint(kind, ":", page+1)))
	}
	c.say(title, append(append(append(head, items...), nav...), adminHome)...)
}
func (c *chat) user(s string) {
	var id, wallet int64
	var ban bool
	var name string
	var user uuid.UUID
	if !c.one(`SELECT u.id,telegram_id,is_banned,display_name,wallet_balance FROM users u JOIN bot_accounts ON user_id=id WHERE telegram_id=$1 OR ($1=0 AND lower(telegram_username)=lower($2) AND $2<>'') ORDER BY started_at DESC LIMIT 1`, number(s), strings.TrimPrefix(s, "@"))(&user, &id, &ban, &name, &wallet) {
		c.invalid()
		return
	}
	key := fmt.Sprint(id)
	bs := c.list(`SELECT concat('🎁 ',left(name,40),' • ',data_limit_bytes/1073741824,' گیگابایت'),'agift:'||translate(rtrim(encode(uuid_send(id),'base64'),'='),'+/','-_') FROM subscriptions WHERE user_id=$1 ORDER BY created_at DESC LIMIT 30`, user)
	if ban {
		bs = append(bs, btn("رفع مسدودی", "achange:restore:"+key))
	} else {
		bs = append(bs, btn("مسدود کردن", "achange:ban:"+key))
	}
	c.say(fmt.Sprintf("👤 %s • %s\n💰 موجودی کیف پول: %s\n\nاز دکمه‌های زیر می‌تونی به اشتراک‌های کاربر هدیه بدی، کیف پولش رو شارژ کنی یا پیام خصوصی بفرستی:", name, key, money(wallet)), append(bs, btn("💰 تغییر کیف پول", "aask:wallet:"+key), btn("✉️ ارسال پیام خصوصی", "aask:dm:"+key), btn("🎟 تخفیف سفارش بعدی", "aask:discount:"+key), btn("🔙 بازگشت به کاربران", "ausers"), adminHome)...)
}
