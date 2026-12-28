package telegram

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"strconv"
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

// BuildStarsPayload creates a deterministic invoice payload binding orderID and buyer UUID.
func BuildStarsPayload(orderID int64, buyer uuid.UUID) string {
	return fmt.Sprintf("atlas-xtr:%d:%s", orderID, buyer.String())
}

// ParseStarsPayload parses and validates a Stars invoice payload.
func ParseStarsPayload(payload string) (int64, uuid.UUID, bool) {
	parts := strings.Split(payload, ":")
	if len(parts) != 3 || parts[0] != "atlas-xtr" {
		return 0, uuid.Nil, false
	}
	oid, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || oid <= 0 {
		return 0, uuid.Nil, false
	}
	uid, err := uuid.Parse(parts[2])
	if err != nil || uid == uuid.Nil {
		return 0, uuid.Nil, false
	}
	return oid, uid, true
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

func (c *chat) recordLedger(userID uuid.UUID, orderID *int64, subID *uuid.UUID, entryType, currency string, amount, balanceAfter int64, idemKey string, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	raw, _ := json.Marshal(meta)
	c.exec(`
		INSERT INTO financial_ledger (user_id, order_id, subscription_id, entry_type, currency, amount, balance_after, idempotency_key, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9::jsonb)
		ON CONFLICT (idempotency_key) DO NOTHING
	`, userID, orderID, subID, entryType, currency, amount, balanceAfter, idemKey, raw)
}

func (c *chat) plans(target string) {
	title := "🟢 خرید اشتراک جدید"
	desc := "مدت زمان اشتراکت رو انتخاب کن تا پلن‌های پیشنهادی رو ببینی."
	if target != "" {
		var name string
		if !c.one("SELECT name FROM subscriptions WHERE id=$1 AND user_id=$2 AND status IN ('active','limited','expired')", parse(target), c.uid)(&name) {
			c.invalid()
			return
		}
		title = "🔄 تمدید «" + name + "»"
		desc = "مدت زمان تمدید رو انتخاب کن؛ حجم و روز جدید روی همین اشتراک اضافه می‌شه."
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
	rows, err := c.tx.Query(c.ctx, `SELECT id,duration_days,data_limit_bytes/$1::bigint,COALESCE(stars_price,0) FROM plans WHERE bot_visible AND is_active
 AND (duration_days=$2 OR ($2=0 AND duration_days NOT IN (30,60,90))) ORDER BY duration_days,data_limit_bytes LIMIT 90`, gb, days)
	if err != nil {
		c.err = err
		return
	}
	var buttons []button
	for rows.Next() {
		var id uuid.UUID
		var d, g, stars int64
		if c.err = rows.Scan(&id, &d, &g, &stars); c.err != nil {
			rows.Close()
			return
		}
		priceLabel := money(price(c.rate, g, c.discount))
		if c.mode == ModeLiveStars && stars > 0 {
			priceLabel = fmt.Sprintf("%s ⭐️", fa(stars))
		}
		buttons = append(buttons, btn("💎 "+label(d, g)+" • "+priceLabel, "plan:"+compact(id)+":"+target))
	}
	c.err = rows.Err()
	title := "📊 حجم کل مورد نظرت رو انتخاب کن:"
	if c.discount > 0 {
		title += fmt.Sprintf("\n🎟 تخفیف %s٪ روی قیمت اعمال شده!", fa(c.discount))
	}
	if len(buttons) == 0 {
		title = "😕 الان طرح فعالی توی این دسته وجود نداره."
	}
	var btnRows [][]button
	for _, b := range buttons {
		btnRows = append(btnRows, []button{b})
	}
	btnRows = append(btnRows, []button{btn("🔙 بازگشت", "buy:"+target), home})
	c.sayRows(title, btnRows...)
}

func (c *chat) insertOrderWithUniqueCode(insertSQL string, argsWithoutCode ...any) (int64, string) {
	// P0-07: Bounded order-code collision retries (up to 5 attempts).
	for attempt := 0; attempt < 5; attempt++ {
		code := newOrderCode()
		args := append(append([]any{}, argsWithoutCode...), code)
		var orderID int64
		err := c.tx.QueryRow(c.ctx, insertSQL, args...).Scan(&orderID)
		if err == nil {
			return orderID, code
		}
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate") && !strings.Contains(strings.ToLower(err.Error()), "unique") {
			c.err = err
			return 0, ""
		}
	}
	c.err = fmt.Errorf("failed generating unique order code after bounded retries")
	return 0, ""
}

func (c *chat) quote(plan, target uuid.UUID, days, g int64) {
	var pid, rid *uuid.UUID
	var starsPrice int64
	maxConn := 2
	mult := 1.0
	if plan != uuid.Nil {
		pid = &plan
		if !c.one("SELECT duration_days,data_limit_bytes/$2::bigint,COALESCE(stars_price,0),GREATEST(1,max_connections),GREATEST(0.1,traffic_multiplier) FROM plans WHERE id=$1 AND bot_visible AND is_active", plan, gb)(&days, &g, &starsPrice, &maxConn, &mult) {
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

	amount := price(c.rate, g, c.discount)
	currency := "IRT"
	payMethod := "card"
	var cards []activeCard
	hasCard := false

	if c.mode == ModeLiveStars {
		if starsPrice <= 0 {
			c.say("برای این طرح قیمت Telegram Stars تنظیم نشده است. لطفاً با پشتیبانی تماس بگیرید.", home)
			return
		}
		currency = "XTR"
		payMethod = "stars"
	} else {
		cards = c.loadActiveCards()
		if c.err != nil {
			return
		}
		hasCard = len(cards) > 0
		if !hasCard && c.wallet < amount {
			c.say("کارت فعالی وجود ندارد. با پشتیبانی تماس بگیرید.", home)
			return
		}
	}

	var cardArg any
	var num, holder string
	if hasCard {
		cardArg = cards[0].ID
		num = cards[0].Number
		holder = cards[0].Holder
		c.exec("UPDATE bot_cards SET last_used=now() WHERE id=$1", cards[0].ID)
	}

	// P0-07: Snapshot price, quota, slot count, and multiplier at purchase time.
	snapshotRaw, _ := json.Marshal(map[string]any{
		"days":            days,
		"gb":              g,
		"amount":          amount,
		"stars_amount":    starsPrice,
		"currency":        currency,
		"max_connections": maxConn,
		"multiplier":      mult,
		"bot_mode":        string(c.mode),
	})

	order, orderCode := c.insertOrderWithUniqueCode(`
		INSERT INTO bot_orders(
			buyer,plan,renewal,days,gb,rate,discount,discount_version,amount,
			card,card_number,card_holder,status,payment_method,order_kind,
			currency,stars_amount,snapshot,order_code
		)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'pending',$13,'subscription',$14,$15,$16::jsonb,$17)
		RETURNING id
	`, c.uid, pid, rid, days, g, c.rate, c.discount, c.version, amount, cardArg, num, holder, payMethod, currency, starsPrice, snapshotRaw)
	if c.err != nil || order == 0 {
		return
	}

	var rows [][]button
	var text string

	if c.mode == ModeLiveStars {
		text = fmt.Sprintf("🧾 پیش‌فاکتور %s • سفارش #%s\n\n📦 پلن انتخابی: %s\n⭐️ مبلغ قابل پرداخت: <code>%d</code> Telegram Stars\n⏳ اعتبار این فاکتور: ۳۰ دقیقه\n\nبرای پرداخت امن با Telegram Stars روی دکمه زیر بزن:", html.EscapeString(title), fa(orderCode), label(days, g), starsPrice)
		rows = append(rows, []button{btn(fmt.Sprintf("⭐️ پرداخت %s ستاره (Telegram Stars)", fa(starsPrice)), fmt.Sprint("stars_pay:", order))})
	} else {
		if c.wallet >= amount {
			rows = append(rows, []button{btn("💰 پرداخت آنی از کیف پول ("+money(c.wallet)+")", fmt.Sprint("wpay:", order))})
		}
		if hasCard {
			cardsText, copyRows := formatCardHTML(cards, amount)
			text = fmt.Sprintf("🧾 پیش‌فاکتور %s • سفارش #%s\n\n📦 پلن انتخابی: %s\n🎟 تخفیف اعمال‌شده: %s٪\n💰 مبلغ قابل پرداخت: <code>%d</code> تومان (%s)\n⏳ اعتبار این فاکتور: ۳۰ دقیقه%s\n\n📌 پس از واریز، روی «📤 ارسال رسید پرداخت» بزن و عکس فیش یا کد پیگیری را بفرست.", html.EscapeString(title), fa(orderCode), label(days, g), fa(c.discount), amount, money(amount), cardsText)
			rows = append(rows, copyRows...)
			rows = append(rows, []button{btn("📤 ارسال رسید پرداخت", fmt.Sprint("receipt:", order))})
		} else {
			text = fmt.Sprintf("🧾 پیش‌فاکتور %s • سفارش #%s\n\n📦 پلن انتخابی: %s\n🎟 تخفیف اعمال‌شده: %s٪\n💰 مبلغ قابل پرداخت: <code>%d</code> تومان (%s)\n⏳ اعتبار این فاکتور: ۳۰ دقیقه\n\nمی‌تونی با موجودی کیف پولت پرداخت کنی 👇", html.EscapeString(title), fa(orderCode), label(days, g), fa(c.discount), amount, money(amount))
		}
	}

	backTarget := "buy:"
	if target != uuid.Nil {
		backTarget = "buy:" + compact(target)
	}
	rows = append(rows, []button{btn("🔙 بازگشت", backTarget), btn("❌ لغو سفارش", fmt.Sprint("cancel:", order))}, []button{home})
	c.sayHTMLRows(text, rows...)
}

func (c *chat) sendStarsInvoice(orderID int64) {
	var days, g, starsAmount int64
	var valid bool
	var orderCode string
	if !c.one(`
		SELECT days, gb, stars_amount, coalesce(NULLIF(order_code,''), id::text),
		       status='pending' AND NOT cancelled AND created_at > now()-interval '30 minutes' AND currency='XTR' AND stars_amount > 0
		FROM bot_orders WHERE id=$1 AND buyer=$2 FOR UPDATE
	`, orderID, c.uid)(&days, &g, &starsAmount, &orderCode, &valid) || !valid {
		c.say("⏳ این فاکتور Stars دیگر معتبر نیست. لطفاً دوباره انتخاب کنید.", home)
		return
	}
	c.queueWithOpts(c.id, delivery{
		StarsInvoice: &starsInvoice{
			Title:       fmt.Sprintf("AtlasVPN #%s", orderCode),
			Description: label(days, g),
			Payload:     BuildStarsPayload(orderID, c.uid),
			Amount:      starsAmount,
		},
	}, 1, false, &c.uid)
}

func (b *bot) handlePreCheckout(ctx context.Context, pq preCheckoutQuery) {
	ans := func(ok bool, errMsg string) {
		body := map[string]any{"pre_checkout_query_id": pq.ID, "ok": ok}
		if !ok && errMsg != "" {
			body["error_message"] = errMsg
		}
		_, _, _ = b.call(ctx, "answerPreCheckoutQuery", body, nil)
	}

	mode := b.effectiveMode(ctx)
	if !mode.StarsPaymentsAllowed() {
		ans(false, "پرداخت با Stars در حال حاضر فعال نیست.")
		return
	}
	if pq.Currency != "XTR" {
		ans(false, "ارز نامعتبر است.")
		return
	}
	orderID, buyerID, ok := ParseStarsPayload(pq.InvoicePayload)
	if !ok {
		ans(false, "شناسه فاکتور نامعتبر است.")
		return
	}

	var valid bool
	err := b.vpn.DB.Pool.QueryRow(ctx, `
		SELECT o.status='pending'
		   AND NOT o.cancelled
		   AND o.created_at > NOW() - interval '30 minutes'
		   AND o.currency = 'XTR'
		   AND o.stars_amount = $3
		   AND NOT u.is_banned
		   AND u.telegram_id = $4
		   AND (o.renewal IS NULL OR EXISTS(SELECT 1 FROM subscriptions s WHERE s.id = o.renewal AND s.user_id = o.buyer AND s.status IN ('active','limited','expired')))
		FROM bot_orders o
		JOIN users u ON u.id = o.buyer
		WHERE o.id = $1 AND o.buyer = $2
	`, orderID, buyerID, pq.TotalAmount, pq.From.ID).Scan(&valid)
	if err != nil || !valid {
		ans(false, "این سفارش منقضی شده یا دیگر معتبر نیست. لطفاً مجدداً ثبت سفارش کنید.")
		return
	}
	// Never grant service from pre_checkout_query alone! Wait for successful_payment (P0-07).
	ans(true, "")
}

func (c *chat) handleSuccessfulPayment(sp *successfulPayment) {
	if sp == nil || sp.Currency != "XTR" || strings.TrimSpace(sp.TelegramPaymentChargeID) == "" {
		c.invalid()
		return
	}
	orderID, buyerID, ok := ParseStarsPayload(sp.InvoicePayload)
	if !ok || buyerID != c.uid {
		c.invalid()
		return
	}

	// Idempotent deduplication by unique telegram_payment_charge_id (P0-07).
	var existingResult *uuid.UUID
	if c.one(`SELECT result FROM bot_orders WHERE telegram_charge_id = $1`, sp.TelegramPaymentChargeID)(&existingResult) {
		if existingResult != nil {
			c.subscription(*existingResult, "sub")
		}
		return
	}

	var expectedStars int64
	var st string
	if !c.one(`SELECT stars_amount, status FROM bot_orders WHERE id=$1 AND buyer=$2 FOR UPDATE`, orderID, c.uid)(&expectedStars, &st) {
		c.invalid()
		return
	}
	if st == "approved" {
		return
	}
	if expectedStars != sp.TotalAmount {
		c.err = rollbackNoticeError{chatID: c.id, msg: delivery{Text: "❗️ مغایرت مبلغ پرداخت Stars؛ لطفاً با /paysupport تماس بگیرید.", Buttons: []button{home}}}
		return
	}

	c.exec(`UPDATE bot_orders SET telegram_charge_id=$1, provider_charge_id=$2 WHERE id=$3`, sp.TelegramPaymentChargeID, sp.ProviderPaymentChargeID, orderID)
	subID, ok := c.fulfillOrder(orderID, "stars", nil, nil)
	if !ok {
		return
	}
	c.say("🎉 پرداخت با Telegram Stars تأیید شد! سفارش شما ثبت و در صف فعال‌سازی قرار گرفت:")
	c.subscription(subID, "sub")
}

func (c *chat) topupMenu() {
	rows := [][]button{
		{btn("💵 ۱۰۰٬۰۰۰ تومان", "topup_amt:100000"), btn("💵 ۲۰۰٬۰۰۰ تومان", "topup_amt:200000")},
		{btn("💵 ۵۰۰٬۰۰۰ تومان", "topup_amt:500000"), btn("💵 ۱٬۰۰۰٬۰۰۰ تومان", "topup_amt:1000000")},
		{btn("✏️ وارد کردن مبلغ دلخواه", "topup_custom")},
		{btn("🔙 بازگشت", "gifts"), home},
	}
	c.sayRows(fmt.Sprintf("➕ شارژ کیف پول اطلس\n\n💰 موجودی فعلی تو: %s\n\nمبلغ مورد نظرت رو انتخاب کن:", money(c.wallet)), rows...)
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
	order, orderCode := c.insertOrderWithUniqueCode(`
		INSERT INTO bot_orders(buyer,days,gb,rate,discount,discount_version,amount,card,card_number,card_holder,status,payment_method,order_kind,order_code)
		VALUES($1,0,0,$2,0,$3,$4,$5,$6,$7,'pending','card','topup',$8) RETURNING id
	`, c.uid, c.rate, c.version, amount, cards[0].ID, cards[0].Number, cards[0].Holder)
	if c.err != nil || order == 0 {
		return
	}
	cardsText, copyRows := formatCardHTML(cards, amount)
	text := fmt.Sprintf("💳 پیش‌فاکتور شارژ کیف پول • سفارش #%s\n\n💰 مبلغ شارژ: <code>%d</code> تومان (%s)\n⏳ اعتبار این فاکتور: ۳۰ دقیقه%s\n\n📌 پس از واریز، روی «📤 ارسال رسید پرداخت» بزن.", fa(orderCode), amount, money(amount), cardsText)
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
		c.say("⏳ مهلت این سفارش تموم شده یا قبلاً لغو شده.", btn("🟢 خرید اشتراک", "buy"), home)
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
		c.say("💳 مشخص کن مبلغ رو به کدام شماره کارت واریز کردی:", bs...)
		return
	}
	c.ask(fmt.Sprint("submit:", id), "📤 ارسال رسید پرداخت\n\nلطفاً عکس فیش واریزی یا شماره پیگیری و ۴ رقم آخر کارتت رو همینجا بفرست:", btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
}

func (c *chat) selectReceiptCard(orderID, cardID int64) {
	var num, holder string
	if !c.one("SELECT number, holder FROM bot_cards WHERE id=$1 AND enabled", cardID)(&num, &holder) {
		c.invalid()
		return
	}
	c.exec("UPDATE bot_orders SET card=$1, card_number=$2, card_holder=$3 WHERE id=$4 AND buyer=$5 AND status='pending'", cardID, num, holder, orderID, c.uid)
	c.ask(fmt.Sprint("submit:", orderID), fmt.Sprintf("✅ کارت انتخابی: %s (*%s)\n\n📤 حالا عکس فیش واریزی یا شماره پیگیری را بفرست:", holder, num[len(num)-4:]), btn("❌ لغو سفارش", fmt.Sprint("cancel:", orderID)))
}

func (c *chat) submitReceipt(id int64) {
	if c.photoFileID == "" && c.input == "" {
		c.ask(fmt.Sprint("submit:", id), "❗️ چیزی دریافت نشد. لطفاً عکس رسید یا کد پیگیری را بفرست:", btn("❌ لغو سفارش", fmt.Sprint("cancel:", id)))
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
	// P0-07: Set 14-day retention expiry on stored receipt data.
	c.exec(`UPDATE bot_orders SET status='submitted', receipt_file_id=$1, receipt_text=$2, submitted_at=now(), receipt_expires_at=now()+interval '14 days' WHERE id=$3`, c.photoFileID, receiptText, id)
	if orderKind == "topup" {
		c.say(fmt.Sprintf("✅ رسید شارژ کیف پول (سفارش #%s) ثبت شد و پس از بررسی تأیید می‌شود.", fa(orderCode)), home)
	} else {
		c.say(fmt.Sprintf("✅ رسید سفارش #%s ثبت شد! پس از بررسی همکاران، اشتراکت فعال می‌شود.", fa(orderCode)), home)
	}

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
			c.queueWithOpts(aid, delivery{PhotoFileID: c.photoFileID, Caption: caption, Buttons: adminButtons}, 1, false, nil)
		} else {
			c.queueWithOpts(aid, delivery{Text: caption, Buttons: adminButtons}, 1, false, nil)
		}
	}
}

// walletPay validates ownership, order_kind, quote validity, amount, ban status, AND renewal target
// UNDER LOCK before any debit, and rolls back atomically on any failure (P0-07).
func (c *chat) walletPay(id int64) {
	var amount, discount, version int64
	var plan, renew *uuid.UUID
	var orderKind string
	var valid bool
	if !c.one(`SELECT o.amount,o.discount,o.discount_version,o.plan,o.renewal,o.order_kind,
 o.status='pending' AND NOT o.cancelled AND o.created_at>now()-interval '30 minutes'
 AND o.order_kind='subscription'
 AND (o.plan IS NULL OR EXISTS(SELECT FROM plans WHERE id=o.plan AND bot_visible AND is_active AND duration_days=o.days AND data_limit_bytes=o.gb*1073741824::bigint))
 FROM bot_orders o WHERE o.id=$1 AND o.buyer=$2 FOR UPDATE`, id, c.uid)(&amount, &discount, &version, &plan, &renew, &orderKind, &valid) {
		c.invalid()
		return
	}
	if !valid || orderKind != "subscription" || version != c.version || discount != c.discount || (plan == nil && !c.custom) || c.base == "" {
		c.say("سفارش دیگر معتبر نیست. دوباره انتخاب کنید.", home)
		return
	}

	// P0-07: Validate renewal target under lock BEFORE debiting wallet!
	if renew != nil {
		var targetValid bool
		if !c.one(`SELECT status IN ('active','limited','expired') FROM subscriptions WHERE id=$1 AND user_id=$2 FOR UPDATE`, *renew, c.uid)(&targetValid) || !targetValid {
			c.err = rollbackNoticeError{
				chatID: c.id,
				msg:    delivery{Text: "⚠️ اشتراک انتخاب‌شده برای تمدید دیگر فعال یا قابل تمدید نیست. هیچ مبلغی از کیف پول شما کسر نشد.", Buttons: []button{home}},
			}
			return
		}
	}

	var bal int64
	var banned bool
	if !c.one("SELECT wallet_balance, is_banned FROM users WHERE id=$1 FOR UPDATE", c.uid)(&bal, &banned) || banned || bal < amount {
		c.say("موجودی کیف پول کافی نیست.", home)
		return
	}

	newBal := bal - amount
	c.exec("UPDATE users SET wallet_balance=$1, updated_at=now() WHERE id=$2", newBal, c.uid)
	if c.err != nil {
		return
	}

	subID, ok := c.fulfillOrder(id, "wallet", nil, nil)
	if !ok {
		// P0-07: Guarantee full transaction rollback so failed fulfillment NEVER costs the buyer money!
		if c.err == nil {
			c.err = rollbackNoticeError{
				chatID: c.id,
				msg:    delivery{Text: "⚠️ تکمیل سفارش با خطا مواجه شد و هیچ مبلغی از کیف پول شما کسر نگردید. لطفاً دوباره تلاش کنید.", Buttons: []button{home}},
			}
		}
		return
	}
	c.recordLedger(c.uid, &id, &subID, "wallet_spend", "IRT", -amount, newBal, fmt.Sprintf("wallet_spend:%d", id), nil)
	c.say("🎉 پرداخت از کیف پول با موفقیت انجام شد! اشتراک شما ثبت شد:")
	c.subscription(subID, "sub")
}

// fulfillOrder atomically creates/extends the subscription (or credits wallet for top-up orders),
// records immutable ledger events, converts trial subscriptions on paid renewal, grants referral rewards
// only on the first qualifying settled subscription, and enqueues durable node sync (P0-05 & P0-07).
func (c *chat) fulfillOrder(id int64, method string, reviewerTG *int64, reviewerWeb *uuid.UUID) (uuid.UUID, bool) {
	var buyer uuid.UUID
	var buyerTG int64
	var buyerBanned bool
	var days, g, amount, starsAmount int64
	var plan, renew, result *uuid.UUID
	var status, orderKind, orderCode, currency string
	var snapRaw []byte
	if !c.one(`SELECT o.buyer, u.telegram_id, u.is_banned, o.days, o.gb, o.amount, COALESCE(o.stars_amount,0),
 o.plan, o.renewal, o.result, o.status, o.order_kind, coalesce(NULLIF(o.order_code,''),o.id::text), COALESCE(o.currency,'IRT'), COALESCE(o.snapshot,'{}'::jsonb)
 FROM bot_orders o JOIN users u ON u.id=o.buyer WHERE o.id=$1 FOR UPDATE OF o`, id)(&buyer, &buyerTG, &buyerBanned, &days, &g, &amount, &starsAmount, &plan, &renew, &result, &status, &orderKind, &orderCode, &currency, &snapRaw) {
		c.invalid()
		return uuid.Nil, false
	}
	if buyerBanned {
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
		c.exec("UPDATE bot_orders SET status='approved', payment_method='card', provisioning_status='ready', reviewed_at=now(), reviewed_by_tg=$1, reviewed_by_web=$2 WHERE id=$3", reviewerTG, reviewerWeb, id)
		c.exec(`INSERT INTO transactions(user_id,type,amount,balance_after,reference_id,note) VALUES($1,'deposit',$2,$3,$4,'شارژ کیف پول (کارت‌به‌کارت تأییدشده)')`, buyer, amount, newBal, fmt.Sprint("topup:", orderCode))
		c.recordLedger(buyer, &id, nil, "deposit", "IRT", amount, newBal, fmt.Sprintf("topup:%d", id), map[string]any{"order_code": orderCode})
		if buyerTG > 0 {
			c.queueWithOpts(buyerTG, delivery{
				Text:    fmt.Sprintf("🎉 شارژ کیف پولت تأیید شد! (سفارش #%s)\n\n➕ مبلغ شارژ: %s\n💰 موجودی فعلی: %s", fa(orderCode), money(amount), money(newBal)),
				Buttons: []button{btn("🟢 خرید اشتراک", "buy"), home},
			}, 1, false, &buyer)
		}
		return uuid.Nil, c.err == nil
	}

	var pending int64
	var inviter *uuid.UUID
	var first bool
	c.one(`SELECT pending_gb, inviter,
 NOT EXISTS(SELECT FROM bot_orders WHERE buyer=$1 AND order_kind='subscription' AND (status='approved' OR test_confirmed_at IS NOT NULL))
 FROM bot_accounts WHERE user_id=$1 FOR UPDATE`, buyer)(&pending, &inviter, &first)
	if c.err != nil {
		return uuid.Nil, false
	}

	// Read snapshotted max_connections & multiplier from quote time (P0-07)
	snap := struct {
		MaxConnections int     `json:"max_connections"`
		Multiplier     float64 `json:"multiplier"`
	}{MaxConnections: 2, Multiplier: 1.0}
	_ = json.Unmarshal(snapRaw, &snap)
	if snap.MaxConnections <= 0 {
		snap.MaxConnections = 2
	}
	if snap.Multiplier <= 0 {
		snap.Multiplier = 1.0
	}

	var sub models.Subscription
	activate := true
	typ := "purchase"
	if renew != nil {
		typ = "renewal"
		var name string
		if !c.one(`SELECT name, status<>'active' FROM subscriptions WHERE id=$1 AND user_id=$2 AND status IN ('active','limited','expired') FOR UPDATE`, renew, buyer)(&name, &activate) {
			if c.webActor != uuid.Nil {
				c.invalid()
			} else {
				c.err = rollbackNoticeError{
					chatID: c.id,
					msg:    delivery{Text: "⚠️ اشتراک مقصد برای تمدید غیرفعال یا نامعتبر است؛ تراکنش لغو شد.", Buttons: []button{home}},
				}
			}
			return uuid.Nil, false
		}
		// P0-07: Paid renewal clears trial restrictions automatically so paid users lose trial caps!
		sub, c.err = services.ExtendSubscriptionWithOptions(c.ctx, c.tx, *renew, int(days), (g+pending)*gb, true)
	} else {
		expiry := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		provState := "pending"
		if c.mode.IsSandbox() {
			provState = "ready"
		}
		sub, c.err = services.CreateSubscription(c.ctx, c.tx, models.Subscription{
			UserID:            buyer,
			PlanID:            plan,
			Name:              label(days, g) + " #" + fa(orderCode),
			DataLimitBytes:    (g + pending) * gb,
			TrafficMultiplier: snap.Multiplier,
			MaxConnections:    snap.MaxConnections,
			ExpiresAt:         &expiry,
			ProvisioningState: provState,
		})
	}
	if c.err != nil {
		return uuid.Nil, false
	}

	provOrderStatus := "pending"
	if c.mode.IsSandbox() || !activate {
		provOrderStatus = "ready"
	}
	if method == "test" {
		c.exec("UPDATE bot_orders SET result=$1, status='approved', payment_method='test', provisioning_status=$2, test_confirmed_at=now(), reviewed_at=now() WHERE id=$3", sub.ID, provOrderStatus, id)
	} else {
		c.exec("UPDATE bot_orders SET result=$1, status='approved', payment_method=$2, provisioning_status=$3, reviewed_at=now(), reviewed_by_tg=$4, reviewed_by_web=$5 WHERE id=$6", sub.ID, method, provOrderStatus, reviewerTG, reviewerWeb, id)
	}

	note := "پرداخت کارت‌به‌کارت تأییدشده"
	ref := fmt.Sprint("card:", id)
	ledgerType := "earned_revenue"
	ledgerAmount := amount
	if method == "test" || c.mode.IsSandbox() {
		note = "SANDBOX: simulated order"
		ref = fmt.Sprint("sandbox:", id)
		ledgerType = "test_grant"
	} else if method == "wallet" {
		note = "پرداخت از کیف پول تلگرام"
		ref = fmt.Sprint("wallet:", id)
	} else if method == "stars" {
		note = "پرداخت Telegram Stars (XTR)"
		ref = fmt.Sprint("stars:", id)
		ledgerType = "stars_payment"
		ledgerAmount = starsAmount
	}

	var currentBal int64
	c.one("SELECT wallet_balance FROM users WHERE id=$1", buyer)(&currentBal)
	c.exec(`INSERT INTO transactions(user_id,subscription_id,type,amount,balance_after,reference_id,note) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		buyer, sub.ID, typ, amount, currentBal, ref, note)
	c.recordLedger(buyer, &id, &sub.ID, ledgerType, currency, ledgerAmount, currentBal, fmt.Sprintf("order_settle:%d", id), map[string]any{
		"method": method,
		"kind":   typ,
	})

	c.exec("UPDATE bot_accounts SET pending_gb=0,discount=0,discount_version=discount_version+CASE WHEN discount>0 THEN 1 ELSE 0 END WHERE user_id=$1", buyer)
	if first && c.referrals && inviter != nil && !c.mode.IsSandbox() {
		prevUID := c.uid
		c.uid = buyer
		c.grantReferral(*inviter)
		c.uid = prevUID
	}
	if activate {
		c.resync(sub.ID)
	}
	if method == "card" && buyerTG > 0 {
		key := compact(sub.ID)
		bs := []button{btn("📦 مشاهده اشتراک و دریافت لینک", "sub:"+key), home}
		c.queueWithOpts(buyerTG, delivery{
			Text:    fmt.Sprintf("🎉 سفارش #%s تأیید شد!\n\n📦 پلن: %s\n\nروی دکمه زیر بزن تا وضعیت فعال‌سازی و لینک اتصال خودت رو ببینی:", fa(orderCode), label(days, g)),
			Buttons: bs,
		}, 1, false, &buyer)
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
		c.recordLedger(inviter, nil, &id, "referral_grant", "GB", c.reward, 0, fmt.Sprintf("referral:%d", rewardID), nil)
	} else {
		c.exec("UPDATE bot_accounts SET pending_gb=pending_gb+$2 WHERE user_id=$1", inviter, c.reward)
		c.recordLedger(inviter, nil, nil, "referral_grant", "GB", c.reward, 0, fmt.Sprintf("referral:%d", rewardID), nil)
	}
	c.queueWithOpts(telegram, delivery{Text: "🎁 " + fa(c.reward) + " گیگابایت بابت دعوت دوستتان! " + msg}, 4, false, &inviter)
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
	var token, name, status, provState, supportRef string
	var limit, used int64
	var expiry *time.Time
	var createdAt time.Time
	if !c.one(`SELECT sub_token,name,status,COALESCE(provisioning_state,'ready'),COALESCE(support_ref,''),data_limit_bytes,billed_used_bytes,expires_at,created_at
 FROM subscriptions WHERE id=$1 AND user_id=$2 AND status NOT IN ('disabled','revoked')`, id, c.uid)(&token, &name, &status, &provState, &supportRef, &limit, &used, &expiry, &createdAt) {
		c.invalid()
		return
	}

	// P0-06: Apply consistent freeze-aware effective expiry matching EvaluateEntitlement.
	now := time.Now()
	effectiveExpiry := expiry
	if c.timeFrozen && c.timeFrozenAt != nil && expiry != nil && status == "active" {
		pauseStart := *c.timeFrozenAt
		if createdAt.After(pauseStart) {
			pauseStart = createdAt
		}
		if now.After(pauseStart) && !expiry.Before(pauseStart) {
			shifted := expiry.Add(now.Sub(pauseStart))
			effectiveExpiry = &shifted
		}
	}

	key := compact(id)
	subURL := c.base + "/sub/" + token
	end := "نامحدود"
	timeSection := "⏳ زمان باقی‌مانده: نامحدود"
	if effectiveExpiry != nil {
		end = date(*effectiveExpiry)
		if effectiveExpiry.Before(now) {
			status = "expired"
			timeSection = fmt.Sprintf("⏳ وضعیت زمان:\n%s ۰٪\n▫️ تاریخ انقضا: %s (منقضی شده)", progressBar(0, true), end)
		} else {
			totalDur := effectiveExpiry.Sub(createdAt)
			remDur := effectiveExpiry.Sub(now)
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
			freezeSuffix := ""
			if c.timeFrozen {
				freezeSuffix = " (زمان متوقف شده ❄️)"
			}
			timeSection = fmt.Sprintf("⏳ وضعیت زمان:\n%s %s٪\n▫️ باقی‌مانده: %s%s\n▫️ تاریخ انقضا: %s", progressBar(pct, true), fa(int(pct+0.5)), remTimeLabel, freezeSuffix, end)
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
			c.queueWithOpts(c.id, delivery{QR: subURL + "?format=v2ray"}, 2, true, &c.uid)
			return
		}
		if action == "url" {
			c.queueWithOpts(c.id, delivery{
				Text: fmt.Sprintf("🔗 لینک‌های خصوصی اشتراک تو\n\n📱 V2Ray / Hiddify / v2rayN / v2rayNG / v2RayTun:\n%s?format=v2ray\n\n💻 Mihomo / FlClash / Clash Verge Rev:\n%s?format=mihomo\n\n🔒 یادت باشه این لینک‌ها کاملاً شخصی هستند و نباید با کسی به اشتراک گذاشته شوند.", subURL, subURL),
				ButtonRows: [][]button{
					{btn("🔙 بازگشت به اشتراک", "sub:"+key), btn("📦 لیست اشتراک‌ها", "subs")},
					{home},
				},
			}, 2, true, &c.uid)
			return
		}
		rows = append(rows,
			[]button{btn("🔗 دریافت لینک اشتراک", "url:"+key), btn("📲 دریافت کد QR", "qr:"+key)},
			[]button{link("👤 ورود به پنل اختصاصی اشتراک (همه سیستم‌ها)", c.base+"/u/"+token)},
		)
	}
	title := map[string]string{"active": "🟢 فعال", "expired": "🔴 منقضی شده", "limited": "🟠 اتمام حجم"}[status]
	if status == "active" && provState == "pending" {
		title = "🟡 در حال آماده‌سازی روی سرورها"
	} else if status == "active" && c.timeFrozen {
		title = "❄️ فعال (توقف زمان)"
	}
	if c.mode.SalesAllowed() {
		rows = append(rows, []button{btn("🔄 تمدید این اشتراک", "buy:"+key)})
	}
	rows = append(rows, []button{btn("🔙 بازگشت به اشتراک‌ها", "subs"), home})

	refLine := ""
	if supportRef != "" {
		refLine = fmt.Sprintf("\n🆔 کد پیگیری پشتیبانی: %s", supportRef)
	}
	msg := fmt.Sprintf("📦 %s\n📡 وضعیت: %s%s\n━━━━━━━━━━━━━━━\n%s\n━━━━━━━━━━━━━━━\n%s\n\n👇 از دکمه‌های زیر لینک اتصال، کد QR یا پنل اختصاصی را باز کن:", name, title, refLine, volSection, timeSection)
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
	if !c.trial.Enabled || !c.mode.TrialAllowed() {
		c.say("⚡ اشتراک تست رایگان در حال حاضر غیرفعال است.", home)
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
		c.say("⚡ تو قبلاً از اشتراک تست رایگان استفاده کردی!", btn("🔵 اشتراک‌های من", "subs"), home)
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
	provState := "pending"
	if c.mode.IsSandbox() {
		provState = "ready"
	}
	sub, err := services.CreateSubscription(c.ctx, c.tx, models.Subscription{
		UserID:            c.uid,
		Name:              "⚡ اشتراک تست",
		DataLimitBytes:    limitBytes,
		TrafficMultiplier: 1,
		MaxConnections:    c.trial.MaxConnections,
		ExpiresAt:         &expiry,
		AllowedNodeIDs:    allowedNodes,
		ProvisioningState: provState,
		IsTrial:           true,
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
	c.say(fmt.Sprintf("⚡ اشتراک تست رایگان برای تو ثبت شد!\n\n⏳ مدت اعتبار: %s\n📊 حجم: %s\n📱 حداکثر پروفایل: %s", durLabel, volLabel, fa(c.trial.MaxConnections)))
	c.subscription(sub.ID, "sub")
}
