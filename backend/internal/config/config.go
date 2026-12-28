package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Environment                  string // "production" | "development" | "test"
	Port                         string
	DatabaseURL                  string
	RedisAddr                    string
	RedisPassword                string
	JWTSecret                    string
	JWTExpiry                    time.Duration
	AdminUsername                string
	AdminPassword                string
	PublicSubBaseURL             string
	CORSOrigins                  []string
	TrustedProxies               []string
	CookieSecure                 bool
	AdminMFARequired             bool
	AllowBackupExport            bool
	AgentCACertPath              string
	AgentClientCertPath          string
	AgentClientKeyPath           string
	AgentInsecureSkipTLS         bool
	AgentAllowHTTP               bool
	HealthCheckInterval          time.Duration
	TrafficPollInterval          time.Duration
	RateLimitLoginPerMin         int
	RateLimitSubPerMin           int
	EnableWorkerLoops            bool
	WorkerInstanceID             string
	EnableTunnelLinks            bool
	EnableAutomaticTunnels       bool
	EnableExperimentalTransports bool
	EnableKernelLinks            bool
	EnableProxyProtoV2           bool
	AllowedWebhookHosts          []string
}

func Load() *Config {
	env := strings.ToLower(getEnv("ATLAS_ENV", "production"))
	host, _ := os.Hostname()
	if host == "" {
		host = "control-plane"
	}

	rawCORS := getEnv("CORS_ORIGINS", "")
	var corsOrigins []string
	if rawCORS != "" {
		for _, part := range strings.Split(rawCORS, ",") {
			if s := strings.TrimSpace(part); s != "" {
				corsOrigins = append(corsOrigins, s)
			}
		}
	} else if env != "production" {
		corsOrigins = []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost:8080"}
	}

	var trustedProxies []string
	for _, part := range strings.Split(getEnv("TRUSTED_PROXIES", "127.0.0.1,::1,172.16.0.0/12,10.0.0.0/8"), ",") {
		if s := strings.TrimSpace(part); s != "" {
			trustedProxies = append(trustedProxies, s)
		}
	}

	defaultExpiryHours := 8
	if env != "production" {
		defaultExpiryHours = 24
	}

	return &Config{
		Environment:                  env,
		Port:                         getEnv("PORT", "8080"),
		DatabaseURL:                  getEnv("DATABASE_URL", "postgres://atlasvpn:atlasvpn@localhost:5432/atlasvpn?sslmode=disable"),
		RedisAddr:                    getEnv("REDIS_ADDR", "localhost:6379"),
		RedisPassword:                getEnv("REDIS_PASSWORD", ""),
		JWTSecret:                    getEnv("JWT_SECRET", ""),
		JWTExpiry:                    time.Duration(getEnvInt("JWT_EXPIRY_HOURS", defaultExpiryHours)) * time.Hour,
		AdminUsername:                getEnv("ADMIN_USERNAME", "admin"),
		AdminPassword:                getEnv("ADMIN_PASSWORD", ""),
		PublicSubBaseURL:             strings.TrimRight(getEnv("PUBLIC_SUB_BASE_URL", ""), "/"),
		CORSOrigins:                  corsOrigins,
		TrustedProxies:               trustedProxies,
		CookieSecure:                 getEnvBool("COOKIE_SECURE", env == "production"),
		AdminMFARequired:             getEnvBool("ADMIN_MFA_REQUIRED", false),
		AllowBackupExport:            getEnvBool("ALLOW_LEGACY_BACKUP_EXPORT", false),
		AgentCACertPath:              getEnv("AGENT_CA_CERT", ""),
		AgentClientCertPath:          getEnv("AGENT_CLIENT_CERT", ""),
		AgentClientKeyPath:           getEnv("AGENT_CLIENT_KEY", ""),
		AgentInsecureSkipTLS:         getEnvBool("AGENT_INSECURE_SKIP_TLS", false),
		AgentAllowHTTP:               getEnvBool("AGENT_ALLOW_HTTP", env != "production"),
		HealthCheckInterval:          time.Duration(getEnvInt("HEALTH_CHECK_INTERVAL_SEC", 30)) * time.Second,
		TrafficPollInterval:          time.Duration(getEnvInt("TRAFFIC_POLL_INTERVAL_SEC", 30)) * time.Second,
		RateLimitLoginPerMin:         getEnvInt("RATE_LIMIT_LOGIN_PER_MIN", 5),
		RateLimitSubPerMin:           getEnvInt("RATE_LIMIT_SUB_PER_MIN", 60),
		EnableWorkerLoops:            getEnvBool("ENABLE_WORKERS", true),
		WorkerInstanceID:             getEnv("WORKER_INSTANCE_ID", fmt.Sprintf("%s-%d", host, os.Getpid())),
		EnableTunnelLinks:            getEnvBool("ENABLE_TUNNEL_LINKS", false),
		EnableAutomaticTunnels:       getEnvBool("ENABLE_AUTOMATIC_TUNNELS", false),
		EnableExperimentalTransports: getEnvBool("ENABLE_EXPERIMENTAL_TRANSPORTS", false),
		EnableKernelLinks:            getEnvBool("ENABLE_KERNEL_LINKS", false),
		EnableProxyProtoV2:           getEnvBool("ENABLE_PROXY_PROTO_V2", false),
		AllowedWebhookHosts:          splitCSV(getEnv("ALLOWED_WEBHOOK_HOSTS", "")),
	}
}

func splitCSV(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (c *Config) IsProduction() bool {
	return c.Environment == "" || c.Environment == "production"
}

// Validate enforces P0-02 and P0-03 security invariants before the server starts.
func (c *Config) Validate() error {
	var errs []string

	if isPlaceholderSecret(c.JWTSecret) || len(c.JWTSecret) < 32 {
		if c.IsProduction() {
			errs = append(errs, "JWT_SECRET must be at least 32 non-placeholder characters in production")
		} else if c.JWTSecret == "" {
			c.JWTSecret = "dev-only-non-production-jwt-secret-32b!"
		}
	}

	if c.IsProduction() {
		if c.AdminPassword != "" && (isPlaceholderSecret(c.AdminPassword) || len(c.AdminPassword) < 12) {
			errs = append(errs, "ADMIN_PASSWORD must be at least 12 non-placeholder characters in production")
		}
		if c.AgentInsecureSkipTLS {
			errs = append(errs, "AGENT_INSECURE_SKIP_TLS=true is forbidden in production")
		}
		if c.AgentAllowHTTP {
			errs = append(errs, "AGENT_ALLOW_HTTP=true is forbidden in production; configure mTLS certificates")
		}
		if c.AgentCACertPath == "" || c.AgentClientCertPath == "" || c.AgentClientKeyPath == "" {
			errs = append(errs, "AGENT_CA_CERT, AGENT_CLIENT_CERT, and AGENT_CLIENT_KEY are required in production")
		}
		for _, o := range c.CORSOrigins {
			if o == "*" {
				errs = append(errs, "wildcard CORS_ORIGINS='*' is forbidden in production")
				break
			}
		}
		if c.PublicSubBaseURL != "" {
			if err := ValidatePublicBaseURL(c.PublicSubBaseURL, true); err != nil {
				errs = append(errs, "PUBLIC_SUB_BASE_URL: "+err.Error())
			}
		}
	} else if c.PublicSubBaseURL != "" {
		if err := ValidatePublicBaseURL(c.PublicSubBaseURL, false); err != nil {
			errs = append(errs, "PUBLIC_SUB_BASE_URL: "+err.Error())
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// ValidatePublicBaseURL validates a canonical public subscription base URL.
func ValidatePublicBaseURL(raw string, requireHTTPS bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Hostname() == "" {
		return errors.New("missing hostname or IP")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must not contain userinfo, query, or fragment")
	}
	if requireHTTPS {
		if u.Scheme != "https" {
			return errors.New("must use https scheme in production")
		}
	} else if u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("scheme must be https or http")
	}
	return nil
}

func isPlaceholderSecret(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return true
	}
	placeholders := []string{
		"change-me",
		"change_me",
		"changeme",
		"example",
		"placeholder",
		"secret123",
		"password123",
		"atlasvpn",
	}
	for _, p := range placeholders {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}
