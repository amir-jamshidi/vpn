package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atlasvpn/backend/internal/config"
)

func TestSelectFeedFormatMatrix(t *testing.T) {
	tests := []struct {
		name         string
		url          string
		ua           string
		accept       string
		wantFormat   string
		wantRedirect bool
		wantErr      bool
	}{
		{
			name:         "browser HTML redirects to portal",
			url:          "/sub/tok",
			ua:           "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0.0.0",
			accept:       "text/html,application/xhtml+xml",
			wantRedirect: true,
		},
		{
			name:       "browser with raw=1 returns v2ray",
			url:        "/sub/tok?raw=1",
			ua:         "Mozilla/5.0 Chrome/130.0.0.0",
			accept:     "text/html",
			wantFormat: "v2ray",
		},
		{
			name:       "explicit format=mihomo overrides browser detection",
			url:        "/sub/tok?format=mihomo",
			ua:         "Mozilla/5.0 Chrome/130.0.0.0",
			accept:     "text/html",
			wantFormat: "mihomo",
		},
		{
			name:       "explicit format=v2ray overrides browser detection",
			url:        "/sub/tok?format=v2ray",
			ua:         "Mozilla/5.0 Safari/605.1",
			accept:     "text/html",
			wantFormat: "v2ray",
		},
		{
			name:    "unknown format rejected",
			url:     "/sub/tok?format=singbox",
			ua:      "curl/8.0",
			wantErr: true,
		},
		{
			name:       "ambiguous Clash UA without explicit format stays v2ray (no UA YAML sniffing)",
			url:        "/sub/tok",
			ua:         "Clash-Verge/2.6.0",
			accept:     "*/*",
			wantFormat: "v2ray",
		},
		{
			name:       "v2rayN UA returns v2ray",
			url:        "/sub/tok",
			ua:         "v2rayN/7.25.6",
			accept:     "*/*",
			wantFormat: "v2ray",
		},
		{
			name:       "Hiddify UA returns v2ray",
			url:        "/sub/tok",
			ua:         "HiddifyNext/5.9.15",
			accept:     "text/html,*/*",
			wantFormat: "v2ray",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req.Header.Set("User-Agent", tc.ua)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
			gotFmt, gotRedir, err := selectFeedFormat(req)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if gotFmt != tc.wantFormat || gotRedir != tc.wantRedirect {
				t.Fatalf("got (%q, %v), want (%q, %v)", gotFmt, gotRedir, tc.wantFormat, tc.wantRedirect)
			}
		})
	}
}

func TestCanonicalPublicBaseURLIgnoresSpoofedForwardedHost(t *testing.T) {
	h := &Handler{
		Cfg: &config.Config{
			Environment:      "production",
			PublicSubBaseURL: "https://203.0.113.10:2096",
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/sub/tok", nil)
	req.Host = "evil.attacker.invalid"
	req.Header.Set("X-Forwarded-Host", "phishing.attacker.invalid")
	req.Header.Set("X-Forwarded-Proto", "http")

	got := h.canonicalPublicBaseURL(req.Context(), req)
	if got != "https://203.0.113.10:2096" {
		t.Fatalf("expected canonical origin https://203.0.113.10:2096, got %q", got)
	}
}
