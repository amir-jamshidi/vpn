package telegram

import (
	"crypto/rand"
	"fmt"
	"html"
	"math/big"
	"strings"
	"time"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
)

func newOrderCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return fmt.Sprintf("%06d", (time.Now().UnixNano()%900000)+100000)
	}
	return fmt.Sprintf("%06d", n.Int64()+100000)
}

type activeCard struct {
	ID     int64
	Number string
	Holder string
}

func (c *chat) loadActiveCards() []activeCard {
	rows, err := c.tx.Query(c.ctx, `SELECT id, number, holder FROM bot_cards WHERE enabled ORDER BY last_used NULLS FIRST, id LIMIT 4`)
	if err != nil {
		c.err = err
		return nil
	}
	defer rows.Close()
	var out []activeCard
	for rows.Next() {
		var card activeCard
		if c.err = rows.Scan(&card.ID, &card.Number, &card.Holder); c.err != nil {
			return nil
		}
		out = append(out, card)
	}
	c.err = rows.Err()
	return out
}

func formatCardHTML(cards []activeCard, amount int64) (string, [][]button) {
	var b strings.Builder
	var copyRows [][]button
	if len(cards) == 1 {
		card := cards[0]
		b.WriteString(fmt.Sprintf("\n\n💳 شماره کارت جهت واریز (با کلیک کپی می‌شه):\n<code>%s</code>\n👤 به نام: %s", card.Number, html.EscapeString(card.Holder)))
		copyRows = append(copyRows, []button{
			copyBtn("📋 کپی شماره کارت", card.Number),
			copyBtn("📋 کپی مبلغ", fmt.Sprint(amount)),
		})
	} else if len(cards) > 1 {
		b.WriteString("\n\n💳 شماره کارت‌های فعال (به هر کدوم راحت‌تری واریز کن — با کلیک کپی می‌شه):")
		var cardCopyBtns []button
		for i, card := range cards {
			b.WriteString(fmt.Sprintf("\n\n%s️⃣ <code>%s</code>\n👤 به نام: %s", fa(i+1), card.Number, html.EscapeString(card.Holder)))
			cardCopyBtns = append(cardCopyBtns, copyBtn(fmt.Sprintf("📋 کپی کارت %s", fa(i+1)), card.Number))
			if len(cardCopyBtns) == 2 {
				copyRows = append(copyRows, cardCopyBtns)
				cardCopyBtns = nil
			}
		}
		if len(cardCopyBtns) > 0 {
			copyRows = append(copyRows, cardCopyBtns)
		}
		copyRows = append(copyRows, []button{copyBtn("📋 کپی مبلغ ("+money(amount)+")", fmt.Sprint(amount))})
	}
	return b.String(), copyRows
}

func price(rate, traffic, discount int64) int64 { return (rate*traffic*(100-discount) + 99) / 100 }
func label(days, traffic int64) string {
	return fa(fmt.Sprintf("%d روز • %d گیگابایت", days, traffic))
}
func (c *chat) plans(target string) {
	title := "🟢 خرید اشتراک جدید"
	desc := "مدت زمان اشتراکت رو انتخاب کن تا پلن‌های پیشنهادی رو ببینی. هر پلن روی همه سرورهای فعال قابل استفاده‌ست و می‌تونی تا ۲ دستگاه همزمان وصل بشی."
	if target != "" {
		var name string
		if !c.one("SELECT name FROM subscriptions WHERE id=$1 AND user_id=$2 AND status IN ('active','limited','expired')", parse(target), c.uid)(&name) {
			c.invalid()
			return
		}
		title = "🔄 تمدید «" + name + "»"
		desc = "مدت زمان تمدید رو انتخاب کن؛ حجم و روز جدید دقیقاً روی همین اشتراک اضافه می‌شه و لینک اتصالت عوض نمی‌شه."
	}
	rows := [][]button{
		{btn("📅 ۱ ماهه", "month:30:"+target), btn("📅 ۲ ماهه", "month:60:"+target)},
		{btn("📅 ۳ ماهه", "month:90:"+target), btn("⭐ طرح‌های ویژه", "month:0:"+target)},
	}
	if c.custom {
		rows = append(rows, []button{btn("⚙️ ساخت اشتراک دلخواه (مدت و حجم آزاد)", "custom:"+target)})
	}
	if target != "" {
		rows = append(rows, []button{btn("🔙 بازگشت", "sub:"+target), home})
	} else {
		rows = append(rows, []button{home})
	}
	c.sayRows(fmt.Sprintf("%s\n\n%s\n\n💵 نرخ پایه هر گیگابایت: %s", title, desc, money(c.rate)), rows...)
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
		buttons = append(buttons, btn("💎 "+label(d, g)+" • "+money(price(c.rate, g, c.discount)), "plan:"+compact(id)+":"+target))
	}
	c.err = rows.Err()
	title := "📊 حجم کل مورد نظرت رو انتخاب کن\n\nحجم نوشته شده برای کل دوره اشتراکه و هر زمان خواستی می‌تونی تمدیدش کنی:"
	if c.discount > 0 {
		title += fmt.Sprintf("\n🎟 تخفیف %s٪ تو روی قیمت‌های زیر اعمال شده!", fa(c.discount))
	}
	if len(buttons) == 0 {
		title = "😕 الان طرح فعالی توی این دسته وجود نداره.\nمی‌تونی دسته‌های دیگه یا «اشتراک دلخواه» رو امتحان کنی."
	}
	var btnRows [][]button
	for _, b := range buttons {
		btnRows = append(btnRows, []button{b})
	}
	btnRows = append(btnRows, []button{btn("🔙 بازگشت", "buy:"+target), home})
	c.sayRows(title, btnRows...)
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
	if days < 1 || days > 90 || g < 1 || g > 300 {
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
	cards := c.loadActiveCards()
	if c.err != nil {
		return
	}
	hasCard := len(cards) > 0
	amount := price(c.rate, g, c.discount)
	if !hasCard && c.wallet < amount {
		c.say("کارت فعالی وجود ندارد. با پشتیبانی تماس بگیرید.", home)
		return
	}
	var cardArg any
	var num, holder string
	if hasCard {
		cardArg = cards[0].ID
		num = cards[0].Number
		holder = cards[0].Holder
		c.exec("UPDATE bot_cards SET last_used=now() WHERE id=$1", cards[0].ID)
	}
	var order int64
	orderCode := newOrderCode()
	c.one(`INSERT INTO bot_orders(buyer,plan,renewal,days,gb,rate,discount,discount_version,amount,card,card_number,card_holder,status,payment_method,order_kind,order_code)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'pending','card','subscription',$13) RETURNING id`, c.uid, pid, rid, days, g, c.rate, c.discount, c.version, amount, cardArg, num, holder, orderCode)(&order)
	var rows [][]button
	if c.wallet >= amount {
		rows = append(rows, []button{btn("💰 پرداخت آنی از کیف پول ("+money(c.wallet)+")", fmt.Sprint("wpay:", order))})
	}
	var text string
	if hasCard {
		cardsText, copyRows := formatCardHTML(cards, amount)
		text = fmt.Sprintf("🧾 پیش‌فاکتور %s • سفارش #%s\n\n📦 پلن انتخابی: %s\n🎟 تخفیف اعمال‌شده: %s٪\n💰 مبلغ قابل پرداخت (با کلیک کپی می‌شه): <code>%d</code> تومان (%s)\n⏳ اعتبار این فاکتور: ۳۰ دقیقه%s\n\n📌 راهنمای پرداخت:\nمبلغ بالا رو به شماره کارت واریز کن، بعد روی دکمه «📤 ارسال رسید پرداخت» بزن و عکس فیش یا کد پیگیری رو بفرست تا بلافاصله بررسی و اشتراکت فعال بشه.", html.EscapeString(title), fa(orderCode), label(days, g), fa(c.discount), amount, money(amount), cardsText)
		rows = append(rows, copyRows...)
		rows = append(rows, []button{btn("📤 ارسال رسید پرداخت", fmt.Sprint("receipt:", order))})
	} else {
		text = fmt.Sprintf("🧾 پیش‌فاکتور %s • سفارش #%s\n\n📦 پلن انتخابی: %s\n🎟 تخفیف اعمال‌شده: %s٪\n💰 مبلغ قابل پرداخت: <code>%d</code> تومان (%s)\n⏳ اعتبار این فاکتور: ۳۰ دقیقه\n\nمی‌تونی با موجودی کیف پولت همین الان و به صورت آنی پرداخت کنی 👇", html.EscapeString(title), fa(orderCode), label(days, g), fa(c.discount), amount, money(amount))
	}
	backTarget := "buy:"
	if target != uuid.Nil {
		backTarget = "buy:" + compact(target)
	}
	rows = append(rows, []button{btn("🔙 بازگشت", backTarget), btn("❌ لغو سفارش", fmt.Sprint("cancel:", order))}, []button{home})
	c.sayHTMLRows(text, rows...)
}

func (c *chat) topupMenu() {
	rows := [][]button{
		{btn("💵 ۱۰۰٬۰۰۰ تومان", "topup_amt:100000"), btn("💵 ۲۰۰٬۰۰۰ تومان", "topup_amt:200000")},
		{btn("💵 ۵۰۰٬۰۰۰ تومان", "topup_amt:500000"), btn("💵 ۱٬۰۰۰٬۰۰۰ تومان", "topup_amt:1000000")},
		{btn("✏️ وارد کردن مبلغ دلخواه", "topup_custom")},
		{btn("🔙 بازگشت", "gifts"), home},
	}
	c.sayRows(fmt.Sprintf("➕ شارژ کیف پول اطلس\n\n💰 موجودی فعلی تو: %s\n\nبا شارژ کیف پول می‌تونی هر زمان خواستی بدون کارت‌به‌کارت و به صورت آنی اشتراک بخری یا تمدید کنی.\nمبلغ مورد نظرت رو انتخاب کن:", money(c.wallet)), rows...)
}

func (c *chat) topupQuote(amount int64) {
	if amount < 10000 || amount > 50000000 {
		c.invalid()
		return
	}
	cards := c.loadActiveCards()
	if c.err != nil {
		return
	}
	if len(cards) == 0 {
		c.say("در حال حاضر کارت بانکی فعالی ثبت نشده است. لطفاً با پشتیبانی تماس بگیر.", home)
		return
	}
	c.exec("UPDATE bot_cards SET last_used=now() WHERE id=$1", cards[0].ID)
	var order int64
	orderCode := newOrderCode()
	c.one(`INSERT INTO bot_orders(buyer,days,gb,rate,discount,discount_version,amount,card,card_number,card_holder,status,payment_method,order_kind,order_code)
 VALUES($1,0,0,$2,0,$3,$4,$5,$6,$7,'pending','card','topup',$8) RETURNING id`, c.uid, c.rate, c.version, amount, cards[0].ID, cards[0].Number, cards[0].Holder, orderCode)(&order)
	cardsText, copyRows := formatCardHTML(cards, amount)
	text := fmt.Sprintf("💳 پیش‌فاکتور شارژ کیف پول • سفارش #%s\n\n💰 مبلغ شارژ (با کلیک کپی می‌شه): <code>%d</code> تومان (%s)\n⏳ اعتبار این فاکتور: ۳۰ دقیقه%s\n\n📌 راهنمای پرداخت:\nمبلغ بالا رو به شماره کارت واریز کن، بعد روی دکمه «📤 ارسال رسید پرداخت» بزن و عکس فیش یا کد پیگیری رو بفرست تا به محض تأیید، موجودی کیف پولت شارژ بشه.", fa(orderCode), amount, money(amount), cardsText)
	rows := append(copyRows,
		[]button{btn("📤 ارسال رسید پرداخت", fmt.Sprint("receipt:", order))},
		[]button{btn("🔙 بازگشت", "topup"), btn("❌ لغو سفارش", fmt.Sprint("cancel:", order))},
		[]button{home},
	)
	c.sayHTMLRows(text, rows...)
}

func (c *chat) askReceipt(id int64) {
	var valid bool
	if !c.one(`SELECT status='pending' AND NOT cancelled AND created_at>now()-interval '30 minutes' FROM bot_orders WHERE id=$1 AND buyer=$2`, id, c.uid)(&valid) || !valid {
		c.say("⏳ مهلت این سفارش تموم شده یا قبلاً لغو شده.\nنگران نباش، خیلی سریع می‌تونی دوباره ثبت سفارش کنی 👇", btn("🟢 خرید اشتراک", "buy"), home)
		return
	}
	cards := c.loadActiveCards()
	if c.err != nil {
		return
	}
	if len(cards) > 1 {
		var bs []button
		for i, card := range cards {
			bs = append(bs, btn(fmt.Sprintf("💳 کارت %s • %s (*%s)", fa(i+1), card.Holder, card.Number[len(card.Number)-4:]), fmt.Sprintf("rcard:%d:%d", id, card.ID)))
		}
		bs = append(bs, btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
		c.say("💳 قبل از ارسال رسید، مشخص کن مبلغ رو به کدام شماره کارت واریز کردی:", bs...)
		return
	}
	c.ask(fmt.Sprint("submit:", id), "📤 ارسال رسید پرداخت\n\nلطفاً عکس فیش واریزی (اسکرین‌شات رسید) یا شماره پیگیری و ۴ رقم آخر کارتت رو همینجا بفرست.\nبه محض ارسال، برای بررسی به تیم ما می‌ره و خیلی زود تأیید می‌شه 🙌", btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
}

func (c *chat) selectReceiptCard(orderID, cardID int64) {
	var num, holder string
	if !c.one("SELECT number, holder FROM bot_cards WHERE id=$1 AND enabled", cardID)(&num, &holder) {
		c.invalid()
		return
	}
	c.exec("UPDATE bot_orders SET card=$1, card_number=$2, card_holder=$3 WHERE id=$4 AND buyer=$5 AND status='pending'", cardID, num, holder, orderID, c.uid)
	c.ask(fmt.Sprint("submit:", orderID), fmt.Sprintf("✅ کارت انتخابی: %s (*%s)\n\n📤 حالا عکس فیش واریزی (اسکرین‌شات رسید) یا شماره پیگیری و ۴ رقم آخر کارتت رو همینجا بفرست تا بررسی و تأیید بشه 🙌", holder, num[len(num)-4:]), btn("❌ لغو سفارش", fmt.Sprint("cancel:", orderID)))
}

func (c *chat) submitReceipt(id int64) {
	if c.photoFileID == "" && c.input == "" {
		c.ask(fmt.Sprint("submit:", id), "❗️ چیزی دریافت نشد.\nلطفاً عکس رسید واریزی یا متن شماره پیگیری رو بفرست:", btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
		return
	}
	var days, g, amount, discount, version int64
	var plan, renew *uuid.UUID
	var valid bool
	var cardInfo, orderKind, orderCode string
	if !c.one(`SELECT o.days,o.gb,o.amount,o.discount,o.discount_version,o.plan,o.renewal,o.order_kind,coalesce(NULLIF(o.order_code,''),o.id::text),
 o.status='pending' AND NOT o.cancelled AND o.created_at>now()-interval '30 minutes'
 AND EXISTS(SELECT FROM bot_cards WHERE id=o.card AND enabled)
 AND (o.order_kind='topup' OR o.plan IS NULL OR EXISTS(SELECT FROM plans WHERE id=o.plan AND bot_visible AND is_active AND duration_days=o.days AND data_limit_bytes=o.gb*1073741824::bigint)),
 coalesce(NULLIF(o.card_holder,'')||' ('||right(NULLIF(o.card_number,''),4)||')', (SELECT holder||' ('||right(number,4)||')' FROM bot_cards WHERE id=o.card), '')
 FROM bot_orders o WHERE o.id=$1 AND o.buyer=$2 FOR UPDATE`, id, c.uid)(&days, &g, &amount, &discount, &version, &plan, &renew, &orderKind, &orderCode, &valid, &cardInfo) {
		c.invalid()
		return
	}
	if !valid || (orderKind != "topup" && (version != c.version || discount != c.discount || (plan == nil && !c.custom) || c.base == "")) {
		c.say("⏳ این سفارش دیگه معتبر نیست. لطفاً دوباره ثبت سفارش کن.", btn("🟢 خرید اشتراک", "buy"), home)
		return
	}
	receiptText := c.input
	if len([]rune(receiptText)) > 500 {
		receiptText = string([]rune(receiptText)[:500])
	}
	c.exec(`UPDATE bot_orders SET status='submitted', receipt_file_id=$1, receipt_text=$2, submitted_at=now() WHERE id=$3`, c.photoFileID, receiptText, id)
	if orderKind == "topup" {
		c.say(fmt.Sprintf("✅ رسید شارژ کیف پول (سفارش #%s) با موفقیت ثبت شد!\n\nهمکارامون همین الان بررسیش می‌کنن و به محض تأیید، مبلغ %s به کیف پولت اضافه می‌شه 🙏💙", fa(orderCode), money(amount)), home)
	} else {
		c.say(fmt.Sprintf("✅ رسید سفارش #%s با موفقیت ثبت شد!\n\nهمکارامون همین الان رسیدت رو بررسی می‌کنن؛ به محض تأیید، اشتراکت به صورت خودکار فعال می‌شه و لینک اتصال + کد QR همینجا برات ارسال می‌شه.\nممنون از صبوری و اعتمادت 🙏💙", fa(orderCode)), home)
	}

	// Notify owner and all bot admins
	typ := "خرید جدید"
	planLine := label(days, g)
	if orderKind == "topup" {
		typ = "شارژ کیف پول"
		planLine = "افزایش موجودی کیف پول"
	} else if renew != nil {
		typ = "تمدید اشتراک"
	}
	var buyerName, buyerUser string
	c.one("SELECT display_name, coalesce(telegram_username,'') FROM users WHERE id=$1", c.uid)(&buyerName, &buyerUser)
	userLine := fmt.Sprintf("%s (%d)", buyerName, c.id)
	if buyerUser != "" {
		userLine += " @" + buyerUser
	}
	caption := fmt.Sprintf("📥 رسید پرداخت جدید • سفارش #%s\nنوع: %s\nکاربر: %s\nشرح: %s\nمبلغ: %s\nکارت: %s", fa(orderCode), typ, userLine, planLine, money(amount), cardInfo)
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
	c.say("🎉 پرداخت از کیف پول با موفقیت انجام شد و اشتراکت همین الان فعاله!\nاز دکمه‌های زیر لینک اتصال یا کد QR رو بردار:")
	c.subscription(subID, "sub")
}

// fulfillOrder atomically creates/extends the subscription (or credits wallet for top-up orders),
// records transaction, grants referral rewards on first approved order, and queues node sync.
func (c *chat) fulfillOrder(id int64, method string, reviewerTG *int64, reviewerWeb *uuid.UUID) (uuid.UUID, bool) {
	var buyer uuid.UUID
	var buyerTG int64
	var days, g, amount int64
	var plan, renew, result *uuid.UUID
	var status, orderKind, orderCode string
	if !c.one(`SELECT o.buyer, u.telegram_id, o.days, o.gb, o.amount, o.plan, o.renewal, o.result, o.status, o.order_kind, coalesce(NULLIF(o.order_code,''),o.id::text)
 FROM bot_orders o JOIN users u ON u.id=o.buyer WHERE o.id=$1 FOR UPDATE OF o`, id)(&buyer, &buyerTG, &days, &g, &amount, &plan, &renew, &result, &status, &orderKind, &orderCode) {
		c.invalid()
		return uuid.Nil, false
	}
	if result != nil || status == "approved" {
		if result != nil {
			return *result, true
		}
		return uuid.Nil, true
	}
	if orderKind == "topup" {
		var newBal int64
		c.one("UPDATE users SET wallet_balance=wallet_balance+$1, updated_at=now() WHERE id=$2 RETURNING wallet_balance", amount, buyer)(&newBal)
		c.exec("UPDATE bot_orders SET status='approved', payment_method='card', reviewed_at=now(), reviewed_by_tg=$1, reviewed_by_web=$2 WHERE id=$3", reviewerTG, reviewerWeb, id)
		c.exec(`INSERT INTO transactions(user_id,type,amount,balance_after,reference_id,note) VALUES($1,'deposit',$2,$3,$4,'شارژ کیف پول (کارت‌به‌کارت تأییدشده)')`, buyer, amount, newBal, fmt.Sprint("topup:", orderCode))
		if buyerTG > 0 {
			c.queue(buyerTG, delivery{
				Text:    fmt.Sprintf("🎉 شارژ کیف پولت تأیید شد! (سفارش #%s)\n\n➕ مبلغ شارژ: %s\n💰 موجودی فعلی کیف پول: %s\n\nالان می‌تونی به صورت آنی از کیف پولت اشتراک بخری یا تمدید کنی 🚀", fa(orderCode), money(amount), money(newBal)),
				Buttons: []button{btn("🟢 خرید اشتراک", "buy"), home},
			})
		}
		return uuid.Nil, c.err == nil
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
			Name:              label(days, g) + " #" + fa(orderCode),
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
		bs := []button{btn("📦 مشاهده اشتراک و دریافت لینک", "sub:"+key), home}
		c.queue(buyerTG, delivery{
			Text:    fmt.Sprintf("🎉 خبر خوب! سفارش #%s تأیید شد و اشتراکت الان فعاله 🚀\n\n📦 پلن: %s\n\nروی دکمه زیر بزن تا لینک اتصال، کد QR و پنل اختصاصی خودت رو ببینی و وصل بشی:", fa(orderCode), label(days, g)),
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
func progressBar(remainPct float64, isTime bool) string {
	if remainPct < 0 {
		remainPct = 0
	}
	if remainPct > 100 {
		remainPct = 100
	}
	filled := int((remainPct + 5) / 10)
	if filled > 10 {
		filled = 10
	}
	if filled < 0 {
		filled = 0
	}
	fillBlock := "🟩"
	if isTime {
		fillBlock = "🟦"
		if remainPct <= 20 {
			fillBlock = "🟥"
		} else if remainPct <= 40 {
			fillBlock = "🟨"
		}
	} else {
		if remainPct <= 15 {
			fillBlock = "🟥"
		} else if remainPct <= 40 {
			fillBlock = "🟨"
		}
	}
	return strings.Repeat(fillBlock, filled) + strings.Repeat("⬜", 10-filled)
}

func (c *chat) subscription(id uuid.UUID, action string) {
	var token, name, status string
	var limit, used int64
	var expiry *time.Time
	var createdAt time.Time
	if !c.one("SELECT sub_token,name,status,data_limit_bytes,billed_used_bytes,expires_at,created_at FROM subscriptions WHERE id=$1 AND user_id=$2 AND status NOT IN ('disabled','revoked')", id, c.uid)(&token, &name, &status, &limit, &used, &expiry, &createdAt) {
		c.invalid()
		return
	}
	key := compact(id)
	url := c.base + "/sub/" + token
	end := "نامحدود"
	now := time.Now()
	timeSection := "⏳ زمان باقی‌مانده: نامحدود"
	if expiry != nil {
		end = date(*expiry)
		if expiry.Before(now) {
			status = "expired"
			timeSection = fmt.Sprintf("⏳ وضعیت زمان:\n%s ۰٪\n▫️ تاریخ انقضا: %s (منقضی شده)", progressBar(0, true), end)
		} else {
			totalDur := expiry.Sub(createdAt)
			remDur := expiry.Sub(now)
			pct := 100.0
			if totalDur > 0 {
				pct = float64(remDur) * 100 / float64(totalDur)
				if pct > 100 {
					pct = 100
				}
			}
			daysLeft := int(remDur.Hours() / 24)
			hoursLeft := int(remDur.Hours()) % 24
			remTimeLabel := fmt.Sprintf("%s روز و %s ساعت", fa(daysLeft), fa(hoursLeft))
			if daysLeft == 0 {
				remTimeLabel = fmt.Sprintf("%s ساعت", fa(max(1, hoursLeft)))
			}
			timeSection = fmt.Sprintf("⏳ وضعیت زمان:\n%s %s٪\n▫️ باقی‌مانده: %s\n▫️ تاریخ انقضا: %s", progressBar(pct, true), fa(int(pct+0.5)), remTimeLabel, end)
		}
	}

	volSection := fmt.Sprintf("📊 وضعیت حجم:\n▫️ مصرف‌شده: %s گیگابایت\n▫️ حجم کل: نامحدود", fa(fmt.Sprintf("%.2f", float64(used)/float64(gb))))
	if limit > 0 {
		rem := limit - used
		if rem < 0 {
			rem = 0
		}
		if used >= limit {
			status = "limited"
		}
		remPct := float64(rem) * 100 / float64(limit)
		usedGB := fa(fmt.Sprintf("%.2f", float64(used)/float64(gb)))
		totalGB := fa(fmt.Sprintf("%.2f", float64(limit)/float64(gb)))
		remGB := fa(fmt.Sprintf("%.2f", float64(rem)/float64(gb)))
		volSection = fmt.Sprintf("📊 وضعیت حجم:\n%s %s٪\n▫️ باقی‌مانده: %s گیگابایت\n▫️ مصرف‌شده: %s از %s گیگابایت", progressBar(remPct, false), fa(int(remPct+0.5)), remGB, usedGB, totalGB)
	}

	var rows [][]button
	if status == "active" && c.base != "" {
		if action == "qr" {
			c.editMsgID = 0
			c.queue(c.id, delivery{QR: url})
			return
		}
		if action == "url" {
			c.sayRows("🔗 لینک خصوصی اشتراک تو\n\nکافیه روی لینک زیر بزنی تا کپی بشه و توی برنامه v2rayTun واردش کنی:\n\n"+url+"\n\n🔒 یادت باشه این لینک کاملاً شخصیه.",
				[]button{btn("🔙 بازگشت به اشتراک", "sub:"+key), btn("📦 لیست اشتراک‌ها", "subs")},
				[]button{home},
			)
			return
		}
		rows = append(rows,
			[]button{btn("🔗 دریافت لینک اشتراک", "url:"+key), btn("📲 دریافت کد QR", "qr:"+key)},
			[]button{link("👤 ورود به پنل اختصاصی اشتراک", c.base+"/u/"+token)},
		)
	}
	title := map[string]string{"active": "🟢 فعال", "expired": "🔴 منقضی شده", "limited": "🟠 اتمام حجم"}[status]
	rows = append(rows,
		[]button{btn("🔄 تمدید این اشتراک", "buy:"+key)},
		[]button{btn("🔙 بازگشت به اشتراک‌ها", "subs"), home},
	)

	msg := fmt.Sprintf("📦 %s\n📡 وضعیت: %s\n━━━━━━━━━━━━━━━\n%s\n━━━━━━━━━━━━━━━\n%s\n\n👇 از دکمه‌های زیر می‌تونی لینک اتصال، کد QR یا تمدید رو انجام بدی:", name, title, volSection, timeSection)
	c.sayRows(msg, rows...)
}
func (c *chat) history(page int64) {
	rows, err := c.tx.Query(c.ctx, `SELECT coalesce(NULLIF(order_code,''),id::text),days,gb,amount,coalesce(reviewed_at,test_confirmed_at,created_at),renewal IS NOT NULL,order_kind FROM bot_orders WHERE buyer=$1 AND (status='approved' OR test_confirmed_at IS NOT NULL) ORDER BY id DESC LIMIT 11 OFFSET $2`, c.uid, page*10)
	if err != nil {
		c.err = err
		return
	}
	lines := []string{"💳 سوابق پرداخت‌های موفق تو"}
	var bs []button
	for rows.Next() {
		if len(lines) > 10 {
			bs = append(bs, btn("⬅️ صفحه بعد", fmt.Sprint("history:", page+1)))
			break
		}
		var code string
		var d, g, amount int64
		var t time.Time
		var renew bool
		var kind string
		if c.err = rows.Scan(&code, &d, &g, &amount, &t, &renew, &kind); c.err != nil {
			rows.Close()
			return
		}
		if kind == "topup" {
			lines = append(lines, fmt.Sprintf("#%s %s • شارژ کیف پول • %s", fa(code), date(t), money(amount)))
		} else {
			typ := "خرید"
			if renew {
				typ = "تمدید"
			}
			lines = append(lines, fmt.Sprintf("#%s %s • %s • %s • %s", fa(code), date(t), typ, label(d, g), money(amount)))
		}
	}
	rows.Close()
	c.err = rows.Err()
	if len(lines) == 1 {
		lines = append(lines, "هنوز پرداختی ثبت نشده است.")
	}
	var nav []button
	if page > 0 {
		nav = append(nav, btn("➡️ صفحه قبل", fmt.Sprint("history:", page-1)))
	}
	if len(bs) > 0 {
		nav = append(nav, bs[0])
	}
	var btnRows [][]button
	if len(nav) > 0 {
		btnRows = append(btnRows, nav)
	}
	btnRows = append(btnRows, []button{home})
	c.sayRows(strings.Join(lines, "\n"), btnRows...)
}

func (c *chat) claimTrial() {
	if !c.trial.Enabled {
		c.say("⚡ اشتراک تست رایگان در حال حاضر غیرفعال است.\nمی‌تونی با کمترین هزینه یک اشتراک دلخواه تهیه کنی 👇", btn("🟢 خرید اشتراک", "buy"), home)
		return
	}
	if c.base == "" {
		c.say("آدرس پنل اشتراک هنوز تنظیم نشده است.", home)
		return
	}
	var claimedAt *time.Time
	if !c.one("SELECT trial_claimed_at FROM bot_accounts WHERE user_id=$1 FOR UPDATE", c.uid)(&claimedAt) {
		c.invalid()
		return
	}
	if claimedAt != nil {
		c.say("⚡ تو قبلاً از اشتراک تست رایگان استفاده کردی!\n\nهر کاربر فقط یک بار می‌تونه اشتراک تست بگیره. اگه از سرعت و کیفیتش راضی بودی، همین الان می‌تونی اشتراک اصلیت رو با هر حجم و مدتی که دوست داری تهیه کنی 👇", btn("🟢 خرید اشتراک اصلی", "buy"), btn("🔵 اشتراک‌های من", "subs"), home)
		return
	}
	var allowedNodes []uuid.UUID
	for _, raw := range c.trial.NodeIDs {
		if id, err := uuid.Parse(strings.TrimSpace(raw)); err == nil && id != uuid.Nil {
			allowedNodes = append(allowedNodes, id)
		}
	}
	expiry := time.Now().Add(time.Duration(c.trial.Hours) * time.Hour)
	limitBytes := c.trial.MB * 1024 * 1024
	sub, err := services.CreateSubscription(c.ctx, c.tx, models.Subscription{
		UserID:            c.uid,
		Name:              "⚡ اشتراک تست",
		DataLimitBytes:    limitBytes,
		TrafficMultiplier: 1,
		MaxConnections:    c.trial.MaxConnections,
		ExpiresAt:         &expiry,
		AllowedNodeIDs:    allowedNodes,
		Note:              "اشتراک تست رایگان",
	})
	if err != nil {
		c.err = err
		return
	}
	c.exec("UPDATE bot_accounts SET trial_claimed_at=now() WHERE user_id=$1", c.uid)
	c.resync(sub.ID)

	volLabel := fmt.Sprintf("%s مگابایت", fa(c.trial.MB))
	if c.trial.MB >= 1024 && c.trial.MB%1024 == 0 {
		volLabel = fmt.Sprintf("%s گیگابایت", fa(c.trial.MB/1024))
	}
	durLabel := fmt.Sprintf("%s ساعت", fa(c.trial.Hours))
	if c.trial.Hours >= 24 && c.trial.Hours%24 == 0 {
		durLabel = fmt.Sprintf("%s روز", fa(c.trial.Hours/24))
	}
	c.say(fmt.Sprintf("⚡ اشتراک تست رایگان برای تو فعال شد! 🎉\n\n⏳ مدت اعتبار: %s\n📊 حجم هدیه تست: %s\n📱 حداکثر دستگاه همزمان: %s\n\nسرعت و پایداری رو تست کن و هر زمان آماده بودی اشتراک اصلیت رو بگیر 👇", durLabel, volLabel, fa(c.trial.MaxConnections)))
	c.subscription(sub.ID, "sub")
}
