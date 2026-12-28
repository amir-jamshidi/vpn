package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTelegramConsole(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("REQUIRE_DB_TESTS") == "true" {
			t.Fatal("REQUIRE_DB_TESTS=true but TEST_DATABASE_URL is unset")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "console_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
	mgr := auth.NewManager("test", time.Hour)
	h := New(db, mgr, nil)
	var admin uuid.UUID
	if err = pool.QueryRow(ctx, "INSERT INTO admins(username,password_hash) VALUES('test','test') RETURNING id").Scan(&admin); err != nil {
		t.Fatal(err)
	}
	session, _ := mgr.GenerateToken(admin, "test", "superadmin")
	call := func(token, path, body string, want int) string {
		t.Helper()
		verb := "GET"
		if body != "" {
			verb = "POST"
		}
		r := httptest.NewRequest(verb, "/telegram"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mgr.Middleware(http.HandlerFunc(h.TelegramConsole)).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d: %s", path, body, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	call("", "", "", 401)
	exec("UPDATE admins SET role='admin'")
	call(session, "", "", 403)
	exec("UPDATE admins SET role='superadmin',is_active=false")
	call(session, "", `{"kind":"enabled","value":"false"}`, 403)
	exec("UPDATE admins SET is_active=true")
	exec(`INSERT INTO users(telegram_id,display_name) VALUES(123,'آزمایش');
 INSERT INTO bot_accounts(user_id) SELECT id FROM users;
 INSERT INTO subscriptions(user_id,name,sub_token,data_limit_bytes) SELECT id,'Sample','secret-token',1073741824 FROM users`)
	for _, section := range []string{"settings", "users", "plans", "cards", "admins", "rewards", "orders", "messages"} {
		result := call(session, "?section="+section, "", 200)
		if strings.Contains(result, "secret-token") {
			t.Fatal("subscription token leaked")
		}
	}
	act := func(kind, target, value string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"kind": kind, "target": target, "value": value})
		call(session, "", string(raw), 200)
	}
	var plan, sub string
	if err = pool.QueryRow(ctx, "SELECT (SELECT id::text FROM plans LIMIT 1),(SELECT id::text FROM subscriptions)").Scan(&plan, &sub); err != nil {
		t.Fatal(err)
	}
	act("rate", "", "۹۰۰۰")
	act("refs", "", "false")
	act("reward", "", "8")
	act("custom", "", "false")
	act("support", "", "test_support")
	act("plan", "", "80 20")
	act("plan", plan, "false")
	act("plan", plan, "90 300")
	act("card", "", "0000000000000000 test")
	act("card", "1", "false")
	act("delete", "1", "")
	act("add", "", "500")
	act("remove", "500", "")
	exec("INSERT INTO bot_orders(buyer,days,gb,rate,amount,discount,discount_version) SELECT id,30,30,9000,270000,0,0 FROM users")
	act("enabled", "", "false")
	var cancelled bool
	if err = pool.QueryRow(ctx, "SELECT cancelled FROM bot_orders").Scan(&cancelled); err != nil || !cancelled {
		t.Fatal("pending quote not cancelled", err)
	}
	act("dm", "123", "message")
	act("broadcast", "", "broadcast")
	act("gb", sub, "5")
	act("days", sub, "10")
	act("discount", "123", "10")
	act("ban", "123", "")
	act("restore", "123", "")
	info := call(session, "?section=users&search=۱۲۳", "", 200)
	for _, field := range []string{`"enabled":false`, `"gb":6`, `"discount":10`, `"rate":9000`, `"support":"test_support"`} {
		if !strings.Contains(info, field) {
			t.Fatal(field, info)
		}
	}
	act("enabled", "", "true")
	for _, body := range []string{`{"kind":"rate","value":"0"}`, `{"kind":"plan","value":"91 300"}`, `{"kind":"dm","value":"test"}`, `{"kind":"enabled","value":"bad"}`} {
		call(session, "", body, 400)
	}
	var count int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE web_actor=$1", admin).Scan(&count); err != nil || count != 22 {
		t.Fatal(fmt.Sprint(count), err)
	}
}
