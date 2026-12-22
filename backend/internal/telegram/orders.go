package telegram

import (
	"fmt"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
)

func price(rate, traffic, discount int64) int64 { return (rate*traffic*(100-discount) + 99) / 100 }
func label(days, traffic int64) string {
	return fa(fmt.Sprintf("%d روز • %d گیگابایت", days, traffic))
}
func (c *chat) plans(target string) {
	title := "خرید اشتراک"
	if target != "" {
		var name string
		if !c.one("SELECT name FROM subscriptions WHERE id=$1 AND user_id=$2 AND status IN ('active','limited','expired')", parse(target), c.uid)(&name) {
			c.invalid()
			return
		}
		title = "تمدید " + name
	}
	bs := []button{}
	for _, d := range []int{30, 60, 90} {
		bs = append(bs, btn(fa(d/30)+" ماهه", fmt.Sprintf("month:%d:%s", d, target)))
	}
	bs = append(bs, btn("طرح‌های ویژه", "month:0:"+target))
	if c.custom {
		bs = append(bs, btn("⚙️ اشتراک دلخواه", "custom:"+target))
	}
	c.say(title+"\nهر گیگابایت "+money(c.rate)+"\nمدت اشتراک را انتخاب کنید.", append(bs, home)...)
}
func (c *chat) options(days int64, target string) {
	rows, err := c.tx.Query(c.ctx, `SELECT id,duration_days,data_limit_bytes/$1::bigint FROM plans WHERE bot_visible AND is_active
 AND (duration_days=$2 OR ($2=0 AND duration_days NOT IN (30,60,90))) ORDER BY duration_days,data_limit_bytes LIMIT 90`, gb, days)
	if err != nil {
		c.err = err
		return
	}
	var buttons []button
	for rows.Next() {
		var id uuid.UUID
		var d, g int64
		if c.err = rows.Scan(&id, &d, &g); c.err != nil {
			rows.Close()
			return
		}
		buttons = append(buttons, btn(label(d, g)+" • "+money(price(c.rate, g, c.discount)), "plan:"+compact(id)+":"+target))
	}
	c.err = rows.Err()
	title := "حجم کل را انتخاب کنید."
	if len(buttons) == 0 {
		title = "در حال حاضر طرحی موجود نیست."
	}
	c.say(title, append(buttons, btn("🔙 بازگشت", "buy:"+target), home)...)
}
func (c *chat) quote(plan, target uuid.UUID, days, g int64) {
	var pid, rid *uuid.UUID
	if plan != uuid.Nil {
		pid = &plan
		if !c.one("SELECT duration_days,data_limit_bytes/$2::bigint FROM plans WHERE id=$1 AND bot_visible AND is_active", plan, gb)(&days, &g) {
			c.invalid()
			return
		}
	} else if !c.custom {
		c.invalid()
		return
	}
	if (c.isTestMode() && !c.testers[c.id]) || days < 1 || days > 90 || g < 1 || g > 300 {
		c.invalid()
		return
	}
	title := "خرید اشتراک"
	if target != uuid.Nil {
		rid = &target
		var name string
		if !c.one("SELECT name FROM subscriptions WHERE id=$1 AND user_id=$2 AND status IN ('active','limited','expired')", target, c.uid)(&name) {
			c.invalid()
			return
		}
		title = "تمدید " + name
	}
	if c.base == "" {
		c.say("آدرس پنل اشتراک هنوز تنظیم نشده است.", home)
		return
	}
	var card, order int64
	var num, holder string
	hasCard := c.one(`UPDATE bot_cards SET last_used=now() WHERE id=(SELECT id FROM bot_cards WHERE enabled ORDER BY last_used NULLS FIRST,id LIMIT 1 FOR UPDATE) RETURNING id,number,holder`)(&card, &num, &holder)
	amount := price(c.rate, g, c.discount)
	if !hasCard && (c.isTestMode() || c.wallet < amount) {
		c.say("کارت فعالی وجود ندارد. با پشتیبانی تماس بگیرید.", home)
		return
	}
	var cardArg any
	if hasCard {
		cardArg = card
	}
	method := "card"
	if c.isTestMode() {
		method = "test"
	}
	c.one(`INSERT INTO bot_orders(buyer,plan,renewal,days,gb,rate,discount,discount_version,amount,card,card_number,card_holder,status,payment_method)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'pending',$13) RETURNING id`, c.uid, pid, rid, days, g, c.rate, c.discount, c.version, amount, cardArg, num, holder, method)(&order)
	if c.isTestMode() {
		c.say(fmt.Sprintf("🧪 آزمایشی • پول واقعی واریز نکنید.\n%s • سفارش %s\n%s\nتخفیف: %s٪\nمبلغ: %s\nاعتبار قیمت: ۳۰ دقیقه\nشماره کارت آزمایشی:\n%s\nبه نام: %s", title, fa(order), label(days, g), fa(c.discount), money(amount), num, holder), btn("✅ پرداخت کردم (آزمایشی)", fmt.Sprint("pay:", order)), btn("❌ لغو سفارش", fmt.Sprint("cancel:", order)), home)
		return
	}
	var bs []button
	if c.wallet >= amount {
		bs = append(bs, btn("💰 پرداخت آنی از کیف پول ("+money(c.wallet)+")", fmt.Sprint("wpay:", order)))
	}
	var text string
	if hasCard {
		formattedCard := num[0:4] + "-" + num[4:8] + "-" + num[8:12] + "-" + num[12:16]
		text = fmt.Sprintf("🧾 %s • سفارش #%s\n%s\nتخفیف: %s٪\nمبلغ قابل پرداخت: %s\nاعتبار قیمت: ۳۰ دقیقه\n\n💳 شماره کارت:\n%s\nبه نام: %s\n\nپس از واریز، دکمه «ارسال رسید پرداخت» را بزنید.", title, fa(order), label(days, g), fa(c.discount), money(amount), formattedCard, holder)
		bs = append(bs, btn("📤 ارسال رسید پرداخت", fmt.Sprint("receipt:", order)))
	} else {
		text = fmt.Sprintf("🧾 %s • سفارش #%s\n%s\nتخفیف: %s٪\nمبلغ قابل پرداخت: %s\nاعتبار قیمت: ۳۰ دقیقه", title, fa(order), label(days, g), fa(c.discount), money(amount))
	}
	bs = append(bs, btn("❌ لغو سفارش", fmt.Sprint("cancel:", order)), home)
	c.say(text, bs...)
}

func (c *chat) askReceipt(id int64) {
	if c.isTestMode() {
		c.invalid()
		return
	}
	var valid bool
	if !c.one(`SELECT status='pending' AND NOT cancelled AND created_at>now()-interval '30 minutes' FROM bot_orders WHERE id=$1 AND buyer=$2`, id, c.uid)(&valid) || !valid {
		c.say("این سفارش دیگر معتبر نیست. لطفاً دوباره ثبت کنید.", btn("🛒 خرید اشتراک", "buy"), home)
		return
	}
	c.ask(fmt.Sprint("submit:", id), "📤 لطفاً عکس فیش واریزی یا شماره پیگیری / ۴ رقم آخر کارت را در همین گفتگو ارسال کنید.", btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
}

func (c *chat) submitReceipt(id int64) {
	if c.photoFileID == "" && c.input == "" {
		c.ask(fmt.Sprint("submit:", id), "لطفاً عکس رسید یا متن شماره پیگیری را ارسال کنید.", btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
		return
	}
	var days, g, amount, discount, version int64
	var plan, renew *uuid.UUID
	var valid bool
	var cardInfo string
	if !c.one(`SELECT o.days,o.gb,o.amount,o.discount,o.discount_version,o.plan,o.renewal,
 o.status='pending' AND NOT o.cancelled AND o.created_at>now()-interval '30 minutes'
 AND EXISTS(SELECT FROM bot_cards WHERE id=o.card AND enabled)
 AND (o.plan IS NULL OR EXISTS(SELECT FROM plans WHERE id=o.plan AND bot_visible AND is_active AND duration_days=o.days AND data_limit_bytes=o.gb*1073741824::bigint)),
 coalesce(NULLIF(o.card_holder,'')||' ('||right(NULLIF(o.card_number,''),4)||')', (SELECT holder||' ('||right(number,4)||')' FROM bot_cards WHERE id=o.card), '')
 FROM bot_orders o WHERE o.id=$1 AND o.buyer=$2 FOR UPDATE`, id, c.uid)(&days, &g, &amount, &discount, &version, &plan, &renew, &valid, &cardInfo) {
		c.invalid()
		return
	}
	if !valid || version != c.version || discount != c.discount || (plan == nil && !c.custom) || c.base == "" {
		c.say("سفارش دیگر معتبر نیست. لطفاً دوباره انتخاب کنید.", btn("🛒 خرید اشتراک", "buy"), home)
		return
	}
	receiptText := c.input
	if len([]rune(receiptText)) > 500 {
		receiptText = string([]rune(receiptText)[:500])
	}
	c.exec(`UPDATE bot_orders SET status='submitted', receipt_file_id=$1, receipt_text=$2, submitted_at=now() WHERE id=$3`, c.photoFileID, receiptText, id)
	c.say(fmt.Sprintf("✅ رسید سفارش #%s ثبت شد و برای بررسی به مدیریت ارسال گردید.\nپس از تأیید، اشتراک شما به صورت خودکار فعال و ارسال می‌شود.", fa(id)), home)

	// Notify owner and all bot admins
	typ := "خرید جدید"
	if renew != nil {
		typ = "تمدید اشتراک"
	}
	var buyerName, buyerUser string
	c.one("SELECT display_name, coalesce(telegram_username,'') FROM users WHERE id=$1", c.uid)(&buyerName, &buyerUser)
	userLine := fmt.Sprintf("%s (%d)", buyerName, c.id)
	if buyerUser != "" {
		userLine += " @" + buyerUser
	}
	caption := fmt.Sprintf("📥 رسید پرداخت جدید • سفارش #%s\nنوع: %s\nکاربر: %s\nپلن: %s\nمبلغ: %s\nکارت: %s", fa(id), typ, userLine, label(days, g), money(amount), cardInfo)
	if receiptText != "" {
		caption += "\nتوضیح کاربر: " + receiptText
	}
	adminButtons := []button{
		btn("✅ تأیید و فعال‌سازی", fmt.Sprint("aapprove:", id)),
		btn("❌ رد سفارش", fmt.Sprint("areject:", id)),
	}
	var admins []int64
	if c.owner > 0 {
		admins = append(admins, c.owner)
	}
	rows, err := c.tx.Query(c.ctx, "SELECT telegram_id FROM bot_admins WHERE telegram_id<>$1", c.owner)
	if err == nil {
		for rows.Next() {
			var aid int64
			if rows.Scan(&aid) == nil && aid > 0 {
				admins = append(admins, aid)
			}
		}
		rows.Close()
	}
	for _, aid := range admins {
		if c.photoFileID != "" {
			c.queue(aid, delivery{PhotoFileID: c.photoFileID, Caption: caption, Buttons: adminButtons})
		} else {
			c.queue(aid, delivery{Text: caption, Buttons: adminButtons})
		}
	}
}

func (c *chat) walletPay(id int64) {
	if c.isTestMode() {
		c.invalid()
		return
	}
	var amount, discount, version int64
	var plan *uuid.UUID
	var valid bool
	if !c.one(`SELECT amount,discount,discount_version,plan,
 status='pending' AND NOT cancelled AND created_at>now()-interval '30 minutes'
 AND (plan IS NULL OR EXISTS(SELECT FROM plans WHERE id=o.plan AND bot_visible AND is_active AND duration_days=o.days AND data_limit_bytes=o.gb*1073741824::bigint))
 FROM bot_orders o WHERE id=$1 AND buyer=$2 FOR UPDATE`, id, c.uid)(&amount, &discount, &version, &plan, &valid) {
		c.invalid()
		return
	}
	if !valid || version != c.version || discount != c.discount || (plan == nil && !c.custom) || c.base == "" {
		c.say("سفارش دیگر معتبر نیست. دوباره انتخاب کنید.", home)
		return
	}
	var bal int64
	if !c.one("SELECT wallet_balance FROM users WHERE id=$1 FOR UPDATE", c.uid)(&bal) || bal < amount {
		c.say("موجودی کیف پول کافی نیست.", home)
		return
	}
	c.exec("UPDATE users SET wallet_balance=wallet_balance-$1, updated_at=now() WHERE id=$2", amount, c.uid)
	subID, ok := c.fulfillOrder(id, "wallet", nil, nil)
	if !ok {
		return
	}
	c.say("✅ پرداخت از کیف پول با موفقیت انجام شد. اشتراک شما فعال است.")
	c.subscription(subID, "sub")
}

func (c *chat) confirm(id int64) {
	if !c.isTestMode() || !c.testers[c.id] {
		c.invalid()
		return
	}
	var discount, version int64
	var plan, result *uuid.UUID
	var valid bool
	if !c.one(`SELECT discount,discount_version,plan,result,
 NOT cancelled AND created_at>now()-interval '30 minutes'
 AND EXISTS(SELECT FROM bot_cards WHERE id=o.card AND enabled)
 AND (plan IS NULL OR EXISTS(SELECT FROM plans WHERE id=o.plan AND bot_visible AND is_active AND duration_days=o.days AND data_limit_bytes=o.gb*1073741824::bigint))
 FROM bot_orders o WHERE id=$1 AND buyer=$2 FOR UPDATE`, id, c.uid)(&discount, &version, &plan, &result, &valid) {
		c.invalid()
		return
	}
	if result != nil {
		c.subscription(*result, "sub")
		return
	}
	if !valid || version != c.version || discount != c.discount || plan == nil && !c.custom || c.base == "" {
		c.say("سفارش دیگر معتبر نیست. دوباره انتخاب کنید.", home)
		return
	}
	subID, ok := c.fulfillOrder(id, "test", nil, nil)
	if !ok {
		return
	}
	c.say("✅ سفارش آزمایشی ثبت شد. همگام‌سازی سرورها در صف است.")
	c.subscription(subID, "sub")
}

// fulfillOrder atomically creates/extends the subscription for an order, records transaction,
// grants referral rewards on first approved order, and queues node sync.
func (c *chat) fulfillOrder(id int64, method string, reviewerTG *int64, reviewerWeb *uuid.UUID) (uuid.UUID, bool) {
	var buyer uuid.UUID
	var buyerTG int64
	var days, g, amount int64
	var plan, renew, result *uuid.UUID
	var status string
	if !c.one(`SELECT o.buyer, u.telegram_id, o.days, o.gb, o.amount, o.plan, o.renewal, o.result, o.status
 FROM bot_orders o JOIN users u ON u.id=o.buyer WHERE o.id=$1 FOR UPDATE OF o`, id)(&buyer, &buyerTG, &days, &g, &amount, &plan, &renew, &result, &status) {
		c.invalid()
		return uuid.Nil, false
	}
	if result != nil || status == "approved" {
		if result != nil {
			return *result, true
		}
		return uuid.Nil, false
	}
	var pending int64
	var inviter *uuid.UUID
	var first bool
	c.one(`SELECT pending_gb, inviter, NOT EXISTS(SELECT FROM bot_orders WHERE buyer=$1 AND (status='approved' OR test_confirmed_at IS NOT NULL))
 FROM bot_accounts WHERE user_id=$1 FOR UPDATE`, buyer)(&pending, &inviter, &first)
	if c.err != nil {
		return uuid.Nil, false
	}
	var sub models.Subscription
	activate := true
	typ := "purchase"
	if renew != nil {
		typ = "renewal"
		var name string
		if !c.one(`SELECT name, status<>'active' FROM subscriptions WHERE id=$1 AND user_id=$2 AND status IN ('active','limited','expired') FOR UPDATE`, renew, buyer)(&name, &activate) {
			c.invalid()
			return uuid.Nil, false
		}
		sub, c.err = services.ExtendSubscription(c.ctx, c.tx, *renew, int(days), (g+pending)*gb)
	} else {
		expiry := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		sub, c.err = services.CreateSubscription(c.ctx, c.tx, models.Subscription{
			UserID:            buyer,
			PlanID:            plan,
			Name:              label(days, g) + " #" + fa(id),
			DataLimitBytes:    (g + pending) * gb,
			TrafficMultiplier: 1,
			MaxConnections:    2,
			ExpiresAt:         &expiry,
		})
	}
	if c.err != nil {
		return uuid.Nil, false
	}
	if method == "test" {
		c.exec("UPDATE bot_orders SET result=$1, status='approved', payment_method='test', test_confirmed_at=now(), reviewed_at=now() WHERE id=$2", sub.ID, id)
	} else {
		c.exec("UPDATE bot_orders SET result=$1, status='approved', payment_method=$2, reviewed_at=now(), reviewed_by_tg=$3, reviewed_by_web=$4 WHERE id=$5", sub.ID, method, reviewerTG, reviewerWeb, id)
	}
	note := "پرداخت کارت‌به‌کارت تأییدشده"
	ref := fmt.Sprint("card:", id)
	if method == "test" {
		note = "TEST: self-confirmed, unverified"
		ref = fmt.Sprint("test:", id)
	} else if method == "wallet" {
		note = "پرداخت از کیف پول تلگرام"
		ref = fmt.Sprint("wallet:", id)
	}
	c.exec(`INSERT INTO transactions(user_id,subscription_id,type,amount,balance_after,reference_id,note)
 SELECT id,$2,$3,$4,wallet_balance,$5,$6 FROM users WHERE id=$1`, buyer, sub.ID, typ, amount, ref, note)
	c.exec("UPDATE bot_accounts SET pending_gb=0,discount=0,discount_version=discount_version+CASE WHEN discount>0 THEN 1 ELSE 0 END WHERE user_id=$1", buyer)
	if first && c.referrals && inviter != nil {
		prevUID := c.uid
		c.uid = buyer
		c.grantReferral(*inviter)
		c.uid = prevUID
	}
	if activate {
		c.resync(sub.ID)
	}
	// If approved by admin (Telegram or Web), notify the buyer with their subscription
	if method == "card" && buyerTG > 0 {
		key := compact(sub.ID)
		bs := []button{btn("📦 مشاهده اشتراک و لینک", "sub:"+key), home}
		c.queue(buyerTG, delivery{
			Text:    fmt.Sprintf("🎉 سفارش #%s تأیید و اشتراک شما فعال شد!\n%s\n\nبرای دریافت لینک اتصال و QR Code روی دکمه زیر بزنید.", fa(id), label(days, g)),
			Buttons: bs,
		})
	}
	return sub.ID, c.err == nil
}

func (c *chat) grantReferral(inviter uuid.UUID) {
	var telegram int64
	if !c.one("SELECT telegram_id FROM users WHERE id=$1 AND NOT is_banned", inviter)(&telegram) {
		return
	}
	var rewardID int64
	if !c.one("INSERT INTO bot_rewards(recipient,friend,gb) VALUES($1,$2,$3) ON CONFLICT(friend) DO NOTHING RETURNING id", inviter, c.uid, c.reward)(&rewardID) {
		return
	}
	var id uuid.UUID
	msg := "هدیه برای اشتراک بعدی ذخیره شد."
	if c.one(`SELECT s.id FROM subscriptions s WHERE user_id=$1 AND status='active' AND data_limit_bytes>billed_used_bytes AND (expires_at IS NULL OR expires_at>now())
 ORDER BY coalesce((SELECT max(coalesce(reviewed_at,test_confirmed_at)) FROM bot_orders WHERE result=s.id),s.created_at) DESC LIMIT 1 FOR UPDATE`, inviter)(&id) {
		c.exec("UPDATE subscriptions SET data_limit_bytes=data_limit_bytes+$2,updated_at=now() WHERE id=$1", id, c.reward*gb)
		msg = "هدیه به اشتراک فعال شما اضافه شد."
	} else {
		c.exec("UPDATE bot_accounts SET pending_gb=pending_gb+$2 WHERE user_id=$1", inviter, c.reward)
	}
	c.queue(telegram, delivery{Text: "🎁 " + fa(c.reward) + " گیگابایت بابت دعوت دوستتان! " + msg})
}
func (c *chat) subscription(id uuid.UUID, action string) {
	var token, name, status string
	var limit, used int64
	var expiry *time.Time
	if !c.one("SELECT sub_token,name,status,data_limit_bytes,billed_used_bytes,expires_at FROM subscriptions WHERE id=$1 AND user_id=$2 AND status NOT IN ('disabled','revoked')", id, c.uid)(&token, &name, &status, &limit, &used, &expiry) {
		c.invalid()
		return
	}
	key := compact(id)
	url := c.base + "/sub/" + token
	end, total := "نامحدود", "نامحدود"
	if expiry != nil {
		end = date(*expiry)
		if expiry.Before(time.Now()) {
			status = "expired"
		}
	}
	if limit > 0 {
		total = fa(fmt.Sprintf("%.2f", float64(limit)/float64(gb)))
		if used >= limit {
			status = "limited"
		}
	}
	var bs []button
	if status == "active" && c.base != "" {
		if action == "qr" {
			c.queue(c.id, delivery{QR: url})
			return
		}
		if action == "url" {
			c.say("لینک خصوصی اشتراک شما\n"+url, btn("🔙 بازگشت", "sub:"+key))
			return
		}
		bs = append(bs, btn("🔗 دریافت لینک اشتراک", "url:"+key), btn("📲 دریافت کد QR", "qr:"+key), link("👤 پنل اشتراک", c.base+"/u/"+token))
	}
	title := map[string]string{"active": "فعال", "expired": "منقضی", "limited": "پایان حجم"}[status]
	c.say(fmt.Sprintf("%s\nوضعیت: %s\nمصرف: %s از %s گیگابایت\nانقضا: %s", name, title, fa(fmt.Sprintf("%.2f", float64(used)/float64(gb))), total, end), append(bs, btn("🔄 تمدید", "buy:"+key), home)...)
}
func (c *chat) history(page int64) {
	rows, err := c.tx.Query(c.ctx, `SELECT id,days,gb,amount,coalesce(reviewed_at,test_confirmed_at,created_at),renewal IS NOT NULL,payment_method FROM bot_orders WHERE buyer=$1 AND (status='approved' OR test_confirmed_at IS NOT NULL) ORDER BY id DESC LIMIT 11 OFFSET $2`, c.uid, page*10)
	if err != nil {
		c.err = err
		return
	}
	header := "💳 سوابق پرداخت"
	if c.isTestMode() {
		header = "💳 پرداخت‌های آزمایشی (تأیید کاربر، بدون بررسی بانکی)"
	}
	lines := []string{header}
	var bs []button
	for rows.Next() {
		if len(lines) > 10 {
			bs = append(bs, btn("صفحه بعد", fmt.Sprint("history:", page+1)))
			break
		}
		var id, d, g, amount int64
		var t time.Time
		var renew bool
		var method string
		if c.err = rows.Scan(&id, &d, &g, &amount, &t, &renew, &method); c.err != nil {
			rows.Close()
			return
		}
		typ := "خرید"
		if renew {
			typ = "تمدید"
		}
		lines = append(lines, fmt.Sprintf("#%s %s • %s • %s • %s", fa(id), date(t), typ, label(d, g), money(amount)))
	}
	rows.Close()
	c.err = rows.Err()
	if len(lines) == 1 {
		lines = append(lines, "هنوز پرداختی ثبت نشده است.")
	}
	c.say(strings.Join(lines, "\n"), append(bs, home)...)
}
