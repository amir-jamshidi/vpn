package telegram

import (
	"context"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPricing(t *testing.T) {
	for i, row := range [][4]int64{{240000, 400000, 560000, 800000}, {480000, 800000, 1120000, 1600000}, {720000, 1200000, 1680000, 2400000}} {
		for j, v := range row {
			if price(8000, int64(i+1)*[]int64{30, 50, 70, 100}[j], 0) != v {
				t.Fatal(i, j)
			}
		}
	}
	if price(8000, 80, 10) != 576000 || number("۳٠۰") != 300 || money(720000) != "۷۲۰٬۰۰۰ تومان" || date(time.Date(2024, 3, 20, 12, 0, 0, 0, time.UTC)) != "۱۴۰۳/۰۱/۰۱" {
		t.Fatal("format or discount")
	}
}

func TestStore(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("REQUIRE_DB_TESTS") == "true" {
			t.Fatal("REQUIRE_DB_TESTS=true but TEST_DATABASE_URL is unset")
		}
		t.Skip("set TEST_DATABASE_URL to use a disposable PostgreSQL database")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err = root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer root.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := &database.DB{Pool: pool}
	if err = db.RunMigrations(ctx, "../../migrations"); err != nil {
		t.Fatal(err)
	}

	var sends atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sendMessage":
			if sends.Add(1) == 1 {
				w.WriteHeader(429)
				fmt.Fprint(w, `{"ok":false,"parameters":{"retry_after":1}}`)
				return
			}
		case "/sendPhoto":
			f, _, err := r.FormFile("photo")
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			if _, err = png.Decode(f); err != nil {
				t.Error(err)
			}
		default:
			t.Error(r.URL.Path)
		}
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	}))
	defer mock.Close()

	b := bot{
		owner:    1,
		username: "test",
		endpoint: mock.URL + "/",
		modeCfg:  ModeConfig{Mode: ModeLiveCard},
		vpn:      services.NewVPNService(db, nil, &config.Config{Environment: "test", PublicSubBaseURL: "https://example.org"}),
	}
	if _, err = pool.Exec(ctx, "UPDATE bot_runtime SET enabled=true, bot_mode='live_card', sales_enabled=true"); err != nil {
		t.Fatal(err)
	}

	var seq int64
	act := func(id int64, s string) delivery {
		t.Helper()
		seq++
		u := update{ID: seq}
		m := message{From: person{ID: id, Name: "test", Username: fmt.Sprint("test", id)}, Text: s}
		m.Chat.Type = "private"
		m.Chat.ID = id
		if strings.HasPrefix(s, "!") {
			u.Callback.Message = m
			u.Callback.ID = "cb"
			u.Callback.From = m.From
			u.Callback.Data = s[1:]
		} else {
			u.Message = m
		}
		if err := b.process(ctx, u); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		// Replay same update_id must be idempotent
		if err := b.process(ctx, u); err != nil {
			t.Fatal(err)
		}
		var d delivery
		if err := pool.QueryRow(ctx, "SELECT payload FROM bot_messages WHERE chat=$1 ORDER BY id DESC LIMIT 1", id).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	findButton := func(d delivery, prefix string) string {
		t.Helper()
		for _, btn := range d.Buttons {
			if strings.HasPrefix(btn.Data, prefix) {
				return "!" + btn.Data
			}
		}
		for _, row := range d.ButtonRows {
			for _, btn := range row {
				if strings.HasPrefix(btn.Data, prefix) {
					return "!" + btn.Data
				}
			}
		}
		t.Fatalf("missing button with prefix %q in %+v", prefix, d)
		return ""
	}
	admin := func(action, input string) {
		t.Helper()
		d := act(1, "!"+action)
		if input != "" {
			d = act(1, input)
		}
		if done := act(1, findButton(d, "apply:")); !strings.Contains(done.Text, "انجام شد") {
			t.Fatal(done)
		}
	}
	check := func(sql string, want int64) {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, sql).Scan(&n); err != nil || n != want {
			t.Fatalf("%s got %d want %d err %v", sql, n, want, err)
		}
	}

	// 1. Paused bot consumes updates without processing
	if _, err = pool.Exec(ctx, "UPDATE bot_runtime SET enabled=false"); err != nil {
		t.Fatal(err)
	}
	muted := update{ID: 9876543, Message: message{From: person{ID: 1}, Text: "/start"}}
	muted.Message.Chat.ID = 1
	muted.Message.Chat.Type = "private"
	if err = b.process(ctx, muted); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE bot_runtime SET enabled=true"); err != nil {
		t.Fatal(err)
	}
	if err = b.process(ctx, muted); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM bot_messages", 0)

	// 2. Real menu rows and receipt review flow
	act(1, "/start")
	admin("aask:card", "0000000000000000 تست")
	act(2, "/start")
	act(2, "!buy")
	options := act(2, "!month:90:")
	quote := act(2, findButton(options, "plan:"))
	if !strings.Contains(quote.Text, money(720000)) {
		t.Fatal(quote)
	}

	// Pressing receipt opens receipt submission (NOT instant purchase!)
	receiptAction := findButton(quote, "receipt:")
	// Another user (3) cannot touch user 2's order
	act(3, receiptAction)
	check("SELECT count(*) FROM subscriptions", 0)

	act(2, receiptAction)
	act(2, "کد پیگیری ۱۲۳۴۵۶")
	check("SELECT count(*) FROM bot_orders WHERE status='submitted'", 1)
	check("SELECT count(*) FROM subscriptions", 0)

	// Owner approves submitted order
	var oid int64
	if err = pool.QueryRow(ctx, "SELECT id FROM bot_orders LIMIT 1").Scan(&oid); err != nil {
		t.Fatal(err)
	}
	admin(fmt.Sprintf("aapprove:%d", oid), "")
	check("SELECT count(*) FROM subscriptions", 1)
	check("SELECT count(*) FROM financial_ledger WHERE entry_type='earned_revenue'", 1)

	// 3. P0-07 regression: disabling renewal target AFTER quote must NOT cost the buyer wallet balance!
	if _, err = pool.Exec(ctx, "UPDATE users SET wallet_balance=1000000 WHERE telegram_id=2"); err != nil {
		t.Fatal(err)
	}
	var subID uuid.UUID
	if err = pool.QueryRow(ctx, "SELECT id FROM subscriptions LIMIT 1").Scan(&subID); err != nil {
		t.Fatal(err)
	}
	renewOpts := act(2, "!month:30:"+compact(subID))
	renewQuote := act(2, findButton(renewOpts, "plan:"))
	wpayBtn := findButton(renewQuote, "wpay:")
	// Disable the subscription AFTER quote was issued
	if _, err = pool.Exec(ctx, "UPDATE subscriptions SET status='disabled' WHERE id=$1", subID); err != nil {
		t.Fatal(err)
	}
	act(2, wpayBtn)
	// Buyer wallet balance MUST remain 1,000,000 intact!
	check("SELECT wallet_balance FROM users WHERE telegram_id=2", 1000000)

	// 4. Support-only mode blocks purchases and trials while preserving read access
	b.modeCfg = ModeConfig{Mode: ModeSupportOnly}
	if _, err = pool.Exec(ctx, "UPDATE bot_runtime SET bot_mode='support_only', sales_enabled=false"); err != nil {
		t.Fatal(err)
	}
	blockedBuy := act(2, "!buy")
	if !strings.Contains(blockedBuy.Text, "غیرفعال") {
		t.Fatalf("expected support_only to block buy, got: %s", blockedBuy.Text)
	}
	blockedTrial := act(2, "!trial")
	if !strings.Contains(blockedTrial.Text, "غیرفعال") {
		t.Fatalf("expected support_only to block trial, got: %s", blockedTrial.Text)
	}

	// 5. Delivery retry check
	if _, err := pool.Exec(ctx, "DELETE FROM bot_messages"); err != nil {
		t.Fatal(err)
	}
	act(2, "/start")
	testCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	finished := make(chan struct{})
	go func() { defer close(finished); b.deliver(testCtx) }()
	for testCtx.Err() == nil {
		var remaining int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages").Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-finished
	if sends.Load() != 2 {
		t.Fatal("expected retry on 429", sends.Load())
	}
}
