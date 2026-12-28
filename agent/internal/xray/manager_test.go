package xray

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPersistedKillSwitchSurvivesRestartAndBlocksStart(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"inbounds":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager("nonexistent-xray-bin", cfgPath, "127.0.0.1:10085")
	if err := mgr.SetKillSwitch(true); err != nil {
		t.Fatalf("SetKillSwitch(true) failed: %v", err)
	}
	if !mgr.IsKilled() {
		t.Fatal("expected manager to be killed")
	}

	// Simulate forced reboot: create a brand-new Manager reading the same directory
	mgr2 := NewManager("nonexistent-xray-bin", cfgPath, "127.0.0.1:10085")
	if !mgr2.IsKilled() {
		t.Fatal("expected persisted kill flag to survive restart")
	}
	mgr2.StartIfConfigExists()
	if mgr2.IsRunning() {
		t.Fatal("killed node must NEVER start saved config on boot")
	}
	if err := mgr2.ApplyConfigWithRevision([]byte(`{"inbounds":[]}`), 2); err == nil {
		t.Fatal("ApplyConfig must fail while node is administratively killed")
	}
}

func TestStaleRevisionAndInvalidJSONRejected(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	mgr := NewManager("nonexistent-xray-bin", cfgPath, "127.0.0.1:10085")
	mgr.state.AppliedRevision = 5

	if err := mgr.ApplyConfigWithRevision([]byte(`{"inbounds":[]}`), 4); err == nil {
		t.Fatal("expected stale revision 4 < 5 to be rejected")
	}
	if err := mgr.ApplyConfigWithRevision([]byte(`not-json`), 6); err == nil {
		t.Fatal("expected invalid JSON to be rejected")
	}
}

func TestPersistUserMutationUpdatesSavedConfigPerInbound(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	initial := `{
		"inbounds": [
			{"tag": "vless-in", "protocol": "vless", "settings": {"clients": []}},
			{"tag": "vless-in-2053", "protocol": "vless", "settings": {"clients": []}}
		]
	}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager("xray", cfgPath, "127.0.0.1:10085")
	// Add trial user ONLY to vless-in
	if err := mgr.persistUserMutationLocked(true, "trial-sub", "11111111-1111-1111-1111-111111111111", "xtls-rprx-vision", []string{"vless-in"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(cfgPath)
	var parsed struct {
		Inbounds []struct {
			Tag      string `json:"tag"`
			Settings struct {
				Clients []map[string]any `json:"clients"`
			} `json:"settings"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Inbounds[0].Settings.Clients) != 1 {
		t.Fatalf("expected 1 client on vless-in, got %d", len(parsed.Inbounds[0].Settings.Clients))
	}
	if len(parsed.Inbounds[1].Settings.Clients) != 0 {
		t.Fatalf("expected 0 clients on vless-in-2053, got %d", len(parsed.Inbounds[1].Settings.Clients))
	}

	// Remove user clears saved config too
	if err := mgr.persistUserMutationLocked(false, "trial-sub", "", "", nil); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(raw2), "trial-sub") {
		t.Fatal("removed user must not remain in persisted config.json")
	}
}

func TestOfflineLeaseExpiryBlocksBootAndParseStatsErrorsPropagate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(`{"inbounds":[]}`), 0o600)

	mgr := NewManager("nonexistent-xray-bin", cfgPath, "127.0.0.1:10085")
	mgr.state.OfflineLeaseUntil = time.Now().UTC().Add(-1 * time.Hour)
	_ = mgr.saveStateLocked()

	mgr2 := NewManager("nonexistent-xray-bin", cfgPath, "127.0.0.1:10085")
	mgr2.StartIfConfigExists()
	if mgr2.IsRunning() {
		t.Fatal("expired offline lease must block starting saved config")
	}

	// Stats parser MUST error on malformed JSON instead of returning zero usage (P0-06)
	if _, err := ParseUserStatsJSON([]byte(`{corrupt-json`)); err == nil {
		t.Fatal("expected parse error for corrupt user stats JSON")
	}
	if _, err := ParseInboundTotalJSON([]byte(`{corrupt-json`)); err == nil {
		t.Fatal("expected parse error for corrupt inbound stats JSON")
	}

	users, err := ParseUserStatsJSON([]byte(`{"stat":[{"name":"user>>>sub1>>>traffic>>>uplink","value":120},{"name":"user>>>sub1>>>traffic>>>downlink","value":380}]}`))
	if err != nil || len(users) != 1 || users[0].Uplink != 120 || users[0].Downlink != 380 {
		t.Fatalf("unexpected parsed user stats: %+v err=%v", users, err)
	}
	total, err := ParseInboundTotalJSON([]byte(`{"stat":[{"name":"inbound>>>vless-in>>>traffic>>>downlink","value":900},{"name":"inbound>>>api>>>traffic>>>downlink","value":50}]}`))
	if err != nil || total != 900 {
		t.Fatalf("expected 900 excluding api inbound, got %d err=%v", total, err)
	}
}
