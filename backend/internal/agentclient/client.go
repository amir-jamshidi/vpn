package agentclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/atlasvpn/backend/internal/config"
	"github.com/atlasvpn/backend/internal/models"
)

type Client struct {
	httpClient *http.Client
	useHTTPS   bool
}

func New(cfg *config.Config) (*Client, error) {
	if cfg == nil {
		cfg = &config.Config{Environment: "test", AgentAllowHTTP: true}
	}
	if cfg.IsProduction() {
		if cfg.AgentInsecureSkipTLS {
			return nil, errors.New("AGENT_INSECURE_SKIP_TLS is forbidden in production")
		}
		if cfg.AgentCACertPath == "" || cfg.AgentClientCertPath == "" || cfg.AgentClientKeyPath == "" {
			return nil, errors.New("production agent client requires CA cert, client cert, and client key")
		}
	}

	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: cfg.AgentInsecureSkipTLS && !cfg.IsProduction(),
	}

	useHTTPS := false

	if cfg.AgentCACertPath != "" {
		caPEM, err := os.ReadFile(cfg.AgentCACertPath)
		if err != nil {
			return nil, fmt.Errorf("read agent CA cert: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("failed to parse agent CA cert")
		}
		tlsCfg.RootCAs = pool
		useHTTPS = true
	}

	if cfg.AgentClientCertPath != "" || cfg.AgentClientKeyPath != "" {
		if cfg.AgentClientCertPath == "" || cfg.AgentClientKeyPath == "" {
			return nil, errors.New("both AGENT_CLIENT_CERT and AGENT_CLIENT_KEY must be provided")
		}
		cert, err := tls.LoadX509KeyPair(cfg.AgentClientCertPath, cfg.AgentClientKeyPath)
		if err != nil {
			return nil, fmt.Errorf("load agent client cert/key: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		useHTTPS = true
	}

	if !useHTTPS && !cfg.AgentAllowHTTP {
		return nil, errors.New("plain HTTP agent communication is disabled; configure mTLS certificates")
	}

	return &Client{
		useHTTPS: useHTTPS,
		httpClient: &http.Client{
			Timeout:       12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				TLSClientConfig:     tlsCfg,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     60 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		},
	}, nil
}

type HealthResponse struct {
	OK                bool                     `json:"ok"`
	AgentVersion      string                   `json:"agent_version,omitempty"`
	XrayVersion       string                   `json:"xray_version,omitempty"`
	XrayRunning       bool                     `json:"xray_running"`
	Killed            bool                     `json:"killed"`
	AppliedRevision   int64                    `json:"applied_revision,omitempty"`
	EpochID           string                   `json:"epoch_id,omitempty"`
	CPUPercent        float64                  `json:"cpu_percent"`
	RAMPercent        float64                  `json:"ram_percent"`
	DiskPercent       float64                  `json:"disk_percent"`
	UptimeSeconds     int64                    `json:"uptime_seconds"`
	ActiveConnections int                      `json:"active_connections"`
	TunnelOK          bool                     `json:"tunnel_ok"`
	TunnelLatencyMs   int                      `json:"tunnel_latency_ms"`
	TunnelError       string                   `json:"tunnel_error,omitempty"`
	Capabilities      models.AgentCapabilities `json:"capabilities,omitempty"`
	Tunnels           []AgentTunnelStatus      `json:"tunnels,omitempty"`
}

type AgentTunnelStatus struct {
	LinkID           string                         `json:"link_id"`
	Name             string                         `json:"name"`
	Revision         int64                          `json:"revision"`
	State            string                         `json:"state"`
	Mode             string                         `json:"mode"`
	ActiveDirection  string                         `json:"active_direction,omitempty"`
	RedundancyState  string                         `json:"redundancy_state"`
	LastSwitchAt     *time.Time                     `json:"last_switch_at,omitempty"`
	LastSwitchReason string                         `json:"last_switch_reason,omitempty"`
	SwitchCount      int                            `json:"switch_count"`
	DesiredCarriers  int                            `json:"desired_carriers"`
	LiveCarriers     int                            `json:"live_carriers"`
	ActiveStreams    int                            `json:"active_streams"`
	BytesSent        int64                          `json:"bytes_sent"`
	BytesReceived    int64                          `json:"bytes_received"`
	OverheadBytes    int64                          `json:"overhead_bytes"`
	Reconnects       int64                          `json:"reconnects"`
	Stalls           int64                          `json:"stalls"`
	AgeSeconds       int64                          `json:"age_seconds"`
	RTTMs            *int                           `json:"rtt_ms,omitempty"`
	Retransmits      *int64                         `json:"retransmits,omitempty"`
	LastSuccessAt    *time.Time                     `json:"last_success_at,omitempty"`
	LastFailureClass string                         `json:"last_failure_class,omitempty"`
	CounterEpoch     string                         `json:"counter_epoch"`
	Directions       []models.TunnelDirectionHealth `json:"directions,omitempty"`
}

type UserTraffic struct {
	Email    string `json:"email"`
	Uplink   int64  `json:"uplink"`
	Downlink int64  `json:"downlink"`
}

type StatsResponse struct {
	EpochID        string        `json:"epoch_id,omitempty"`
	Seq            int64         `json:"seq,omitempty"`
	Cumulative     bool          `json:"cumulative,omitempty"`
	Users          []UserTraffic `json:"users"`
	NodeTotalBytes int64         `json:"node_total_bytes"`
}

func (c *Client) baseURL(node *models.Node) string {
	scheme := "http"
	if c.useHTTPS {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(node.PublicIP, strconv.Itoa(node.AgentPort))
}

func (c *Client) doRequest(ctx context.Context, node *models.Node, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL(node)+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+node.AgentToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("agent %s returned %d: %s", node.Name, resp.StatusCode, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		return json.Unmarshal(respBytes, out)
	}
	return nil
}

func (c *Client) Health(ctx context.Context, node *models.Node, upstreamAddr string) (*HealthResponse, error) {
	path := "/v1/health"
	if upstreamAddr != "" {
		path += "?probe=" + upstreamAddr
	}
	var res HealthResponse
	if err := c.doRequest(ctx, node, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ApplyConfig(ctx context.Context, node *models.Node, rawConfig []byte) error {
	return c.ApplyConfigWithRevision(ctx, node, rawConfig, 0)
}

func (c *Client) ApplyConfigWithRevision(ctx context.Context, node *models.Node, rawConfig []byte, revision int64) error {
	payload := map[string]any{
		"config":   json.RawMessage(rawConfig),
		"revision": revision,
	}
	return c.doRequest(ctx, node, http.MethodPost, "/v1/xray/config", payload, nil)
}

func (c *Client) AddUser(ctx context.Context, node *models.Node, email, uuid, flow string) error {
	return c.AddUserToInbounds(ctx, node, email, uuid, flow, nil)
}

func (c *Client) AddUserToInbounds(ctx context.Context, node *models.Node, email, uuid, flow string, inboundTags []string) error {
	payload := map[string]any{
		"email":        email,
		"uuid":         uuid,
		"flow":         flow,
		"inbound_tags": inboundTags,
	}
	return c.doRequest(ctx, node, http.MethodPost, "/v1/xray/users", payload, nil)
}

func (c *Client) RemoveUser(ctx context.Context, node *models.Node, email string) error {
	return c.doRequest(ctx, node, http.MethodDelete, "/v1/xray/users/"+email, nil, nil)
}

// PullStats fetches non-destructive cumulative stats (with process epoch + sequence) when supported.
func (c *Client) PullStats(ctx context.Context, node *models.Node) (*StatsResponse, error) {
	var res StatsResponse
	if err := c.doRequest(ctx, node, http.MethodPost, "/v1/xray/stats/pull", map[string]bool{"reset": false}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) KillSwitch(ctx context.Context, node *models.Node, enable bool) error {
	payload := map[string]bool{"kill": enable}
	return c.doRequest(ctx, node, http.MethodPost, "/v1/xray/kill-switch", payload, nil)
}

func (c *Client) RestartXray(ctx context.Context, node *models.Node) error {
	return c.doRequest(ctx, node, http.MethodPost, "/v1/xray/restart", nil, nil)
}

type OnlineIPsResponse struct {
	Users map[string]map[string]int64 `json:"users"`
}

func (c *Client) PullOnlineIPs(ctx context.Context, node *models.Node) (*OnlineIPsResponse, error) {
	var res OnlineIPsResponse
	if err := c.doRequest(ctx, node, http.MethodGet, "/v1/xray/online", nil, &res); err != nil {
		return nil, err
	}
	if res.Users == nil {
		res.Users = map[string]map[string]int64{}
	}
	return &res, nil
}

func (c *Client) BlockSourceIPs(ctx context.Context, node *models.Node, ips []string) error {
	payload := map[string][]string{"ips": ips}
	return c.doRequest(ctx, node, http.MethodPost, "/v1/xray/block-ips", payload, nil)
}

type ProbeResult struct {
	OK        bool   `json:"ok"`
	LatencyMs int    `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

type ProbeResponse struct {
	Results map[string]ProbeResult `json:"results"`
}

func (c *Client) ProbeTargets(ctx context.Context, node *models.Node, targets []string) (*ProbeResponse, error) {
	payload := map[string][]string{"targets": targets}
	var res ProbeResponse
	if err := c.doRequest(ctx, node, http.MethodPost, "/v1/probe", payload, &res); err != nil {
		return nil, err
	}
	if res.Results == nil {
		res.Results = map[string]ProbeResult{}
	}
	return &res, nil
}

// VerifyReaddress checks the management certificate before sending any HTTP
// request or bearer token to a proposed address.
func (c *Client) VerifyReaddress(ctx context.Context, node *models.Node, address string) error {
	if net.ParseIP(address) == nil || node.HostFingerprint == "" {
		return errors.New("an IP address and an existing certificate fingerprint are required")
	}
	tr, ok := c.httpClient.Transport.(*http.Transport)
	if !ok || !c.useHTTPS || tr.TLSClientConfig == nil || tr.TLSClientConfig.InsecureSkipVerify {
		return errors.New("readdress requires verified TLS")
	}
	cfg := tr.TLSClientConfig.Clone()
	cfg.ServerName = address
	dialer := tls.Dialer{Config: cfg, NetDialer: &net.Dialer{Timeout: c.httpClient.Timeout}}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(node.AgentPort)))
	if err != nil {
		return err
	}
	defer conn.Close()
	cert := conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
	sum := sha256.Sum256(cert.Raw)
	if fmt.Sprintf("sha256:%x", sum[:16]) != node.HostFingerprint {
		return errors.New("management certificate fingerprint mismatch")
	}
	return nil
}

func (c *Client) Capabilities(ctx context.Context, node *models.Node) (*models.AgentCapabilities, error) {
	var res models.AgentCapabilities
	if err := c.doRequest(ctx, node, http.MethodGet, "/v1/capabilities", nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) PrepareTunnel(ctx context.Context, node *models.Node, spec any) error {
	return c.doRequest(ctx, node, http.MethodPost, "/v1/tunnels/prepare", spec, nil)
}

func (c *Client) ActivateTunnel(ctx context.Context, node *models.Node, linkID string, revision int64) error {
	return c.doRequest(ctx, node, http.MethodPost, "/v1/tunnels/activate", map[string]any{
		"link_id":  linkID,
		"revision": revision,
	}, nil)
}

func (c *Client) TestTunnelRevision(ctx context.Context, node *models.Node, linkID string, revision int64) (map[string]models.TunnelDirectionHealth, error) {
	var out map[string]models.TunnelDirectionHealth
	err := c.doRequest(ctx, node, http.MethodPost, "/v1/tunnels/action", map[string]any{
		"link_id": linkID, "action": "test", "revision": revision,
	}, &out)
	return out, err
}

func (c *Client) TunnelAction(ctx context.Context, node *models.Node, linkID, action string, out any) error {
	return c.doRequest(ctx, node, http.MethodPost, "/v1/tunnels/action", map[string]any{
		"link_id": linkID,
		"action":  action,
	}, out)
}

func (c *Client) RemoveTunnel(ctx context.Context, node *models.Node, linkID string, drain bool) error {
	path := "/v1/tunnels/" + linkID
	if drain {
		path += "?drain=true"
	}
	return c.doRequest(ctx, node, http.MethodDelete, path, nil, nil)
}

func (c *Client) TunnelStatus(ctx context.Context, node *models.Node) ([]AgentTunnelStatus, error) {
	var res struct {
		Tunnels []AgentTunnelStatus `json:"tunnels"`
	}
	if err := c.doRequest(ctx, node, http.MethodGet, "/v1/tunnels/status", nil, &res); err != nil {
		return nil, err
	}
	return res.Tunnels, nil
}

func (c *Client) TunnelLogs(ctx context.Context, node *models.Node, linkID string, since string) (json.RawMessage, error) {
	path := "/v1/tunnels/" + linkID + "/logs"
	if since != "" {
		path += "?since=" + since
	}
	var raw json.RawMessage
	if err := c.doRequest(ctx, node, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (c *Client) RunHostBenchmark(ctx context.Context, node *models.Node) (map[string]any, error) {
	var res map[string]any
	if err := c.doRequest(ctx, node, http.MethodPost, "/v1/benchmark/host", nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (c *Client) RunPathBenchmark(ctx context.Context, node *models.Node, targetAddr string, samples int) (map[string]any, error) {
	var res map[string]any
	if err := c.doRequest(ctx, node, http.MethodPost, "/v1/benchmark/path", map[string]any{
		"target_addr": targetAddr,
		"samples":     samples,
	}, &res); err != nil {
		return nil, err
	}
	return res, nil
}
