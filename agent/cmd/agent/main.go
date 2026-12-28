package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/atlasvpn/agent/internal/tunnel"
	"github.com/atlasvpn/agent/internal/xray"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
)

const AgentVersion = "2.1.0-atlas"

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

func loadTrustBundle(caFile, certFile, keyFile string) (*tunnel.TrustBundle, string) {
	if caFile == "" || certFile == "" || keyFile == "" {
		return nil, ""
	}
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		slog.Warn("Link trust CA unavailable; tunnel engine disabled", "error", err)
		return nil, ""
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		slog.Warn("Link trust CA PEM invalid; tunnel engine disabled")
		return nil, ""
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		slog.Warn("Link cert/key unavailable; tunnel engine disabled", "error", err)
		return nil, ""
	}
	fp := ""
	if len(cert.Certificate) > 0 {
		sum := sha256.Sum256(cert.Certificate[0])
		fp = "sha256:" + hex.EncodeToString(sum[:16])
	}
	return &tunnel.TrustBundle{
		CACertPool:  pool,
		Certificate: cert,
		StrictMTLS:  true,
	}, fp
}

func detectXrayVersion(xrayBin string) string {
	out, err := exec.Command(xrayBin, "version").CombinedOutput()
	if err != nil {
		return "unknown"
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > 0 {
		return strings.TrimSpace(lines[0])
	}
	return "unknown"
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
	hostFingerprint := ""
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
		if leaf, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil {
			sum := sha256.Sum256(leaf.Certificate[0])
			hostFingerprint = "sha256:" + hex.EncodeToString(sum[:16])
		}
		tlsCfg = &tls.Config{
			MinVersion: tls.VersionTLS13,
			ClientCAs:  pool,
			ClientAuth: tls.RequireAndVerifyClientCert,
		}
	}

	// Dedicated link trust domain (kept separate from agent management certs).
	tunnelEnabled := strings.EqualFold(strings.TrimSpace(os.Getenv("ENABLE_TUNNEL_ENGINE")), "true")

	var linkTrust *tunnel.TrustBundle
	if tunnelEnabled {
		var linkFP string
		linkTrust, linkFP = loadTrustBundle(
			getEnv("LINK_CA_FILE", "/etc/atlasvpn/certs/link/link-ca.crt"),
			getEnv("LINK_CERT_FILE", "/etc/atlasvpn/certs/link/link.crt"),
			getEnv("LINK_KEY_FILE", "/etc/atlasvpn/certs/link/link.key"),
		)
		tunnelEnabled = linkTrust != nil
		if hostFingerprint == "" {
			hostFingerprint = linkFP
		}
	}

	xrayBin := getEnv("XRAY_BIN", "/usr/local/bin/xray")
	configPath := getEnv("XRAY_CONFIG_PATH", "/etc/xray/config.json")
	apiAddr := getEnv("XRAY_API_ADDR", "127.0.0.1:10085")
	xrayVersion := detectXrayVersion(xrayBin)

	mgr := xray.NewManager(xrayBin, configPath, apiAddr)
	tunnelSup := tunnel.NewSupervisor(linkTrust)
	mgr.SetLifecycleHooks(tunnelSup.SetKillSwitch, tunnelSup.EnforceOfflineLease)
	if mgr.IsKilled() {
		tunnelSup.SetKillSwitch(true)
	}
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

	buildCapabilities := func() map[string]any {
		prodAdapters, expAdapters := tunnel.ListAdapters()
		sort.Strings(prodAdapters)
		sort.Strings(expAdapters)
		var modes []string
		if tunnelEnabled {
			modes = []string{"forward", "reverse", "automatic"}
		}
		return map[string]any{
			"agent_version":               AgentVersion,
			"xray_version":                xrayVersion,
			"tunnel_engine":               tunnelEnabled,
			"supported_modes":             modes,
			"supported_transports":        prodAdapters,
			"experimental_transports":     expAdapters,
			"kernel_helper_available":     false, // No provisioning RPC to the standalone helper yet.
			"supported_kernel_modes":      []string{},
			"supports_proxy_proto_v2":     tunnelEnabled,
			"supports_service_maps":       tunnelEnabled,
			"supports_tls_compat_profile": tunnelEnabled,
			"host_arch":                   runtime.GOARCH,
			"host_os":                     runtime.GOOS,
			"host_fingerprint":            hostFingerprint,
		}
	}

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

	mux.HandleFunc("GET /v1/capabilities", authWrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, buildCapabilities())
	}))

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
			"agent_version":      AgentVersion,
			"xray_version":       xrayVersion,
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
			"capabilities":       buildCapabilities(),
			"tunnels":            tunnelSup.Status(),
		})
	}))

	mux.HandleFunc("POST /v1/tunnels/prepare", authWrap(func(w http.ResponseWriter, r *http.Request) {
		if !tunnelEnabled {
			writeError(w, http.StatusBadRequest, "tunnel engine is disabled on this node agent")
			return
		}
		var spec tunnel.LinkSpec
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&spec); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := tunnelSup.Prepare(spec); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "prepared", "link_id": spec.LinkID, "revision": spec.Revision})
	}))

	mux.HandleFunc("POST /v1/tunnels/activate", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LinkID   string `json:"link_id"`
			Revision int64  `json:"revision"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := tunnelSup.Activate(req.LinkID, req.Revision); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "active", "link_id": req.LinkID, "revision": req.Revision})
	}))

	mux.HandleFunc("POST /v1/tunnels/action", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LinkID   string `json:"link_id"`
			Action   string `json:"action"`
			Revision int64  `json:"revision"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		var res any
		var err error
		if req.Action == "test" && req.Revision > 0 {
			res, err = tunnelSup.TestRevision(r.Context(), req.LinkID, req.Revision)
		} else {
			res, err = tunnelSup.Action(r.Context(), req.LinkID, req.Action)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("DELETE /v1/tunnels/{id}", authWrap(func(w http.ResponseWriter, r *http.Request) {
		linkID := r.PathValue("id")
		drain := strings.EqualFold(r.URL.Query().Get("drain"), "true")
		if err := tunnelSup.Remove(linkID, drain); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed", "link_id": linkID})
	}))

	mux.HandleFunc("GET /v1/tunnels/status", authWrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"tunnels": tunnelSup.Status()})
	}))

	mux.HandleFunc("GET /v1/tunnels/{id}/logs", authWrap(func(w http.ResponseWriter, r *http.Request) {
		linkID := r.PathValue("id")
		var since time.Time
		if s := r.URL.Query().Get("since"); s != "" {
			if parsed, err := time.Parse(time.RFC3339, s); err == nil {
				since = parsed
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"logs": tunnelSup.Logs(linkID, since)})
	}))

	mux.HandleFunc("POST /v1/benchmark/host", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var cpuPct, ramPct, diskPct float64
		var memUsedMB float64
		if pcts, err := cpu.Percent(200*time.Millisecond, false); err == nil && len(pcts) > 0 {
			cpuPct = pcts[0]
		}
		if vm, err := mem.VirtualMemory(); err == nil {
			ramPct = vm.UsedPercent
			memUsedMB = float64(vm.Used) / (1024 * 1024)
		}
		if du, err := disk.Usage("/"); err == nil {
			diskPct = du.UsedPercent
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":         "host",
			"cpu_percent":  cpuPct,
			"ram_percent":  ramPct,
			"disk_percent": diskPct,
			"mem_mb":       memUsedMB,
			"num_cpu":      runtime.NumCPU(),
			"goos":         runtime.GOOS,
			"goarch":       runtime.GOARCH,
		})
	}))

	mux.HandleFunc("POST /v1/benchmark/path", authWrap(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TargetAddr string `json:"target_addr"`
			Samples    int    `json:"samples"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.TargetAddr == "" {
			writeError(w, http.StatusBadRequest, "target_addr required")
			return
		}
		if req.Samples <= 0 || req.Samples > 5 {
			req.Samples = 3
		}
		var okCount int
		var totalMs int
		for i := 0; i < req.Samples; i++ {
			start := time.Now()
			c, err := net.DialTimeout("tcp", req.TargetAddr, 3*time.Second)
			if err == nil {
				_ = c.Close()
				okCount++
				totalMs += int(time.Since(start).Milliseconds())
			}
		}
		avgMs := 0
		if okCount > 0 {
			avgMs = totalMs / okCount
		}
		lossPct := float64(req.Samples-okCount) * 100.0 / float64(req.Samples)
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":         "path",
			"sample_count": req.Samples,
			"auth_ms":      avgMs,
			"ttfb_ms":      avgMs,
			"loss_percent": lossPct,
			"ok":           okCount > 0,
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
			slog.Info("AtlasVPN Node Agent listening with TLS 1.3 mTLS", "port", port, "version", AgentVersion, "tunnels", tunnelEnabled)
			if err := srv.ListenAndServeTLS(certFile, keyFile); err != nil && err != http.ErrServerClosed {
				slog.Error("Agent HTTPS server error", "error", err)
				os.Exit(1)
			}
		} else {
			slog.Warn("AtlasVPN Node Agent listening on plain HTTP (dev/test mode ONLY)", "port", port, "version", AgentVersion)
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
	tunnelSup.Shutdown()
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
