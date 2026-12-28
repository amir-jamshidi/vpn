package agentclient

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atlasvpn/backend/internal/models"
)

func TestReaddressVerifiesCertificateWithoutSendingToken(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("identity check sent an HTTP request") }))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	client := &Client{useHTTPS: true, httpClient: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}}}}
	sum := sha256.Sum256(srv.Certificate().Raw)
	node := &models.Node{AgentPort: srv.Listener.Addr().(*net.TCPAddr).Port, AgentToken: "test", HostFingerprint: fmt.Sprintf("sha256:%x", sum[:16])}
	if err := client.VerifyReaddress(context.Background(), node, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	node.HostFingerprint = "different"
	if err := client.VerifyReaddress(context.Background(), node, "127.0.0.1"); err == nil {
		t.Fatal("mismatched certificate accepted")
	}
}
