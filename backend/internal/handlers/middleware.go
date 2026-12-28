package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

// RedactingRequestLogger logs HTTP requests using ONLY matched route templates (never raw URIs,
// subscription bearer tokens, or query parameters), preventing secret leakage into logs (P0-02).
func RedactingRequestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			routePattern := "<unmatched>"
			if rctx := chi.RouteContext(r.Context()); rctx != nil {
				if pat := rctx.RoutePattern(); pat != "" {
					routePattern = pat
				}
			}
			logger.Info("http_request",
				"method", r.Method,
				"route", routePattern,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration_ms", time.Since(start).Milliseconds(),
			)
		})
	}
}

// SecretPathHeaders applies strict anti-caching and anti-referrer headers on token-bearing endpoints (P0-02).
func SecretPathHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		next.ServeHTTP(w, r)
	})
}

// RateLimiter provides bounded sliding-window rate limiting per client IP.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	if limit <= 0 {
		limit = 60
	}
	if window <= 0 {
		window = time.Minute
	}
	return &RateLimiter{
		limit:   limit,
		window:  window,
		entries: map[string][]time.Time{},
	}
}

func (rl *RateLimiter) Allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)
	prev := rl.entries[key]
	recent := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= rl.limit {
		rl.entries[key] = recent
		return false
	}
	rl.entries[key] = append(recent, now)

	// Bound memory footprint if attacked with many distinct keys
	if len(rl.entries) > 50000 {
		for k, v := range rl.entries {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(rl.entries, k)
			}
		}
	}
	return true
}

func (rl *RateLimiter) Middleware(trustedProxies []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := trustedClientIP(r, trustedProxies)
			if !rl.Allow(ip) {
				w.Header().Set("Retry-After", "60")
				http.Error(w, `{"error":"rate limit exceeded"}`, http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func trustedClientIP(r *http.Request, trustedProxies []string) string {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteHost = r.RemoteAddr
	}
	remoteIP := net.ParseIP(strings.TrimSpace(remoteHost))
	if remoteIP != nil && isTrustedProxy(remoteIP, trustedProxies) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first := strings.TrimSpace(strings.Split(xff, ",")[0]); net.ParseIP(first) != nil {
				return first
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(xri) != nil {
			return xri
		}
	}
	return remoteHost
}

func isTrustedProxy(ip net.IP, trusted []string) bool {
	for _, entry := range trusted {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if _, cidr, err := net.ParseCIDR(entry); err == nil && cidr.Contains(ip) {
				return true
			}
		} else if parsed := net.ParseIP(entry); parsed != nil && parsed.Equal(ip) {
			return true
		}
	}
	return false
}

// ValidateAdminSession loads live admin role, active status, token_version, and revocable session state from PostgreSQL.
func (h *Handler) ValidateAdminSession(ctx context.Context, adminID uuid.UUID, sessionID uuid.UUID) (*auth.LiveAdminState, error) {
	var st auth.LiveAdminState
	st.AdminID = adminID
	err := h.DB.Pool.QueryRow(ctx, `
		SELECT username, role, is_active, COALESCE(token_version, 1)
		FROM admins WHERE id = $1
	`, adminID).Scan(&st.Username, &st.Role, &st.IsActive, &st.TokenVersion)
	if err != nil {
		return nil, err
	}
	if sessionID == uuid.Nil {
		// Legacy stateless JWT without session ID is still subject to live is_active, role, and token_version checks.
		st.SessionValid = true
		return &st, nil
	}
	var csrf string
	var valid bool
	err = h.DB.Pool.QueryRow(ctx, `
		SELECT csrf_token, revoked_at IS NULL AND expires_at > NOW()
		FROM admin_sessions WHERE id = $1 AND admin_id = $2
	`, sessionID, adminID).Scan(&csrf, &valid)
	if err != nil {
		st.SessionValid = false
		return &st, nil
	}
	st.CSRFToken = csrf
	st.SessionValid = valid
	if valid {
		_, _ = h.DB.Pool.Exec(ctx, `UPDATE admin_sessions SET last_seen_at = NOW() WHERE id = $1`, sessionID)
	}
	return &st, nil
}

// RecordAudit writes an immutable administrative audit entry (reveal, rotate, refund, kill, restore, policy change).
func (h *Handler) RecordAudit(ctx context.Context, action, targetType, targetID string, details map[string]any) {
	if h == nil || h.DB == nil || h.DB.Pool == nil {
		return
	}
	var adminID *uuid.UUID
	if claims := auth.GetClaims(ctx); claims != nil && claims.AdminID != uuid.Nil {
		id := claims.AdminID
		adminID = &id
	}
	if details == nil {
		details = map[string]any{}
	}
	raw, _ := json.Marshal(details)
	_, _ = h.DB.Pool.Exec(ctx, `
		INSERT INTO admin_audit_logs (admin_id, action, target_type, target_id, details)
		VALUES ($1, $2, $3, $4, $5::jsonb)
	`, adminID, action, targetType, targetID, raw)
}
