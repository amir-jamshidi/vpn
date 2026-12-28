package config

import (
	"strings"
	"testing"
)

func TestValidateProductionRejectsInsecureConfig(t *testing.T) {
	cfg := &Config{
		Environment:          "production",
		JWTSecret:            "change-me-in-production-32-bytes-minimum",
		AdminPassword:        "ChangeMe123!",
		AgentInsecureSkipTLS: true,
		AgentAllowHTTP:       true,
		CORSOrigins:          []string{"*"},
		PublicSubBaseURL:     "http://1.2.3.4:2096",
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected production config validation to fail")
	}
	for _, want := range []string{
		"JWT_SECRET",
		"ADMIN_PASSWORD",
		"AGENT_INSECURE_SKIP_TLS",
		"AGENT_ALLOW_HTTP",
		"AGENT_CA_CERT",
		"CORS_ORIGINS",
		"PUBLIC_SUB_BASE_URL",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("expected error to mention %s, got: %v", want, err)
		}
	}
}

func TestValidateProductionAcceptsHardenedConfig(t *testing.T) {
	cfg := &Config{
		Environment:         "production",
		JWTSecret:           "9f8e7d6c5b4a3928171605f4e3d2c1b0a9f8e7d6",
		AdminPassword:       "S3cure#Prod!Pass2026",
		AgentCACertPath:     "/certs/ca.crt",
		AgentClientCertPath: "/certs/control-plane.crt",
		AgentClientKeyPath:  "/certs/control-plane.key",
		CORSOrigins:         []string{"https://127.0.0.1:8080"},
		PublicSubBaseURL:    "https://203.0.113.10:2096",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid production config, got: %v", err)
	}
}
