package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port                 string
	DatabaseURL          string
	RedisAddr            string
	RedisPassword        string
	JWTSecret            string
	JWTExpiry            time.Duration
	AdminUsername        string
	AdminPassword        string
	PublicSubBaseURL     string
	CORSOrigins          []string
	AgentCACertPath      string
	AgentClientCertPath  string
	AgentClientKeyPath   string
	AgentInsecureSkipTLS bool
	HealthCheckInterval  time.Duration
	TrafficPollInterval  time.Duration
}

func Load() *Config {
	return &Config{
		Port:                 getEnv("PORT", "8080"),
		DatabaseURL:          getEnv("DATABASE_URL", "postgres://atlasvpn:atlasvpn@localhost:5432/atlasvpn?sslmode=disable"),
		RedisAddr:            getEnv("REDIS_ADDR", "localhost:6379"),
		RedisPassword:        getEnv("REDIS_PASSWORD", ""),
		JWTSecret:            getEnv("JWT_SECRET", "change-me-in-production-32-bytes-minimum"),
		JWTExpiry:            time.Duration(getEnvInt("JWT_EXPIRY_HOURS", 24)) * time.Hour,
		AdminUsername:        getEnv("ADMIN_USERNAME", "admin"),
		AdminPassword:        getEnv("ADMIN_PASSWORD", "ChangeMe123!"),
		PublicSubBaseURL:     strings.TrimRight(getEnv("PUBLIC_SUB_BASE_URL", ""), "/"),
		CORSOrigins:          strings.Split(getEnv("CORS_ORIGINS", "*"), ","),
		AgentCACertPath:      getEnv("AGENT_CA_CERT", ""),
		AgentClientCertPath:  getEnv("AGENT_CLIENT_CERT", ""),
		AgentClientKeyPath:   getEnv("AGENT_CLIENT_KEY", ""),
		AgentInsecureSkipTLS: getEnvBool("AGENT_INSECURE_SKIP_TLS", false),
		HealthCheckInterval:  time.Duration(getEnvInt("HEALTH_CHECK_INTERVAL_SEC", 30)) * time.Second,
		TrafficPollInterval:  time.Duration(getEnvInt("TRAFFIC_POLL_INTERVAL_SEC", 30)) * time.Second,
	}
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
