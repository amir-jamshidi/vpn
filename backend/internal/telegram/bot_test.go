package telegram

import (
	"context"
	"fmt"
	"github.com/atlasvpn/backend/internal/agentclient"
	"image/png"
	"net"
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
	b := bot{owner: 1, testers: map[int64]bool{1: true, 2: true, 3: true}, username: "test", vpn: services.NewVPNService(db, nil, &config.Config{PublicSubBaseURL: "https://example.org"})}
	var adds, sends atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/xray/users":
			adds.Add(1)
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
	b.endpoint = mock.URL + "/"
	b.vpn.Agent, err = agentclient.New(&config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var node uuid.UUID
	if err = pool.QueryRow(ctx, `INSERT INTO nodes(name,role,public_ip,agent_port,agent_token) VALUES('mock','foreign_exit','127.0.0.1',$1,'fake') RETURNING id`, mock.Listener.Addr().(*net.TCPAddr).Port).Scan(&node); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE bot_runtime SET enabled=false"); err != nil {
		t.Fatal(err)
	}
	var muted update
	muted.ID = 9876543
	muted.Message.From.ID = 1
	muted.Message.Chat.ID = 1
	muted.Message.Chat.Type = "private"
	muted.Message.Text = "/start"
	if err = b.process(ctx, muted); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE bot_runtime SET enabled=true"); err != nil {
		t.Fatal(err)
	}
	if err = b.process(ctx, muted); err != nil {
		t.Fatal(err)
	}
	var mutedCount int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages").Scan(&mutedCount); err != nil || mutedCount != 0 {
		t.Fatal("paused update processed", mutedCount, err)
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
		if err := b.process(ctx, u); err != nil {
			t.Fatal(err)
		}
		var d delivery
		if err := pool.QueryRow(ctx, "SELECT payload FROM bot_messages WHERE chat=$1 ORDER BY id DESC LIMIT 1", id).Scan(&d); err != nil {
			t.Fatal(err)
		}
		for _, btn := range d.Buttons {
			if len(btn.Data) > 64 {
				t.Fatal(btn)
			}
		}
		return d
	}
	buttonAt := func(d delivery, i int) string {
		t.Helper()
		if len(d.Buttons) <= i {
			t.Fatalf("missing button %d in %+v", i, d)
		}
		return "!" + d.Buttons[i].Data
	}
	admin := func(action, input string) {
		t.Helper()
		d := act(1, "!"+action)
		if input != "" {
			d = act(1, input)
		}
		if done := act(1, buttonAt(d, 0)); !strings.Contains(done.Text, "انجام شد") {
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
	act(1, "/start")
	act(1, "/admin")
	for _, action := range []string{"astats", "aorders", "ausers", "acards", "aplans", "aadmins", "arefs"} {
		act(1, "!"+action)
	}
	admin("aask:card", "۰۰۰۰۰۰۰۰۰۰۰۰۰۰۰۰ تست")
	admin("aask:plan", "۴۵ ۸۰")
	act(1, "!acard:1")
	check("SELECT count(*) FROM plans WHERE bot_visible", 13)
	invite := act(1, "!invite")
	act(2, "/start ref_"+strings.Split(invite.Text, "ref_")[1])
	act(2, "!buy")
	options := act(2, "!month:90:")
	quote := act(2, buttonAt(options, 0))
	if !strings.Contains(quote.Text, money(720000)) {
		t.Fatal(quote)
	}
	admin("aask:rate", "۹۰۰۰")
	pay := buttonAt(quote, 0)
	act(3, pay)
	check("SELECT count(*) FROM subscriptions", 0)
	done := act(2, pay)
	act(2, pay)
	check("SELECT count(*) FROM subscriptions", 1)
	check("SELECT amount FROM transactions", 720000)
	check("SELECT sum(pending_gb) FROM bot_accounts", 5)
	if qr := act(2, buttonAt(done, 1)); !strings.Contains(qr.QR, "/sub/") {
		t.Fatal(qr)
	}
	if d := act(3, buttonAt(done, 0)); strings.Contains(d.Text, "/sub/") {
		t.Fatal("leak")
	}
	var sub uuid.UUID
	if err = pool.QueryRow(ctx, "SELECT subscription FROM bot_sync WHERE node=$1", node).Scan(&sub); err != nil {
		t.Fatal(err)
	}
	if err = b.provision(ctx, node, sub); err != nil || adds.Load() != 1 {
		t.Fatal("provision", err)
	}
	if _, _, err = b.call(ctx, "sendPhoto", map[string]string{"qr": "https://example.org/sub/mock", "chat_id": "2"}, nil); err != nil {
		t.Fatal(err)
	}
	act(2, "!history")
	act(2, "!subs")
	act(2, "!renew")
	act(2, buttonAt(done, 3))
	target := strings.Split(done.Buttons[3].Data, ":")[1]
	act(2, "!custom:"+target)
	act(2, "۹۱")
	act(2, "۴۵")
	act(2, "۳۰۱")
	order := act(2, "۸۰")
	renewed := act(2, buttonAt(order, 0))
	if done.Buttons[0] != renewed.Buttons[0] {
		t.Fatal("link changed")
	}
	check("SELECT data_limit_bytes FROM subscriptions", 170*gb)
	check("SELECT count(*) FROM bot_rewards", 1)
	act(1, "!custom")
	act(1, "1")
	act(1, buttonAt(act(1, "1"), 0))
	check("SELECT sum(pending_gb) FROM bot_accounts", 0)
	check("SELECT min(data_limit_bytes) FROM subscriptions", 6*gb)
	act(1, "!auser:2")
	act(1, "!aorder:1")
	act(1, "!astats")
	act(1, "!arefs")
	admin("aask:discount:2", "۱۰")
	admin("aask:gb:"+target, "۵")
	admin("aask:days:"+target, "۳")
	admin("aask:dm:2", "پیام")
	admin("aask:broadcast", "اعلان")
	admin("achange:ban:2", "")
	active, err := b.vpn.ListActiveSubscriptions(ctx)
	if err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	admin("achange:restore:2", "")
	act(2, "!custom")
	act(2, "90")
	q := act(2, "300")
	if !strings.Contains(q.Text, money(2430000)) {
		t.Fatal(q)
	}
	if _, err := pool.Exec(ctx, "UPDATE bot_orders SET created_at=now()-interval '31 minutes' WHERE test_confirmed_at IS NULL"); err != nil {
		t.Fatal(err)
	}
	act(2, buttonAt(q, 0))
	check("SELECT count(*) FROM transactions", 3)
	// Disabling a plan also blocks a quote already issued to a tester.
	planAction := buttonAt(act(2, "!month:30:"), 0)
	planKey := strings.Split(planAction, ":")[1]
	stale := act(2, planAction)
	act(1, "!aplan:"+planKey)
	admin("achange:plan:"+planKey+":false", "")
	act(2, buttonAt(stale, 0))
	check("SELECT count(*) FROM transactions", 3)
	admin("aask:plan:"+planKey, "30 32")
	admin("achange:plan:"+planKey+":true", "")
	act(2, "!custom")
	act(2, "30")
	discounted := act(2, buttonAt(act(2, "30"), 0))
	if !strings.Contains(discounted.Text, "وضعیت") {
		t.Fatal(discounted)
	}
	check("SELECT amount FROM transactions ORDER BY created_at DESC LIMIT 1", 243000)
	check("SELECT sum(discount) FROM bot_accounts", 0)
	admin("achange:refs::false", "")
	admin("aask:add", "3")
	admin("achange:remove:3", "")
	act(3, "!aask:rate")
	act(3, "200")
	check("SELECT value::text::bigint FROM system_settings WHERE key='price_per_gb_toman'", 9000)

	admin("aask:support", "@support")
	admin("aask:reward", "10")
	admin("aask:card:1", "0000000000000001 تغییر")
	admin("achange:card:1:false", "")
	admin("achange:delete:1", "")
	check("SELECT count(*) FROM bot_cards", 0)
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
		t.Fatal("expected retry", sends.Load())
	}
	check("SELECT count(*) FROM bot_messages", 0)
}
