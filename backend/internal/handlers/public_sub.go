package handlers

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/atlasvpn/backend/internal/models"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) findSubByToken(r *http.Request, token string) (*models.Subscription, error) {
	var sub models.Subscription
	err := h.DB.Pool.QueryRow(r.Context(), `
		SELECT id, user_id, plan_id, name, sub_token, xray_uuid, status,
		       data_limit_bytes, raw_used_bytes, billed_used_bytes, traffic_multiplier,
		       expires_at, max_connections, note, created_at, updated_at
		FROM subscriptions WHERE sub_token = $1 AND NOT EXISTS (SELECT 1 FROM users WHERE id=subscriptions.user_id AND is_banned)
	`, token).Scan(
		&sub.ID, &sub.UserID, &sub.PlanID, &sub.Name, &sub.SubToken, &sub.XrayUUID,
		&sub.Status, &sub.DataLimitBytes, &sub.RawUsedBytes, &sub.BilledUsedBytes,
		&sub.TrafficMultiplier, &sub.ExpiresAt, &sub.MaxConnections, &sub.Note,
		&sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

// PublicSubJSON serves the JSON payload for the React User Panel (/u/:token or /sub/:token in browser).
func (h *Handler) PublicSubJSON(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	sub, err := h.findSubByToken(r, token)
	if err != nil {
		writeError(w, http.StatusNotFound, "لینک اشتراک معتبر نیست")
		return
	}

	info, _, err := h.VPN.BuildPublicSubInfo(r.Context(), sub, requestBaseURL(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed building subscription")
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// PublicSubEndpoint handles GET /sub/{token}:
// - VPN clients (v2rayTun, v2rayNG, Hiddify, Shadowrocket, Streisand, Clash, etc.) or ?raw=1 receive base64 VLESS configs + subscription-userinfo headers.
// - Web browsers are redirected to the React User Panel (/u/{token}) to view usage, remaining days, and QR code.
func (h *Handler) PublicSubEndpoint(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	sub, err := h.findSubByToken(r, token)
	if err != nil {
		http.Error(w, "subscription not found", http.StatusNotFound)
		return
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
		r.URL.Query().Get("raw") != "1"

	if isBrowser {
		http.Redirect(w, r, "/u/"+token, http.StatusFound)
		return
	}

	info, rawEncoded, err := h.VPN.BuildPublicSubInfo(r.Context(), sub, requestBaseURL(r))
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	_, brandName, updateInterval := h.VPN.GetSubSettings(r.Context())
	expireUnix := int64(0)
	if sub.ExpiresAt != nil {
		expireUnix = sub.ExpiresAt.Unix()
	}

	// Standard headers read natively by v2rayTun, v2rayNG, Hiddify, Streisand, Shadowrocket
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(brandName+" - "+info.Name)))
	w.Header().Set("Profile-Update-Interval", fmt.Sprintf("%d", updateInterval))
	w.Header().Set("Subscription-Userinfo", fmt.Sprintf(
		"upload=0; download=%d; total=%d; expire=%d",
		sub.BilledUsedBytes,
		sub.DataLimitBytes,
		expireUnix,
	))
	w.Header().Set("Profile-Web-Page-Url", requestBaseURL(r)+"/u/"+token)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(rawEncoded))
}
