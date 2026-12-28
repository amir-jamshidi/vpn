package handlers

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// findSubByToken resolves a subscription by its primary sub_token OR an active named installation profile token.
// Distinguishes missing/revoked/banned tokens (pgx.ErrNoRows) from transient DB failures (P1-08).
func (h *Handler) findSubByToken(r *http.Request, token string) (*models.Subscription, error) {
	var sub models.Subscription
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT s.id, s.user_id, u.is_banned, s.plan_id, s.name, s.sub_token, s.xray_uuid, s.status,
		       COALESCE(s.provisioning_state, 'ready'),
		       s.data_limit_bytes, s.raw_used_bytes, s.billed_used_bytes, s.traffic_multiplier,
		       s.expires_at, s.max_connections, s.iran_direct, COALESCE(s.is_trial, FALSE),
		       COALESCE(s.support_ref, ''), s.note, s.created_at, s.updated_at
		FROM subscriptions s
		JOIN users u ON u.id = s.user_id
		WHERE s.sub_token = $1
	`, token).Scan(
		&sub.ID, &sub.UserID, &sub.UserBanned, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
		&sub.ProvisioningState,
		&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
		&sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.IsTrial,
		&sub.SupportRef, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		// Check named installation profiles (P0-06)
		err = h.DB.Pool.QueryRow(r.Context(), `
			SELECT s.id, s.user_id, u.is_banned, s.plan_id, s.name || ' (' || p.name || ')', p.sub_token, p.xray_uuid, s.status,
			       COALESCE(s.provisioning_state, 'ready'),
			       s.data_limit_bytes, s.raw_used_bytes, s.billed_used_bytes, s.traffic_multiplier,
			       s.expires_at, s.max_connections, s.iran_direct, COALESCE(s.is_trial, FALSE),
			       COALESCE(s.support_ref, ''), s.note, s.created_at, s.updated_at
			FROM subscription_profiles p
			JOIN subscriptions s ON s.id = p.subscription_id
			JOIN users u ON u.id = s.user_id
			WHERE p.sub_token = $1 AND p.is_active = TRUE
		`, token).Scan(
			&sub.ID, &sub.UserID, &sub.UserBanned, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID, &sub.Status,
			&sub.ProvisioningState,
			&sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes, &sub.TrafficMultiplier,
			&sub.ExpiresAt, &sub.MaxConnections, &sub.IranDirect, &sub.IsTrial,
			&sub.SupportRef, &sub.Note, &sub.CreatedAt, &sub.UpdatedAt,
		)
	}
	if err != nil {
		return nil, err
	}
	if sub.UserBanned || sub.Status == "revoked" {
		return nil, pgx.ErrNoRows
	}
	return &sub, nil
}

// selectFeedFormat resolves deterministic feed format selection (P1-08):
// - Explicit ?format=v2ray or ?format=mihomo ALWAYS overrides browser detection.
// - Unknown ?format= returns an error (400 Bad Request).
// - ?raw=1 forces v2ray Base64.
// - Never uses User-Agent sniffing to select YAML!
func selectFeedFormat(r *http.Request) (format string, isBrowserRedirect bool, err error) {
	qFormat := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if qFormat != "" {
		switch qFormat {
		case "v2ray", "base64":
			return "v2ray", false, nil
		case "mihomo", "clash":
			return "mihomo", false, nil
		default:
			return "", false, fmt.Errorf("unsupported subscription format %q (supported: v2ray, mihomo)", qFormat)
		}
	}
	if r.URL.Query().Get("raw") == "1" {
		return "v2ray", false, nil
	}

	ua := strings.ToLower(r.UserAgent())
	accept := strings.ToLower(r.Header.Get("Accept"))
	isBrowser := strings.Contains(accept, "text/html") &&
		(strings.Contains(ua, "mozilla") || strings.Contains(ua, "safari") || strings.Contains(ua, "chrome")) &&
		!strings.Contains(ua, "v2ray") &&
		!strings.Contains(ua, "hiddify") &&
		!strings.Contains(ua, "streisand") &&
		!strings.Contains(ua, "shadowrocket") &&
		!strings.Contains(ua, "clash") &&
		!strings.Contains(ua, "flclash") &&
		!strings.Contains(ua, "mihomo")

	if isBrowser {
		return "", true, nil
	}
	return "v2ray", false, nil
}

// PublicSubJSON serves the JSON payload for the React User Portal (/u/:token).
// Distinguishes missing/revoked links (404) from transient backend/DB outages (503 Retry-After).
func (h *Handler) PublicSubJSON(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	sub, err := h.findSubByToken(r, token)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "لینک اشتراک معتبر نیست یا لغو شده است")
			return
		}
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusServiceUnavailable, "دریافت اطلاعات اشتراک فعلاً ممکن نیست. تنظیمات فعلی را حذف نکنید و چند دقیقه دیگر دوباره تلاش کنید.")
		return
	}

	canonicalBase := h.canonicalPublicBaseURL(r.Context(), r)
	feeds, err := h.VPN.BuildPublicSubFeeds(r.Context(), sub, canonicalBase)
	if err != nil {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusServiceUnavailable, "دریافت اطلاعات اشتراک فعلاً ممکن نیست. تنظیمات فعلی را حذف نکنید و چند دقیقه دیگر دوباره تلاش کنید.")
		return
	}
	writeJSON(w, http.StatusOK, feeds.Info)
}

// PublicSubEndpoint handles GET /sub/{token} with deterministic ?format=v2ray, ?format=mihomo, ?raw=1,
// browser redirect to /u/{token}, retryable 503 on transient outage, and canonical headers (P0-02, P0-06, P1-08).
func (h *Handler) PublicSubEndpoint(w http.ResponseWriter, r *http.Request) {
	format, redirectBrowser, err := selectFeedFormat(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	token := chi.URLParam(r, "token")
	sub, err := h.findSubByToken(r, token)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "subscription not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Retry-After", "60")
		http.Error(w, "temporarily unavailable; keep existing routes and retry later", http.StatusServiceUnavailable)
		return
	}

	if redirectBrowser {
		http.Redirect(w, r, "/u/"+token, http.StatusFound)
		return
	}

	canonicalBase := h.canonicalPublicBaseURL(r.Context(), r)
	feeds, err := h.VPN.BuildPublicSubFeeds(r.Context(), sub, canonicalBase)
	if err != nil {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "temporarily unavailable; keep existing routes and retry later", http.StatusServiceUnavailable)
		return
	}

	// P1-08: Never return an empty 200 OK feed on temporary infrastructure outages!
	// Returning 503 with Retry-After preserves clients' last working profiles.
	if feeds.Decision.EffectiveStatus == "unavailable" {
		w.Header().Set("Retry-After", "120")
		http.Error(w, "no healthy route available right now; keep existing configuration and retry", http.StatusServiceUnavailable)
		return
	}

	_, brandName, updateInterval := h.VPN.GetSubSettings(r.Context())
	expireUnix := int64(0)
	if feeds.Decision.EffectiveExpiresAt != nil {
		expireUnix = feeds.Decision.EffectiveExpiresAt.Unix()
	}

	w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(brandName+" - "+feeds.Info.Name)))
	w.Header().Set("Profile-Update-Interval", fmt.Sprintf("%d", updateInterval))
	// Consistent usage convention across portal and headers: billed bytes in download, freeze-aware effective expire.
	w.Header().Set("Subscription-Userinfo", fmt.Sprintf(
		"upload=0; download=%d; total=%d; expire=%d",
		feeds.Decision.BilledUsedBytes,
		feeds.Decision.DataLimitBytes,
		expireUnix,
	))
	if canonicalBase != "" {
		w.Header().Set("Profile-Web-Page-Url", canonicalBase+"/u/"+token)
	}

	if format == "mihomo" {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="atlasvpn.yaml"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(feeds.MihomoYAML))
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(feeds.V2RayBase64))
}
