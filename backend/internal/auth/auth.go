package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

type contextKey string

const (
	AdminClaimsKey  contextKey = "admin_claims"
	SessionCookie   string     = "atlasvpn_session"
	CSRFCookie      string     = "atlasvpn_csrf"
	CSRFHeader      string     = "X-CSRF-Token"
)

type Claims struct {
	AdminID      uuid.UUID `json:"admin_id"`
	Username     string    `json:"username"`
	Role         string    `json:"role"`
	SessionID    uuid.UUID `json:"sid,omitempty"`
	TokenVersion int64     `json:"ver,omitempty"`
	jwt.RegisteredClaims
}

// LiveAdminState is returned by SessionValidator to enforce real-time role, active status,
// token_version, session revocation, and CSRF token verification on every request.
type LiveAdminState struct {
	AdminID      uuid.UUID
	Username     string
	Role         string
	IsActive     bool
	TokenVersion int64
	SessionValid bool
	CSRFToken    string
}

type SessionValidator func(ctx context.Context, adminID uuid.UUID, sessionID uuid.UUID) (*LiveAdminState, error)

type Manager struct {
	secret       []byte
	expiry       time.Duration
	cookieSecure bool
	validator    SessionValidator
}

func NewManager(secret string, expiry time.Duration) *Manager {
	return &Manager{
		secret: []byte(secret),
		expiry: expiry,
	}
}

func (m *Manager) WithCookieSecure(secure bool) *Manager {
	m.cookieSecure = secure
	return m
}

func (m *Manager) WithValidator(v SessionValidator) *Manager {
	m.validator = v
	return m
}

func (m *Manager) Expiry() time.Duration {
	return m.expiry
}

func (m *Manager) CookieSecure() bool {
	return m.cookieSecure
}

func (m *Manager) GenerateToken(adminID uuid.UUID, username, role string) (string, error) {
	return m.GenerateSessionToken(adminID, username, role, uuid.Nil, 0)
}

func (m *Manager) GenerateSessionToken(adminID uuid.UUID, username, role string, sessionID uuid.UUID, tokenVersion int64) (string, error) {
	now := time.Now()
	claims := Claims{
		AdminID:      adminID,
		Username:     username,
		Role:         role,
		SessionID:    sessionID,
		TokenVersion: tokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.expiry)),
			Issuer:    "atlasvpn",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(m.secret)
}

func (m *Manager) VerifyToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return m.secret, nil
	})
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}

func (m *Manager) SetSessionCookies(w http.ResponseWriter, token, csrfToken string) {
	maxAge := int(m.expiry.Seconds())
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookie,
		Value:    csrfToken,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (m *Manager) ClearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{SessionCookie, CSRFCookie} {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: name == SessionCookie,
			Secure:   m.cookieSecure,
			SameSite: http.SameSiteStrictMode,
		})
	}
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var tokenStr string
		fromCookie := false

		if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
			tokenStr = strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
		} else if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
			tokenStr = c.Value
			fromCookie = true
		}

		if tokenStr == "" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}

		claims, err := m.VerifyToken(tokenStr)
		if err != nil {
			http.Error(w, `{"error":"invalid or expired token"}`, http.StatusUnauthorized)
			return
		}

		if m.validator != nil {
			state, err := m.validator(r.Context(), claims.AdminID, claims.SessionID)
			if err != nil || state == nil || !state.IsActive {
				http.Error(w, `{"error":"account disabled or unauthorized"}`, http.StatusUnauthorized)
				return
			}
			if claims.TokenVersion > 0 && state.TokenVersion != claims.TokenVersion {
				http.Error(w, `{"error":"session revoked"}`, http.StatusUnauthorized)
				return
			}
			if claims.SessionID != uuid.Nil && !state.SessionValid {
				http.Error(w, `{"error":"session revoked or expired"}`, http.StatusUnauthorized)
				return
			}
			// Enforce double-submit / server-stored CSRF check on cookie-authenticated mutations.
			if fromCookie && isUnsafeMethod(r.Method) {
				hdrCSRF := strings.TrimSpace(r.Header.Get(CSRFHeader))
				if hdrCSRF == "" || state.CSRFToken == "" || subtle.ConstantTimeCompare([]byte(hdrCSRF), []byte(state.CSRFToken)) != 1 {
					http.Error(w, `{"error":"csrf token mismatch"}`, http.StatusForbidden)
					return
				}
			}
			// Refresh live role and username from DB so role changes take effect immediately.
			claims.Role = state.Role
			claims.Username = state.Username
		}

		ctx := context.WithValue(r.Context(), AdminClaimsKey, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireRoles restricts a route to specific live admin roles.
func RequireRoles(roles ...string) func(http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, role := range roles {
		allowed[role] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil || !allowed[claims.Role] {
				http.Error(w, `{"error":"forbidden: insufficient role"}`, http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func GetClaims(ctx context.Context) *Claims {
	if c, ok := ctx.Value(AdminClaimsKey).(*Claims); ok {
		return c
	}
	return nil
}

func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func GenerateSecureToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
