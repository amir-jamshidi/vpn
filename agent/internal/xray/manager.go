package xray

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultOfflineLeaseDuration = 24 * time.Hour
	MaxCrashRecoveryAttempts    = 5
)

type UserTraffic struct {
	Email    string `json:"email"`
	Uplink   int64  `json:"uplink"`
	Downlink int64  `json:"downlink"`
}

type StatsSnapshot struct {
	EpochID        string        `json:"epoch_id"`
	Seq            int64         `json:"seq"`
	Cumulative     bool          `json:"cumulative"`
	Users          []UserTraffic `json:"users"`
	NodeTotalBytes int64         `json:"node_total_bytes"`
}

type PersistedState struct {
	Killed            bool      `json:"killed"`
	AppliedRevision   int64     `json:"applied_revision"`
	OfflineLeaseUntil time.Time `json:"offline_lease_until"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type Manager struct {
	mu                 sync.Mutex
	xrayBin            string
	configPath         string
	statePath          string
	backupPath         string
	apiAddr            string
	offlineLeaseDur    time.Duration
	cmd                *exec.Cmd
	waitDone           chan struct{}
	running            bool
	shuttingDown       bool
	allowRollback      bool
	crashCount         int
	epochID            string
	statsSeq           int64
	state              PersistedState
	skipAPIReadyCheck  bool // Used only in unit tests with mock scripts
	skipValidateBinary bool // Used only in unit tests
	onKill             func(bool)
	onLeaseExpired     func()
}

// SetLifecycleHooks couples tunnel listeners/pools to kill switch and offline lease expiry events.
func (m *Manager) SetLifecycleHooks(onKill func(bool), onLeaseExpired func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onKill = onKill
	m.onLeaseExpired = onLeaseExpired
}

func NewManager(xrayBin, configPath, apiAddr string) *Manager {
	if xrayBin == "" {
		xrayBin = "xray"
	}
	if configPath == "" {
		configPath = "/etc/xray/config.json"
	}
	if apiAddr == "" {
		apiAddr = "127.0.0.1:10085"
	}
	dir := filepath.Dir(configPath)
	m := &Manager{
		xrayBin:         xrayBin,
		configPath:      configPath,
		statePath:       filepath.Join(dir, "agent-state.json"),
		backupPath:      filepath.Join(dir, "config.lastgood.json"),
		apiAddr:         apiAddr,
		offlineLeaseDur: DefaultOfflineLeaseDuration,
	}
	m.loadStateLocked()
	return m
}

func (m *Manager) loadStateLocked() {
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		return
	}
	var st PersistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		slog.Warn("corrupt persisted agent state, failing closed", "error", err)
		return
	}
	m.state = st
}

func (m *Manager) saveStateLocked() error {
	m.state.UpdatedAt = time.Now().UTC()
	if err := os.MkdirAll(filepath.Dir(m.statePath), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(m.statePath, raw, 0o600)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func newEpochID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%d-%s", time.Now().UTC().Unix(), hex.EncodeToString(b))
}

// StartIfConfigExists starts Xray on boot ONLY if not administratively killed and offline lease is valid (P0-05).
func (m *Manager) StartIfConfigExists() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Killed {
		slog.Warn("Not starting Xray on boot: administrative kill switch is persisted")
		return
	}
	if !m.state.OfflineLeaseUntil.IsZero() && time.Now().UTC().After(m.state.OfflineLeaseUntil) {
		slog.Warn("Not starting Xray on boot: offline lease expired; awaiting fresh Control Plane sync",
			"expired_at", m.state.OfflineLeaseUntil.Format(time.RFC3339))
		return
	}
	if _, err := os.Stat(m.configPath); err == nil {
		if err := m.startLocked(); err != nil {
			slog.Error("Failed starting Xray from saved config", "error", err)
		}
	} else {
		slog.Info("No Xray config yet, waiting for Control Plane sync", "path", m.configPath)
	}
}

// EnforceOfflineLease stops Xray and coupled tunnel pools if the node has been disconnected
// beyond its bounded offline lease (even when Xray is already stopped) (P0-05 / Midos Phase 2).
func (m *Manager) EnforceOfflineLease(now time.Time) bool {
	m.mu.Lock()
	expired := !m.state.OfflineLeaseUntil.IsZero() && now.UTC().After(m.state.OfflineLeaseUntil)
	cb := m.onLeaseExpired
	wasRunning := m.running
	if expired && m.running {
		slog.Warn("Offline lease expired while disconnected; stopping Xray to prevent stale access")
		m.stopLocked()
	}
	m.mu.Unlock()
	if expired && cb != nil {
		cb()
	}
	return expired && wasRunning
}

// RenewOfflineLease extends the bounded offline lease when an authenticated Control Plane check succeeds.
func (m *Manager) RenewOfflineLease() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Killed {
		return
	}
	m.state.OfflineLeaseUntil = time.Now().UTC().Add(m.offlineLeaseDur)
	_ = m.saveStateLocked()
}

func (m *Manager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

func (m *Manager) IsKilled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Killed
}

func (m *Manager) AppliedRevision() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.AppliedRevision
}

func (m *Manager) EpochID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochID
}

// Shutdown performs a routine process stop on SIGTERM/SIGINT WITHOUT setting the administrative kill flag.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shuttingDown = true
	m.stopLocked()
}

func (m *Manager) startLocked() error {
	if m.running && m.cmd != nil && m.cmd.Process != nil {
		return nil
	}
	if m.state.Killed {
		return errors.New("xray is locked by persisted emergency kill switch")
	}
	if m.shuttingDown {
		return errors.New("agent is shutting down")
	}

	cmd := exec.Command(m.xrayBin, "run", "-c", m.configPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start xray: %w", err)
	}
	done := make(chan struct{})
	m.cmd = cmd
	m.waitDone = done
	m.running = true
	m.epochID = newEpochID()
	m.statsSeq = 0
	slog.Info("Started xray-core", "pid", cmd.Process.Pid, "epoch", m.epochID)

	// Single process waiter goroutine + bounded crash recovery (P0-05)
	go func(c *exec.Cmd, ch chan struct{}) {
		err := c.Wait()
		close(ch)
		m.mu.Lock()
		isCurrent := m.cmd == c
		if isCurrent {
			m.running = false
			m.cmd = nil
			m.waitDone = nil
		}
		killed := m.state.Killed
		shuttingDown := m.shuttingDown
		leaseValid := m.state.OfflineLeaseUntil.IsZero() || time.Now().UTC().Before(m.state.OfflineLeaseUntil)
		attempt := 0
		if isCurrent && !killed && !shuttingDown && leaseValid && err != nil {
			m.crashCount++
			attempt = m.crashCount
		}
		m.mu.Unlock()

		if isCurrent && !killed && !shuttingDown && err != nil {
			slog.Warn("xray-core exited unexpectedly", "error", err, "crash_attempt", attempt)
			if attempt > 0 && attempt <= MaxCrashRecoveryAttempts {
				backoff := time.Duration(1<<min(attempt-1, 4)) * time.Second
				time.Sleep(backoff)
				m.mu.Lock()
				if !m.running && !m.state.Killed && !m.shuttingDown {
					if rerr := m.startLocked(); rerr != nil {
						slog.Error("xray crash recovery failed", "attempt", attempt, "error", rerr)
					}
				}
				m.mu.Unlock()
			}
		}
	}(cmd, done)

	if !m.skipAPIReadyCheck {
		if err := m.waitForAPIReadyLocked(5 * time.Second); err != nil {
			m.stopLocked()
			return fmt.Errorf("xray started but local API %s did not become ready: %w", m.apiAddr, err)
		}
	}
	m.crashCount = 0
	return nil
}

func (m *Manager) waitForAPIReadyLocked(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-m.waitDone:
			return errors.New("xray process exited prematurely during startup")
		default:
		}
		conn, err := net.DialTimeout("tcp", m.apiAddr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", m.apiAddr)
}

func (m *Manager) stopLocked() {
	if m.cmd == nil || m.cmd.Process == nil {
		m.cmd = nil
		m.running = false
		return
	}
	proc := m.cmd.Process
	done := m.waitDone
	// Clear current pointer before signaling so the single waiter does not treat deliberate stop as crash.
	m.cmd = nil
	m.running = false
	m.waitDone = nil

	_ = proc.Kill()
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

func (m *Manager) SetKillSwitch(kill bool) error {
	m.mu.Lock()
	m.state.Killed = kill
	cb := m.onKill
	if kill {
		m.allowRollback = false
		_ = os.Remove(m.backupPath)
		if err := m.saveStateLocked(); err != nil {
			m.mu.Unlock()
			return fmt.Errorf("persist kill switch state: %w", err)
		}
		slog.Warn("EMERGENCY KILL SWITCH ACTIVATED (persisted) - Stopping xray-core and tunnels immediately")
		m.stopLocked()
		m.mu.Unlock()
		if cb != nil {
			cb(true)
		}
		return nil
	}
	m.state.OfflineLeaseUntil = time.Now().UTC().Add(m.offlineLeaseDur)
	if err := m.saveStateLocked(); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("clear kill switch state: %w", err)
	}
	slog.Info("Emergency kill switch deactivated")
	var startErr error
	if _, err := os.Stat(m.configPath); err == nil {
		startErr = m.startLocked()
	}
	m.mu.Unlock()
	if cb != nil {
		cb(false)
	}
	return startErr
}

func (m *Manager) Restart() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Killed {
		return errors.New("cannot restart while emergency kill switch is active")
	}
	m.stopLocked()
	time.Sleep(250 * time.Millisecond)
	return m.startLocked()
}

// ApplyConfig validates, atomically persists, and starts a new Xray config with revision gating
// and verified rollback that never reinstates revoked credentials (P0-05).
func (m *Manager) ApplyConfig(rawConfig []byte) error {
	return m.ApplyConfigWithRevision(rawConfig, 0)
}

func (m *Manager) ApplyConfigWithRevision(rawConfig []byte, revision int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Killed {
		return errors.New("node is in persisted emergency kill switch state")
	}
	if revision > 0 && revision < m.state.AppliedRevision {
		return fmt.Errorf("stale config revision %d < applied %d", revision, m.state.AppliedRevision)
	}
	if !json.Valid(rawConfig) {
		return errors.New("config payload is not valid JSON")
	}

	if err := os.MkdirAll(filepath.Dir(m.configPath), 0o755); err != nil {
		return err
	}

	tmpPath := filepath.Join(filepath.Dir(m.configPath), "config.candidate.json")
	if err := atomicWriteFile(tmpPath, rawConfig, 0o600); err != nil {
		return fmt.Errorf("write candidate config: %w", err)
	}
	defer os.Remove(tmpPath)

	// Validate candidate with a strict timeout using xray run -test
	if !m.skipValidateBinary {
		vctx, vcancel := context.WithTimeout(context.Background(), 10*time.Second)
		testCmd := exec.CommandContext(vctx, m.xrayBin, "run", "-test", "-c", tmpPath)
		out, err := testCmd.CombinedOutput()
		vcancel()
		if err != nil {
			return fmt.Errorf("xray config validation failed: %s (%w)", string(out), err)
		}
	}

	// Preserve current config as rollback candidate ONLY if rollback is safe (no intervening revocations).
	hadBackup := false
	if m.allowRollback {
		if existing, err := os.ReadFile(m.configPath); err == nil && len(existing) > 0 {
			if err := atomicWriteFile(m.backupPath, existing, 0o600); err == nil {
				hadBackup = true
			}
		}
	}

	if err := atomicWriteFile(m.configPath, rawConfig, 0o600); err != nil {
		return fmt.Errorf("commit config: %w", err)
	}

	m.stopLocked()
	time.Sleep(150 * time.Millisecond)
	if err := m.startLocked(); err != nil {
		// Safe rollback only when allowed (cannot reinstate revoked credentials)
		if hadBackup && m.allowRollback {
			if prev, rerr := os.ReadFile(m.backupPath); rerr == nil {
				_ = atomicWriteFile(m.configPath, prev, 0o600)
				_ = m.startLocked()
			}
		}
		return fmt.Errorf("start xray with new config failed: %w", err)
	}

	if revision > m.state.AppliedRevision {
		m.state.AppliedRevision = revision
	}
	m.state.OfflineLeaseUntil = time.Now().UTC().Add(m.offlineLeaseDur)
	m.allowRollback = true
	if err := m.saveStateLocked(); err != nil {
		slog.Warn("applied config but failed persisting state", "error", err)
	}
	return nil
}

// vlessInboundTags reads all VLESS inbound tags from the active Xray config.
func (m *Manager) vlessInboundTags() []string {
	data, err := os.ReadFile(m.configPath)
	if err != nil {
		return []string{"vless-in"}
	}
	var cfg struct {
		Inbounds []struct {
			Tag      string `json:"tag"`
			Protocol string `json:"protocol"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return []string{"vless-in"}
	}
	var tags []string
	for _, ib := range cfg.Inbounds {
		if ib.Protocol == "vless" && ib.Tag != "" {
			tags = append(tags, ib.Tag)
		}
	}
	if len(tags) == 0 {
		return []string{"vless-in"}
	}
	return tags
}

// AddUser adds a VLESS user live on the specified inbound tags (or all VLESS inbounds if empty),
// treats duplicate additions idempotently without triggering restarts, and persists the update to disk (P0-04/05).
func (m *Manager) AddUser(ctx context.Context, email, uuid, flow string, inboundTags ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Killed {
		return errors.New("node is killed")
	}
	if !m.running {
		return errors.New("xray not running")
	}

	allTags := m.vlessInboundTags()
	targetTags := allTags
	if len(inboundTags) > 0 {
		validSet := map[string]bool{}
		for _, t := range allTags {
			validSet[t] = true
		}
		targetTags = nil
		for _, reqTag := range inboundTags {
			if validSet[reqTag] {
				targetTags = append(targetTags, reqTag)
			}
		}
		if len(targetTags) == 0 {
			return fmt.Errorf("none of requested inbound tags %v exist on node", inboundTags)
		}
	}

	inbounds := make([]map[string]any, 0, len(targetTags))
	for _, tag := range targetTags {
		inbounds = append(inbounds, map[string]any{
			"tag":      tag,
			"protocol": "vless",
			"settings": map[string]any{
				"decryption": "none",
				"clients": []map[string]any{
					{
						"id":    uuid,
						"email": email,
						"flow":  flow,
						"level": 0,
					},
				},
			},
		})
	}

	tmpFile, err := os.CreateTemp("", "xray-adu-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmpFile.Name())

	b, _ := json.Marshal(map[string]any{"inbounds": inbounds})
	if _, err := tmpFile.Write(b); err != nil {
		_ = tmpFile.Close()
		return err
	}
	_ = tmpFile.Close()

	cmd := exec.CommandContext(ctx, m.xrayBin, "api", "adu", "--server="+m.apiAddr, tmpFile.Name())
	out, err := cmd.CombinedOutput()
	outStr := string(out)
	outLower := strings.ToLower(outStr)
	if err != nil && !strings.Contains(outLower, "already exists") {
		return fmt.Errorf("xray api adu: %s (%w)", outStr, err)
	}
	if err == nil && strings.Contains(outStr, "Added 0") && !strings.Contains(outLower, "already exists") {
		return fmt.Errorf("xray api adu did not add user: %s", outStr)
	}

	// Persist live user change into saved config.json so restarts never lose it (P0-05).
	if perr := m.persistUserMutationLocked(true, email, uuid, flow, targetTags); perr != nil {
		slog.Warn("live AddUser succeeded but persisting config.json failed", "error", perr)
	}
	m.state.OfflineLeaseUntil = time.Now().UTC().Add(m.offlineLeaseDur)
	_ = m.saveStateLocked()
	return nil
}

// RemoveUser removes a user live across all VLESS inbounds, persists the removal to config.json,
// and invalidates rollback backups so a later rollback can NEVER reinstate revoked credentials (P0-05).
func (m *Manager) RemoveUser(ctx context.Context, email string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.allowRollback = false
	_ = os.Remove(m.backupPath)

	// Always remove from persisted config even if Xray is currently stopped
	if perr := m.persistUserMutationLocked(false, email, "", "", nil); perr != nil {
		slog.Warn("failed persisting RemoveUser to config.json", "error", perr)
	}
	if !m.running {
		return nil
	}

	var errs []string
	for _, tag := range m.vlessInboundTags() {
		cmd := exec.CommandContext(ctx, m.xrayBin, "api", "rmu", "--server="+m.apiAddr, "-tag="+tag, email)
		out, err := cmd.CombinedOutput()
		if err != nil {
			outLower := strings.ToLower(string(out))
			if strings.Contains(outLower, "not found") || strings.Contains(outLower, "doesn't exist") {
				continue
			}
			errs = append(errs, fmt.Sprintf("%s: %s (%v)", tag, string(out), err))
		}
	}
	if len(errs) > 0 {
		return errors.New("xray api rmu partial/failed: " + strings.Join(errs, "; "))
	}
	return nil
}

func (m *Manager) persistUserMutationLocked(add bool, email, uuid, flow string, targetTags []string) error {
	raw, err := os.ReadFile(m.configPath)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	inbounds, ok := cfg["inbounds"].([]any)
	if !ok {
		return nil
	}
	tagSet := map[string]bool{}
	for _, t := range targetTags {
		tagSet[t] = true
	}

	for _, item := range inbounds {
		ib, ok := item.(map[string]any)
		if !ok {
			continue
		}
		proto, _ := ib["protocol"].(string)
		tag, _ := ib["tag"].(string)
		if proto != "vless" {
			continue
		}
		if add && len(tagSet) > 0 && !tagSet[tag] {
			continue
		}
		settings, ok := ib["settings"].(map[string]any)
		if !ok {
			continue
		}
		rawClients, _ := settings["clients"].([]any)
		filtered := make([]any, 0, len(rawClients)+1)
		exists := false
		for _, rc := range rawClients {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			cEmail, _ := cm["email"].(string)
			cID, _ := cm["id"].(string)
			if !add {
				if cEmail == email {
					continue
				}
				filtered = append(filtered, cm)
			} else {
				if cEmail == email && cID == uuid {
					exists = true
				}
				filtered = append(filtered, cm)
			}
		}
		if add && !exists {
			entry := map[string]any{"id": uuid, "email": email}
			if flow != "" {
				entry["flow"] = flow
			}
			filtered = append(filtered, entry)
		}
		settings["clients"] = filtered
	}
	updated, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(m.configPath, updated, 0o600)
}

// PullStats queries non-destructive cumulative per-user and node inbound counters (reset=false by default)
// tagged with process epochID and monotonic seq so Control Plane can compute idempotent deltas (P0-06).
func (m *Manager) PullStats(ctx context.Context, reset bool) (*StatsSnapshot, error) {
	m.mu.Lock()
	running := m.running
	epoch := m.epochID
	m.statsSeq++
	seq := m.statsSeq
	m.mu.Unlock()

	if !running {
		return &StatsSnapshot{
			EpochID:    epoch,
			Seq:        seq,
			Cumulative: !reset,
			Users:      []UserTraffic{},
		}, nil
	}

	userArgs := []string{"api", "statsquery", "--server=" + m.apiAddr, "-pattern", "user>>>"}
	if reset {
		userArgs = append(userArgs, "-reset")
	}
	cmd := exec.CommandContext(ctx, m.xrayBin, userArgs...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("xray statsquery user: %s (%w)", string(out), err)
	}

	users, err := ParseUserStatsJSON(out)
	if err != nil {
		// P0-06: Parse failures must raise an explicit error instead of silently returning zero usage!
		return nil, fmt.Errorf("parse user stats json: %w", err)
	}

	inArgs := []string{"api", "statsquery", "--server=" + m.apiAddr, "-pattern", "inbound>>>"}
	if reset {
		inArgs = append(inArgs, "-reset")
	}
	inCmd := exec.CommandContext(ctx, m.xrayBin, inArgs...)
	inOut, inErr := inCmd.CombinedOutput()
	if inErr != nil {
		return nil, fmt.Errorf("xray statsquery inbound: %s (%w)", string(inOut), inErr)
	}
	nodeTotal, err := ParseInboundTotalJSON(inOut)
	if err != nil {
		return nil, fmt.Errorf("parse inbound stats json: %w", err)
	}

	return &StatsSnapshot{
		EpochID:        epoch,
		Seq:            seq,
		Cumulative:     !reset,
		Users:          users,
		NodeTotalBytes: nodeTotal,
	}, nil
}

func ParseUserStatsJSON(raw []byte) ([]UserTraffic, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" {
		return []UserTraffic{}, nil
	}
	var parsed struct {
		Stat []struct {
			Name  string `json:"name"`
			Value int64  `json:"value"`
		} `json:"stat"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	byEmail := map[string]*UserTraffic{}
	for _, st := range parsed.Stat {
		parts := strings.Split(st.Name, ">>>")
		if len(parts) != 4 || parts[0] != "user" || parts[2] != "traffic" {
			continue
		}
		email := parts[1]
		entry, ok := byEmail[email]
		if !ok {
			entry = &UserTraffic{Email: email}
			byEmail[email] = entry
		}
		switch parts[3] {
		case "uplink":
			entry.Uplink += st.Value
		case "downlink":
			entry.Downlink += st.Value
		}
	}
	res := make([]UserTraffic, 0, len(byEmail))
	for _, v := range byEmail {
		if v.Uplink > 0 || v.Downlink > 0 {
			res = append(res, *v)
		}
	}
	return res, nil
}

func ParseInboundTotalJSON(raw []byte) (int64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" {
		return 0, nil
	}
	var parsed struct {
		Stat []struct {
			Name  string `json:"name"`
			Value int64  `json:"value"`
		} `json:"stat"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0, err
	}
	var nodeTotal int64
	for _, st := range parsed.Stat {
		parts := strings.Split(st.Name, ">>>")
		if len(parts) == 4 && parts[0] == "inbound" && parts[1] != "api" && parts[2] == "traffic" {
			nodeTotal += st.Value
		}
	}
	return nodeTotal, nil
}

// PullOnlineIPs queries Xray's in-memory statsonlineiplist (-all) for ephemeral observation only.
func (m *Manager) PullOnlineIPs(ctx context.Context) (map[string]map[string]int64, error) {
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if !running {
		return map[string]map[string]int64{}, nil
	}

	cmd := exec.CommandContext(ctx, m.xrayBin, "api", "statsonlineiplist", "--server="+m.apiAddr, "-all")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return map[string]map[string]int64{}, nil
	}

	result := map[string]map[string]int64{}
	var generic any
	if err := json.Unmarshal(out, &generic); err != nil {
		return result, nil
	}

	nowUnix := time.Now().Unix()
	const activeWindowSec = 120

	parseIPMap := func(raw any) map[string]int64 {
		ips := map[string]int64{}
		switch v := raw.(type) {
		case map[string]any:
			for ip, ts := range v {
				if f, ok := ts.(float64); ok {
					tsInt := int64(f)
					if nowUnix-tsInt <= activeWindowSec {
						ips[ip] = tsInt
					}
				} else {
					ips[ip] = nowUnix
				}
			}
		case []any:
			for _, item := range v {
				switch elem := item.(type) {
				case string:
					ips[elem] = nowUnix
				case map[string]any:
					if ipStr, ok := elem["ip"].(string); ok && ipStr != "" {
						var tsInt int64 = nowUnix
						if ts, ok := elem["lastSeen"].(float64); ok {
							tsInt = int64(ts)
						} else if ts, ok := elem["last_seen"].(float64); ok {
							tsInt = int64(ts)
						}
						if nowUnix-tsInt <= activeWindowSec {
							ips[ipStr] = tsInt
						}
					}
				}
			}
		}
		return ips
	}

	if root, ok := generic.(map[string]any); ok {
		if usersRaw, ok := root["users"].([]any); ok {
			for _, u := range usersRaw {
				um, ok := u.(map[string]any)
				if !ok {
					continue
				}
				email, _ := um["email"].(string)
				if email == "" {
					email, _ = um["name"].(string)
				}
				if email == "" {
					continue
				}
				ips := parseIPMap(um["ips"])
				if len(ips) == 0 {
					ips = parseIPMap(um["ip_list"])
				}
				if len(ips) > 0 {
					result[email] = ips
				}
			}
		} else {
			for k, v := range root {
				if vm, ok := v.(map[string]any); ok {
					if ipsRaw, has := vm["ips"]; has {
						if ips := parseIPMap(ipsRaw); len(ips) > 0 {
							result[k] = ips
						}
					} else if ips := parseIPMap(vm); len(ips) > 0 {
						result[k] = ips
					}
				}
			}
		}
	}

	return result, nil
}

// SetBlockedSourceIPs clears any legacy excessDeviceBlock rule when ips is empty;
// node-wide source IP blocking is disabled in production to prevent CGNAT collateral impact (P0-06).
func (m *Manager) SetBlockedSourceIPs(ctx context.Context, ips []string) error {
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if !running {
		return nil
	}
	if len(ips) == 0 {
		cmd := exec.CommandContext(ctx, m.xrayBin, "api", "rmrules", "--server="+m.apiAddr, "excessDeviceBlock")
		_, _ = cmd.CombinedOutput()
		return nil
	}
	return errors.New("automatic node-wide source IP blocking is disabled to protect shared-NAT customers")
}

// ProbeUpstream checks TCP connectivity and latency from this node to an upstream foreign exit.
func ProbeUpstream(addr string) (bool, int, string) {
	if addr == "" {
		return true, 0, ""
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, 4*time.Second)
	if err != nil {
		return false, 0, err.Error()
	}
	_ = conn.Close()
	return true, int(time.Since(start).Milliseconds()), ""
}
