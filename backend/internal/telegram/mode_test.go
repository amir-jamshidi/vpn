package telegram

import (
	"testing"

	"github.com/google/uuid"
)

func TestBotModeDefaultsAndGating(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_ENABLED", "")
	t.Setenv("TELEGRAM_BOT_MODE", "")
	t.Setenv("TELEGRAM_SANDBOX_USER_IDS", "")
	t.Setenv("TELEGRAM_TEST_USER_IDS", "")

	mc, err := LoadModeConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if mc.Mode != ModeDisabled || mc.Mode.SalesAllowed() || mc.Mode.TrialAllowed() {
		t.Fatalf("fresh install must default to disabled with zero sales/trials, got %+v", mc)
	}

	// Enabled without explicit mode -> safe support_only (no sales, no trials)
	t.Setenv("TELEGRAM_BOT_ENABLED", "true")
	mc, err = LoadModeConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if mc.Mode != ModeSupportOnly || mc.Mode.SalesAllowed() || mc.Mode.TrialAllowed() || mc.Mode.TopupAllowed() {
		t.Fatalf("enabled without explicit mode must default to support_only, got %+v", mc)
	}

	// Sandbox without allowlist MUST fail startup!
	t.Setenv("TELEGRAM_BOT_MODE", "sandbox")
	if _, err := LoadModeConfigFromEnv(); err == nil {
		t.Fatal("sandbox mode without non-empty allowlist must return an error")
	}

	// Sandbox with allowlist permits ONLY allowlisted IDs
	t.Setenv("TELEGRAM_SANDBOX_USER_IDS", "1001, 1002")
	mc, err = LoadModeConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !mc.CanUserInteract(1001) || mc.CanUserInteract(9999) {
		t.Fatal("sandbox allowlist enforcement failed")
	}

	// live_stars allows Stars but blocks card-to-card & card top-ups
	t.Setenv("TELEGRAM_BOT_MODE", "live_stars")
	mc, err = LoadModeConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !mc.Mode.StarsPaymentsAllowed() || mc.Mode.CardPaymentsAllowed() || mc.Mode.TopupAllowed() {
		t.Fatalf("live_stars must enable Stars and keep card checkout disabled, got %+v", mc)
	}
}

func TestStarsPayloadRoundTripAndCardParser(t *testing.T) {
	buyer := uuid.New()
	payload := BuildStarsPayload(42, buyer)
	oid, uid, ok := ParseStarsPayload(payload)
	if !ok || oid != 42 || uid != buyer {
		t.Fatalf("payload parse failed: ok=%v oid=%d uid=%v", ok, oid, uid)
	}
	if _, _, ok := ParseStarsPayload("bad-payload"); ok {
		t.Fatal("expected bad payload to fail")
	}

	num, holder := parseCardInput("۶۰۳۷-۹۹۱۲-۳۴۵۶-۷۸۹۰ علی رضایی")
	if num != "6037991234567890" || holder != "علی رضایی" {
		t.Fatalf("card parser failed: num=%q holder=%q", num, holder)
	}
}
