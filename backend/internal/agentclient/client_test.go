package agentclient

import (
	"testing"

	"github.com/atlasvpn/backend/internal/config"
)

func TestNewRejectsProductionWithoutMTLS(t *testing.T) {
	if _, err := New(&config.Config{Environment: "production"}); err == nil {
		t.Fatal("expected error when mTLS certs are missing in production")
	}
	if _, err := New(&config.Config{
		Environment:          "production",
		AgentCACertPath:      "/tmp/ca.crt",
		AgentClientCertPath:  "/tmp/client.crt",
		AgentClientKeyPath:   "/tmp/client.key",
		AgentInsecureSkipTLS: true,
	}); err == nil {
		t.Fatal("expected error when AgentInsecureSkipTLS is true in production")
	}
}

func TestNewAllowsDevHTTPWhenExplicit(t *testing.T) {
	cli, err := New(&config.Config{Environment: "test", AgentAllowHTTP: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cli.useHTTPS {
		t.Fatal("expected HTTP mode in test config")
	}
}
