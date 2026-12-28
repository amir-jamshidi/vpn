package agentclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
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
			Timeout: 12 * time.Second,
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
	OK                bool    `json:"ok"`
	XrayRunning       bool    `json:"xray_running"`
	Killed            bool    `json:"killed"`
	AppliedRevision   int64   `json:"applied_revision,omitempty"`
	EpochID           string  `json:"epoch_id,omitempty"`
	CPUPercent        float64 `json:"cpu_percent"`
	RAMPercent        float64 `json:"ram_percent"`
	DiskPercent       float64 `json:"disk_percent"`
	UptimeSeconds     int64   `json:"uptime_seconds"`
	ActiveConnections int     `json:"active_connections"`
	TunnelOK          bool    `json:"tunnel_ok"`
	TunnelLatencyMs   int     `json:"tunnel_latency_ms"`
	TunnelError       string  `json:"tunnel_error,omitempty"`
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
	return fmt.Sprintf("%s://%s:%d", scheme, node.PublicIP, node.AgentPort)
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
