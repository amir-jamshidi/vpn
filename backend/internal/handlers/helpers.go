package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/atlasvpn/backend/internal/auth"
	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/database"
	"github.com/atlasvpn/backend/internal/services"
)

type Handler struct {
	DB   *database.DB
	Auth *auth.Manager
	VPN  *services.VPNService
	Cfg  *config.Config
}

func New(db *database.DB, authMgr *auth.Manager, vpn *services.VPNService) *Handler {
	var cfg *config.Config
	if vpn != nil {
		cfg = vpn.Cfg
	}
	return &Handler{DB: db, Auth: authMgr, VPN: vpn, Cfg: cfg}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// canonicalPublicBaseURL returns one validated canonical origin for subscription links,
// Profile-Web-Page-Url headers, QR codes, and JSON responses (P0-02).
// Arbitrary X-Forwarded-Host headers are NEVER trusted.
func (h *Handler) canonicalPublicBaseURL(ctx context.Context, r *http.Request) string {
	if h != nil && h.VPN != nil {
		base, _, _ := h.VPN.GetSubSettings(ctx)
		if base != "" {
			requireHTTPS := h.Cfg != nil && h.Cfg.IsProduction()
			if config.ValidatePublicBaseURL(base, requireHTTPS) == nil {
				return strings.TrimRight(base, "/")
			}
		}
	}
	if h != nil && h.Cfg != nil && h.Cfg.PublicSubBaseURL != "" {
		return strings.TrimRight(h.Cfg.PublicSubBaseURL, "/")
	}
	// Fallback only in non-production/local dev without trusting arbitrary forwarded hosts.
	if h == nil || h.Cfg == nil || !h.Cfg.IsProduction() {
		return requestBaseURL(r)
	}
	return ""
}

func requestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}
