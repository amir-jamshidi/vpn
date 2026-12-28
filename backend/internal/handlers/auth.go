package handlers

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/models"
	"github.com/google/uuid"
)

var (
	loginMu       sync.Mutex
	loginAttempts = map[string][]time.Time{}
)

func (h *Handler) clientIP(r *http.Request) string {
	var trusted []string
	if h != nil && h.Cfg != nil {
		trusted = h.Cfg.TrustedProxies
	}
	return trustedClientIP(r, trusted)
}

func (h *Handler) loginLimit() int {
	if h != nil && h.Cfg != nil && h.Cfg.RateLimitLoginPerMin > 0 {
		return h.Cfg.RateLimitLoginPerMin
	}
	return 5
}

func (h *Handler) isLoginRateLimited(ip string) bool {
	loginMu.Lock()
	defer loginMu.Unlock()
	cutoff := time.Now().Add(-1 * time.Minute)
	recent := loginAttempts[ip][:0]
	for _, ts := range loginAttempts[ip] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) == 0 {
		delete(loginAttempts, ip)
		return false
	}
	loginAttempts[ip] = recent
	return len(recent) >= h.loginLimit()
}

func recordFailedLogin(ip string) {
	loginMu.Lock()
	defer loginMu.Unlock()
	loginAttempts[ip] = append(loginAttempts[ip], time.Now())
}

func clearFailedLogin(ip string) {
	loginMu.Lock()
	defer loginMu.Unlock()
	delete(loginAttempts, ip)
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	ip := h.clientIP(r)
	if h.isLoginRateLimited(ip) {
		writeError(w, http.StatusTooManyRequests, "تعداد تلاش‌های ناموفق زیاد است؛ لطفاً ۱ دقیقه صبر کنید")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var admin models.Admin
	var tokenVersion int64
	var mfaSecret string
	var mfaEnabled bool
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, username, password_hash, role, is_active, last_login_at, created_at,
		       COALESCE(token_version, 1), COALESCE(mfa_secret, ''), COALESCE(mfa_enabled, FALSE)
		FROM admins WHERE username = $1
	`, req.Username).Scan(
		&admin.ID, &admin.Username, &admin.PasswordHash, &admin.Role, &admin.IsActive, &admin.LastLoginAt, &admin.CreatedAt,
		&tokenVersion, &mfaSecret, &mfaEnabled,
	)
	if err != nil || !admin.IsActive || !auth.CheckPassword(admin.PasswordHash, req.Password) {
		recordFailedLogin(ip)
		writeError(w, http.StatusUnauthorized, "نام کاربری یا رمز عبور اشتباه است")
		return
	}

	if mfaEnabled {
		if strings.TrimSpace(req.TOTPCode) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":        "کد احراز هویت دومرحله‌ای (MFA) الزامی است",
				"mfa_required": true,
			})
			return
		}
		if !auth.VerifyTOTP(mfaSecret, req.TOTPCode, time.Now()) {
			recordFailedLogin(ip)
			writeError(w, http.StatusUnauthorized, "کد احراز هویت دومرحله‌ای نادرست است")
			return
		}
	} else if h.Cfg != nil && h.Cfg.AdminMFARequired {
		writeError(w, http.StatusForbidden, "ورود در این محیط مستلزم فعال‌سازی MFA برای حساب ادمین است")
		return
	}

	clearFailedLogin(ip)

	csrfToken, err := auth.GenerateSecureToken(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create csrf token")
		return
	}
	sessionID := uuid.New()
	expiresAt := time.Now().Add(h.Auth.Expiry())
	if _, err := h.DB.Pool.Exec(r.Context(), `
		INSERT INTO admin_sessions (id, admin_id, csrf_token, expires_at)
		VALUES ($1, $2, $3, $4)
	`, sessionID, admin.ID, csrfToken, expiresAt); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	token, err := h.Auth.GenerateSessionToken(admin.ID, admin.Username, admin.Role, sessionID, tokenVersion)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE admins SET last_login_at = NOW() WHERE id = $1`, admin.ID)
	h.Auth.SetSessionCookies(w, token, csrfToken)
	h.RecordAudit(r.Context(), "admin_login", "admin", admin.ID.String(), map[string]any{
		"username": admin.Username,
		"mfa":      mfaEnabled,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"token":       token,
		"csrf_token":  csrfToken,
		"mfa_enabled": mfaEnabled,
		"admin":       admin,
	})
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims != nil && claims.SessionID != uuid.Nil {
		_, _ = h.DB.Pool.Exec(r.Context(), `
			UPDATE admin_sessions SET revoked_at = NOW() WHERE id = $1 AND admin_id = $2
		`, claims.SessionID, claims.AdminID)
	}
	h.Auth.ClearSessionCookies(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (h *Handler) LogoutAll(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE admins SET token_version = token_version + 1, updated_at = NOW() WHERE id = $1`, claims.AdminID)
	_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE admin_sessions SET revoked_at = NOW() WHERE admin_id = $1 AND revoked_at IS NULL`, claims.AdminID)
	h.Auth.ClearSessionCookies(w)
	h.RecordAudit(r.Context(), "admin_logout_all", "admin", claims.AdminID.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "all_sessions_revoked"})
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var admin models.Admin
	var mfaEnabled bool
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, username, role, is_active, last_login_at, created_at, COALESCE(mfa_enabled, FALSE)
		FROM admins WHERE id = $1
	`, claims.AdminID).Scan(
		&admin.ID, &admin.Username, &admin.Role, &admin.IsActive, &admin.LastLoginAt, &admin.CreatedAt, &mfaEnabled,
	)
	if err != nil {
		writeError(w, http.StatusNotFound, "admin not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":            admin.ID,
		"username":      admin.Username,
		"role":          admin.Role,
		"is_active":     admin.IsActive,
		"last_login_at": admin.LastLoginAt,
		"created_at":    admin.CreatedAt,
		"mfa_enabled":   mfaEnabled,
	})
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.NewPassword) < 12 {
		writeError(w, http.StatusBadRequest, "رمز عبور جدید باید حداقل ۱۲ کاراکتر باشد")
		return
	}

	var hash string
	if err := h.DB.Pool.QueryRow(r.Context(), `SELECT password_hash FROM admins WHERE id = $1`, claims.AdminID).Scan(&hash); err != nil {
		writeError(w, http.StatusNotFound, "admin not found")
		return
	}
	if !auth.CheckPassword(hash, req.CurrentPassword) {
		writeError(w, http.StatusUnauthorized, "رمز عبور فعلی اشتباه است")
		return
	}

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash error")
		return
	}
	// Atomically update password, bump token_version, and revoke all existing sessions (P0-03).
	_, err = h.DB.Pool.Exec(r.Context(), `
		UPDATE admins SET password_hash = $1, token_version = token_version + 1, updated_at = NOW() WHERE id = $2
	`, newHash, claims.AdminID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "update failed")
		return
	}
	_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE admin_sessions SET revoked_at = NOW() WHERE admin_id = $1 AND revoked_at IS NULL`, claims.AdminID)
	h.Auth.ClearSessionCookies(w)
	h.RecordAudit(r.Context(), "admin_password_changed", "admin", claims.AdminID.String(), nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "relogin_required": "true"})
}

func (h *Handler) SetupMFA(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed generating MFA secret")
		return
	}
	_, err = h.DB.Pool.Exec(r.Context(), `UPDATE admins SET mfa_secret = $1, mfa_enabled = FALSE, updated_at = NOW() WHERE id = $2`, secret, claims.AdminID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed saving MFA secret")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret":      secret,
		"otpauth_url": auth.BuildOTPAuthURL("AtlasVPN", claims.Username, secret),
	})
}

func (h *Handler) EnableMFA(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var req struct {
		TOTPCode string `json:"totp_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	var secret string
	if err := h.DB.Pool.QueryRow(r.Context(), `SELECT COALESCE(mfa_secret, '') FROM admins WHERE id = $1`, claims.AdminID).Scan(&secret); err != nil || secret == "" {
		writeError(w, http.StatusBadRequest, "ابتدا تنظیمات MFA را آغاز کنید")
		return
	}
	if !auth.VerifyTOTP(secret, req.TOTPCode, time.Now()) {
		writeError(w, http.StatusBadRequest, "کد تأیید نامعتبر است")
		return
	}
	_, err := h.DB.Pool.Exec(r.Context(), `UPDATE admins SET mfa_enabled = TRUE, updated_at = NOW() WHERE id = $1`, claims.AdminID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed enabling MFA")
		return
	}
	h.RecordAudit(r.Context(), "admin_mfa_enabled", "admin", claims.AdminID.String(), nil)
	writeJSON(w, http.StatusOK, map[string]any{"mfa_enabled": true})
}

func (h *Handler) DisableMFA(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	var req struct {
		CurrentPassword string `json:"current_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	var hash string
	if err := h.DB.Pool.QueryRow(r.Context(), `SELECT password_hash FROM admins WHERE id = $1`, claims.AdminID).Scan(&hash); err != nil || !auth.CheckPassword(hash, req.CurrentPassword) {
		writeError(w, http.StatusUnauthorized, "رمز عبور نادرست است")
		return
	}
	_, _ = h.DB.Pool.Exec(r.Context(), `UPDATE admins SET mfa_enabled = FALSE, mfa_secret = '', updated_at = NOW() WHERE id = $1`, claims.AdminID)
	h.RecordAudit(r.Context(), "admin_mfa_disabled", "admin", claims.AdminID.String(), nil)
	writeJSON(w, http.StatusOK, map[string]any{"mfa_enabled": false})
}
