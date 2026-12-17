package xray

import (
	"context"
	"encoding/json"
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

type UserTraffic struct {
	Email    string `json:"email"`
	Uplink   int64  `json:"uplink"`
	Downlink int64  `json:"downlink"`
}

type Manager struct {
	mu         sync.Mutex
	xrayBin    string
	configPath string
	apiAddr    string
	cmd        *exec.Cmd
	running    bool
	killed     bool
	stopCh     chan struct{}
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
	return &Manager{
		xrayBin:    xrayBin,
		configPath: configPath,
		apiAddr:    apiAddr,
		stopCh:     make(chan struct{}),
	}
}

func (m *Manager) StartIfConfigExists() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.killed {
		return
	}
	if _, err := os.Stat(m.configPath); err == nil {
		_ = m.startLocked()
	} else {
		slog.Info("No Xray config yet, waiting for Control Plane sync", "path", m.configPath)
	}
}

func (m *Manager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

func (m *Manager) IsKilled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.killed
}

func (m *Manager) startLocked() error {
	if m.running && m.cmd != nil && m.cmd.Process != nil {
		return nil
	}
	if m.killed {
		return fmt.Errorf("xray is locked by emergency kill switch")
	}

	cmd := exec.Command(m.xrayBin, "run", "-c", m.configPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start xray: %w", err)
	}
	m.cmd = cmd
	m.running = true
	slog.Info("Started xray-core", "pid", cmd.Process.Pid)

	go func(c *exec.Cmd) {
		err := c.Wait()
		m.mu.Lock()
		if m.cmd == c {
			m.running = false
			m.cmd = nil
		}
		killed := m.killed
		m.mu.Unlock()
		if err != nil && !killed {
			slog.Warn("xray-core exited unexpectedly", "error", err)
		}
	}(cmd)

	return nil
}

func (m *Manager) stopLocked() {
	if m.cmd != nil && m.cmd.Process != nil {
		_ = m.cmd.Process.Kill()
		_, _ = m.cmd.Process.Wait()
	}
	m.cmd = nil
	m.running = false
}

func (m *Manager) SetKillSwitch(kill bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.killed = kill
	if kill {
		slog.Warn("EMERGENCY KILL SWITCH ACTIVATED - Stopping xray-core immediately")
		m.stopLocked()
		return nil
	}
	slog.Info("Emergency kill switch deactivated")
	if _, err := os.Stat(m.configPath); err == nil {
		return m.startLocked()
	}
	return nil
}

func (m *Manager) Restart() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.killed {
		return fmt.Errorf("cannot restart while emergency kill switch is active")
	}
	m.stopLocked()
	time.Sleep(250 * time.Millisecond)
	return m.startLocked()
}

func (m *Manager) ApplyConfig(rawConfig []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.killed {
		return fmt.Errorf("node is in emergency kill switch state")
	}

	if err := os.MkdirAll(filepath.Dir(m.configPath), 0o755); err != nil {
		return err
	}

	tmpPath := filepath.Join(filepath.Dir(m.configPath), "config.tmp.json")
	if err := os.WriteFile(tmpPath, rawConfig, 0o600); err != nil {
		return fmt.Errorf("write tmp config: %w", err)
	}

	// Validate config using xray -test before applying
	testCmd := exec.Command(m.xrayBin, "run", "-test", "-c", tmpPath)
	if out, err := testCmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("xray config validation failed: %s (%w)", string(out), err)
	}

	if err := os.Rename(tmpPath, m.configPath); err != nil {
		return fmt.Errorf("rename config: %w", err)
	}

	m.stopLocked()
	time.Sleep(200 * time.Millisecond)
	return m.startLocked()
}

// vlessInboundTags reads all VLESS inbound tags from the active Xray config (supports Multi-Route).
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

// AddUser adds a VLESS user live across all active VLESS inbounds via xray api adu (zero downtime).
func (m *Manager) AddUser(ctx context.Context, email, uuid, flow string) error {
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if !running {
		return fmt.Errorf("xray not running")
	}

	tags := m.vlessInboundTags()
	inbounds := make([]map[string]any, 0, len(tags))
	for _, tag := range tags {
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

	payload := map[string]any{"inbounds": inbounds}
	b, _ := json.Marshal(payload)
	if _, err := tmpFile.Write(b); err != nil {
		_ = tmpFile.Close()
		return err
	}
	_ = tmpFile.Close()

	cmd := exec.CommandContext(ctx, m.xrayBin, "api", "adu", "--server="+m.apiAddr, tmpFile.Name())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("xray api adu: %s (%w)", string(out), err)
	}
	if strings.Contains(string(out), "Added 0") || strings.Contains(strings.ToLower(string(out)), "failed") {
		return fmt.Errorf("xray api adu did not add user: %s", string(out))
	}
	return nil
}

// RemoveUser removes a user live across all active VLESS inbounds via xray api rmu (zero downtime).
func (m *Manager) RemoveUser(ctx context.Context, email string) error {
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if !running {
		return nil
	}
	var lastErr error
	for _, tag := range m.vlessInboundTags() {
		cmd := exec.CommandContext(ctx, m.xrayBin, "api", "rmu", "--server="+m.apiAddr, "-tag="+tag, email)
		if out, err := cmd.CombinedOutput(); err != nil {
			lastErr = fmt.Errorf("xray api rmu (%s): %s (%w)", tag, string(out), err)
		}
	}
	return lastErr
}

// PullStats queries and resets per-user uplink/downlink counters AND total node inbound traffic via xray api statsquery.
func (m *Manager) PullStats(ctx context.Context) ([]UserTraffic, int64, error) {
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if !running {
		return []UserTraffic{}, 0, nil
	}

	cmd := exec.CommandContext(ctx, m.xrayBin, "api", "statsquery", "--server="+m.apiAddr, "-pattern", "user>>>", "-reset")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, 0, fmt.Errorf("xray statsquery: %s (%w)", string(out), err)
	}

	var parsed struct {
		Stat []struct {
			Name  string `json:"name"`
			Value int64  `json:"value"`
		} `json:"stat"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return []UserTraffic{}, 0, nil
	}

	byEmail := map[string]*UserTraffic{}
	for _, st := range parsed.Stat {
		// Format: user>>><email>>>>traffic>>>uplink|downlink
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

	// Also pull total inbound traffic across this node (excluding internal "api" inbound) for immutable server accounting
	var nodeTotal int64
	inCmd := exec.CommandContext(ctx, m.xrayBin, "api", "statsquery", "--server="+m.apiAddr, "-pattern", "inbound>>>", "-reset")
	if inOut, inErr := inCmd.CombinedOutput(); inErr == nil {
		var inParsed struct {
			Stat []struct {
				Name  string `json:"name"`
				Value int64  `json:"value"`
			} `json:"stat"`
		}
		if json.Unmarshal(inOut, &inParsed) == nil {
			for _, st := range inParsed.Stat {
				parts := strings.Split(st.Name, ">>>")
				if len(parts) == 4 && parts[0] == "inbound" && parts[1] != "api" && parts[2] == "traffic" {
					nodeTotal += st.Value
				}
			}
		}
	}

	return res, nodeTotal, nil
}

// PullOnlineIPs queries Xray's in-memory statsonlineiplist (-all) and returns email -> { ip -> lastAccessUnix }.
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
		// If no users are online yet, Xray may exit non-zero or return empty
		return map[string]map[string]int64{}, nil
	}

	result := map[string]map[string]int64{}

	// Support both {"users": [{"email": "...", "ips": {"1.2.3.4": 123}}]} and map[email]{ips} formats
	var generic any
	if err := json.Unmarshal(out, &generic); err != nil {
		return result, nil
	}

	nowUnix := time.Now().Unix()
	const activeWindowSec = 120 // Only count IPs seen in the last 2 minutes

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

	switch root := generic.(type) {
	case map[string]any:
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
						ips := parseIPMap(ipsRaw)
						if len(ips) > 0 {
							result[k] = ips
						}
					} else {
						ips := parseIPMap(vm)
						if len(ips) > 0 {
							result[k] = ips
						}
					}
				}
			}
		}
	}

	return result, nil
}

// SetBlockedSourceIPs surgically blocks only the excess device IPs inside Xray RoutingService
// without disconnecting legitimate devices of the same subscription.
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

	args := []string{
		"api", "sib",
		"--server=" + m.apiAddr,
		"-outbound=blocked",
		"-ruletag=excessDeviceBlock",
		"-reset",
	}
	args = append(args, ips...)
	cmd := exec.CommandContext(ctx, m.xrayBin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("xray api sib: %s (%w)", string(out), err)
	}
	return nil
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
