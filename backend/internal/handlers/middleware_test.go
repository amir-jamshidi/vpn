package handlers

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestRedactingRequestLoggerNeverLogsSecretTokens(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	r := chi.NewRouter()
	r.Use(RedactingRequestLogger(logger))
	r.Use(SecretPathHeaders)
	r.Get("/sub/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	syntheticSecret := "SYNTHETIC_SECRET_TOKEN_DO_NOT_LOG_987654"
	req := httptest.NewRequest(http.MethodGet, "/sub/"+syntheticSecret+"?format=v2ray&extra=SECRET_QS", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	logged := buf.String()
	if strings.Contains(logged, syntheticSecret) || strings.Contains(logged, "SECRET_QS") {
		t.Fatalf("secret leaked into request logs: %s", logged)
	}
	if !strings.Contains(logged, "/sub/{token}") {
		t.Fatalf("expected route template /sub/{token} in log, got: %s", logged)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control no-store, got: %q", cc)
	}
	if rp := rec.Header().Get("Referrer-Policy"); rp != "no-referrer" {
		t.Fatalf("expected Referrer-Policy no-referrer, got: %q", rp)
	}
}

func TestRateLimiterEnforcesLimit(t *testing.T) {
	rl := NewRateLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !rl.Allow("203.0.113.5") {
			t.Fatalf("expected request %d to be allowed", i+1)
		}
	}
	if rl.Allow("203.0.113.5") {
		t.Fatal("expected 4th request to be rate-limited")
	}
}

func TestTrustedClientIPIgnoresSpoofedHeaderFromUntrustedSource(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.77:54321"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	got := trustedClientIP(req, []string{"127.0.0.1", "10.0.0.0/8"})
	if got != "198.51.100.77" {
		t.Fatalf("expected remote IP 198.51.100.77, got %s", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.RemoteAddr = "127.0.0.1:54321"
	req2.Header.Set("X-Forwarded-For", "203.0.113.9")
	got2 := trustedClientIP(req2, []string{"127.0.0.1"})
	if got2 != "203.0.113.9" {
		t.Fatalf("expected forwarded IP 203.0.113.9 from trusted proxy, got %s", got2)
	}
}
