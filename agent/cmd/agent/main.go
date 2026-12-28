package main

import (
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/atlasvpn/agent/internal/xray"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
)

func isWeakToken(tok string) bool {
	s := strings.ToLower(strings.TrimSpace(tok))
	if len(s) < 16 {
		return true
	}
	for _, bad := range []string{"change_me", "change-me", "changeme", "replace_with", "example"} {
		if strings.Contains(s, bad) {
			return true
		}
	}
	return false
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	env := strings.ToLower(getEnv("ATLAS_ENV", "production"))
	isProd := env == "" || env == "production"
	port := getEnv("AGENT_PORT", "8443")
	token := strings.TrimSpace(os.Getenv("AGENT_TOKEN"))
	if token == "" {
		slog.Error("AGENT_TOKEN environment variable is required")
		os.Exit(1)
	}
	if isProd && isWeakToken(token) {
		slog.Error("AGENT_TOKEN must be at least 16 non-placeholder characters in production")
		os.Exit(1)
	}

	certFile := strings.TrimSpace(os.Getenv("TLS_CERT_FILE"))
	keyFile := strings.TrimSpace(os.Getenv("TLS_KEY_FILE"))
	caFile := strings.TrimSpace(os.Getenv("TLS_CA_FILE"))
	allowInsecureHTTP := strings.EqualFold(strings.TrimSpace(os.Getenv("AGENT_ALLOW_INSECURE_HTTP")), "true")

	// P0-03: Fail startup immediately on missing trust material in production.
	if isProd && (certFile == "" || keyFile == "" || caFile == "") {
		slog.Error("Production agent requires TLS_CERT_FILE, TLS_KEY_FILE, and TLS_CA_FILE for mTLS")
		os.Exit(1)
	}
	if !isProd && !allowInsecureHTTP && (certFile == "" || keyFile == "" || caFile == "") {
		slog.Error("Missing TLS_* files; configure mTLS or set AGENT_ALLOW_INSECURE_HTTP=true for local development")
		os.Exit(1)
	}

	var tlsCfg *tls.Config
	if certFile != "" && keyFile != "" {
		caPEM, err := os.ReadFile(caFile)
		if err != nil {
			slog.Error("Failed reading TLS_CA_FILE", "error", err)
			os.Exit(1)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			slog.Error("Failed parsing PEM certificates in TLS_CA_FILE")
			os.Exit(1)
		}
		tlsCfg = &tls.Config{
			MinVersion: tls.VersionTLS13,
			ClientCAs:  pool,
			ClientAuth: tls.RequireAndVerifyClientCert,
		}
	}

	xrayBin := getEnv("XRAY_BIN", "/usr/local/bin/xray")
	configPath := getEnv("XRAY_CONFIG_PATH", "/etc/xray/config.json")
	apiAddr := getEnv("XRAY_API_ADDR", "127.0.0.1:10085")

	mgr := xray.NewManager(xrayBin, configPath, apiAddr)
	mgr.StartIfConfigExists()

	// Periodically enforce bounded offline lease so disconnected nodes stop accepting stale access (P0-05).
	leaseStop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-leaseStop:
				return
			case <-ticker.C:
				mgr.EnforceOfflineLease(time.Now().UTC())
			}
		}
	}()

	authWrap := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			hdr := r.Header.Get("Authorization")
			given := strings.TrimPrefix(hdr, "Bearer ")
			if !strings.HasPrefix(hdr, "Bearer ") || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			mgr.RenewOfflineLease()
			next(w, r)
		}
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /v1/health", authWrap(func(w http.ResponseWriter, r *http.Request) {
		probeAddr := r.URL.Query().Get("probe")
		tunnelOK, tunnelLat, tunnelErr := xray.ProbeUpstream(probeAddr)

		var cpuPct, ramPct, diskPct float64
		if pcts, err := cpu.Percent(150*time.Millisecond, false); err == nil && len(pcts) > 0 {
			cpuPct = pcts[0]
		}
		if vm, err := mem.VirtualMemory(); err == nil {
			ramPct = vm.UsedPercent
		}
		if du, err := disk.Usage("/"); err == nil {
			diskPct = du.UsedPercent
		}
		var uptime int64
		if up, err := host.Uptime(); err == nil {
			uptime = int64(up)
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"xray_running":       mgr.IsRunning(),
			"killed":             mgr.IsKilled(),
			"applied_revision":   mgr.AppliedRevision(),
			"epoch_id":           mgr.EpochID(),
			"cpu_percent":        cpuPct,
			"ram_percent":        ramPct,
			"disk_percent":       diskPct,
			"uptime_seconds":     uptime,
			"active_connections": 0,
			"tunnel_ok":          tunnelOK,
			"tunnel_latency_ms":  tunnelLat,
			"tunnel_error":       tunnelErr,
		})
	}))

	mux.HandleFunc("POST /v1/xray/config", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Config   json.RawMessage `json:"config"`
			Revision int64           `json:"revision"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.ApplyConfigWithRevision(req.Config, req.Revision); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "applied", "applied_revision": mgr.AppliedRevision()})
	}))

	mux.HandleFunc("POST /v1/xray/users", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email       string   `json:"email"`
			UUID        string   `json:"uuid"`
			Flow        string   `json:"flow"`
			InboundTags []string `json:"inbound_tags"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.AddUser(r.Context(), req.Email, req.UUID, req.Flow, req.InboundTags...); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "added"})
	}))

	mux.HandleFunc("DELETE /v1/xray/users/{email}", authWrap(func(w http.ResponseWriter, r *http.Request) {
		email := r.PathValue("email")
		if err := mgr.RemoveUser(r.Context(), email); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
	}))

	mux.HandleFunc("POST /v1/xray/stats/pull", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Reset bool `json:"reset"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req)
		snap, err := mgr.PullStats(r.Context(), req.Reset)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)
	}))

	mux.HandleFunc("GET /v1/xray/online", authWrap(func(w http.ResponseWriter, r *http.Request) {
		online, err := mgr.PullOnlineIPs(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": online})
	}))

	mux.HandleFunc("POST /v1/xray/block-ips", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			IPs []string `json:"ips"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.SetBlockedSourceIPs(r.Context(), req.IPs); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"blocked_count": 0})
	}))

	mux.HandleFunc("POST /v1/probe", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Targets []string `json:"targets"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		type probeRes struct {
			OK        bool   `json:"ok"`
			LatencyMs int    `json:"latency_ms"`
			Error     string `json:"error,omitempty"`
		}
		results := make(map[string]probeRes, len(req.Targets))
		for _, target := range req.Targets {
			ok, lat, errStr := xray.ProbeUpstream(target)
			results[target] = probeRes{OK: ok, LatencyMs: lat, Error: errStr}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))

	mux.HandleFunc("POST /v1/xray/kill-switch", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Kill bool `json:"kill"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.SetKillSwitch(req.Kill); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"killed": req.Kill})
	}))

	mux.HandleFunc("POST /v1/xray/restart", authWrap(func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.Restart(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "restarted"})
	}))

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         tlsCfg,
	}

	go func() {
		if tlsCfg != nil {
			slog.Info("AtlasVPN Node Agent listening with TLS 1.3 mTLS", "port", port)
			if err := srv.ListenAndServeTLS(certFile, keyFile); err != nil && err != http.ErrServerClosed {
				slog.Error("Agent HTTPS server error", "error", err)
				os.Exit(1)
			}
		} else {
			slog.Warn("AtlasVPN Node Agent listening on plain HTTP (dev/test mode ONLY)", "port", port)
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("Agent HTTP server error", "error", err)
				os.Exit(1)
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	slog.Info("Routine shutdown of Node Agent (preserving non-killed state)...")
	close(leaseStop)
	mgr.Shutdown()
	_ = srv.Close()
}

func getEnv(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
