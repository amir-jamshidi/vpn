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

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	port := getEnv("AGENT_PORT", "8443")
	token := os.Getenv("AGENT_TOKEN")
	if token == "" {
		slog.Error("AGENT_TOKEN environment variable is required")
		os.Exit(1)
	}

	xrayBin := getEnv("XRAY_BIN", "/usr/local/bin/xray")
	configPath := getEnv("XRAY_CONFIG_PATH", "/etc/xray/config.json")
	apiAddr := getEnv("XRAY_API_ADDR", "127.0.0.1:10085")

	mgr := xray.NewManager(xrayBin, configPath, apiAddr)
	mgr.StartIfConfigExists()

	authWrap := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			hdr := r.Header.Get("Authorization")
			given := strings.TrimPrefix(hdr, "Bearer ")
			if !strings.HasPrefix(hdr, "Bearer ") || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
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
			Config json.RawMessage `json:"config"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.ApplyConfig(req.Config); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "applied"})
	}))

	mux.HandleFunc("POST /v1/xray/users", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email string `json:"email"`
			UUID  string `json:"uuid"`
			Flow  string `json:"flow"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.AddUser(r.Context(), req.Email, req.UUID, req.Flow); err != nil {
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
		users, nodeTotal, err := mgr.PullStats(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"users":            users,
			"node_total_bytes": nodeTotal,
		})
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
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := mgr.SetBlockedSourceIPs(r.Context(), req.IPs); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"blocked_count": len(req.IPs)})
	}))

	mux.HandleFunc("POST /v1/probe", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Targets []string `json:"targets"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
	}

	certFile := os.Getenv("TLS_CERT_FILE")
	keyFile := os.Getenv("TLS_KEY_FILE")
	caFile := os.Getenv("TLS_CA_FILE")

	go func() {
		if certFile != "" && keyFile != "" {
			tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
			if caFile != "" {
				caPEM, err := os.ReadFile(caFile)
				if err != nil {
					slog.Error("Failed reading TLS_CA_FILE", "error", err)
					os.Exit(1)
				}
				pool := x509.NewCertPool()
				pool.AppendCertsFromPEM(caPEM)
				tlsCfg.ClientCAs = pool
				tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
				slog.Info("AtlasVPN Node Agent listening with mTLS", "port", port)
			} else {
				slog.Info("AtlasVPN Node Agent listening with TLS", "port", port)
			}
			srv.TLSConfig = tlsCfg
			if err := srv.ListenAndServeTLS(certFile, keyFile); err != nil && err != http.ErrServerClosed {
				slog.Error("Agent HTTPS server error", "error", err)
				os.Exit(1)
			}
		} else {
			slog.Warn("AtlasVPN Node Agent listening on plain HTTP (set TLS_* envs for mTLS)", "port", port)
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("Agent HTTP server error", "error", err)
				os.Exit(1)
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	slog.Info("Shutting down Node Agent...")
	_ = mgr.SetKillSwitch(true)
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
