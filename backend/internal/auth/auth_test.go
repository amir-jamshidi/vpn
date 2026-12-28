package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDisabledAdminAndRevokedSessionLoseAccessImmediately(t *testing.T) {
	adminID := uuid.New()
	sessionID := uuid.New()
	live := &LiveAdminState{
		AdminID:      adminID,
		Username:     "root",
		Role:         "superadmin",
		IsActive:     true,
		TokenVersion: 1,
		SessionValid: true,
		CSRFToken:    "csrf-secret-123",
	}

	mgr := NewManager("super-secret-signing-key-32bytes!", time.Hour).
		WithValidator(func(ctx context.Context, aid, sid uuid.UUID) (*LiveAdminState, error) {
			cp := *live
			return &cp, nil
		})

	tok, err := mgr.GenerateSessionToken(adminID, "root", "superadmin", sessionID, 1)
	if err != nil {
		t.Fatal(err)
	}

	protected := mgr.Middleware(RequireRoles("superadmin")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	// 1. Active superadmin with Bearer succeeds
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// 2. Cookie mutation without CSRF fails with 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", rec.Code)
	}

	// 3. Cookie mutation with matching CSRF succeeds
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	req.Header.Set(CSRFHeader, "csrf-secret-123")
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid CSRF, got %d", rec.Code)
	}

	// 4. Role downgraded in DB immediately returns 403
	live.Role = "support"
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after role downgrade, got %d", rec.Code)
	}

	// 5. Token version bump (password change) immediately returns 401
	live.Role = "superadmin"
	live.TokenVersion = 2
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after token_version bump, got %d", rec.Code)
	}

	// 6. Disabled admin immediately returns 401
	live.TokenVersion = 1
	live.IsActive = false
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after disabling admin, got %d", rec.Code)
	}
}

func TestTOTPGenerateAndVerify(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 12, 0, 15, 0, time.UTC)
	code, err := GenerateTOTPAt(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyTOTP(secret, code, now) {
		t.Fatal("expected valid TOTP at same timestamp")
	}
	if !VerifyTOTP(secret, code, now.Add(25*time.Second)) {
		t.Fatal("expected valid TOTP within +-1 step window")
	}
	if VerifyTOTP(secret, code, now.Add(5*time.Minute)) {
		t.Fatal("expected expired TOTP to be rejected")
	}
	if VerifyTOTP(secret, "000000", now) && code != "000000" {
		t.Fatal("expected wrong TOTP code to be rejected")
	}
}
