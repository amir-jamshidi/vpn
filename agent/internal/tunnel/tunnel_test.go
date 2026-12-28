package tunnel

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

func generateTestPKI(t *testing.T) (edgeTrust, exitTrust, rogueTrust *TrustBundle) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "AtlasVPN-Link-Test-CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)

	issue := func(serial int64, cn string) *TrustBundle {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			DNSNames:     []string{cn, "localhost"},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &k.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyDER, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
		tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		return &TrustBundle{CACertPool: pool, Certificate: tlsCert, StrictMTLS: true}
	}

	return issue(2, "edge-node-1"), issue(3, "exit-node-1"), issue(4, "rogue-node-99")
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startEchoBackbone(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func waitUntil(t *testing.T, timeout time.Duration, fn func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func roundTripLoopback(port int, payload []byte) ([]byte, error) {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(payload); err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	return io.ReadAll(c)
}

func TestReverseLinkEndToEndAndIdentityRejection(t *testing.T) {
	edgeTrust, exitTrust, rogueTrust := generateTestPKI(t)
	backboneAddr, stopBackbone := startEchoBackbone(t)
	defer stopBackbone()

	carrierPort := freeTCPPort(t)
	loopbackPort := freeTCPPort(t)

	edgeSup := NewSupervisor(edgeTrust)
	defer edgeSup.Shutdown()
	exitSup := NewSupervisor(exitTrust)
	defer exitSup.Shutdown()

	linkID := "link-rev-1"
	secret := "per-link-secret-32-bytes-unique!"
	ep := EndpointSpec{ID: "ep-rev-0", Direction: ModeReverse, Position: 0, PeerAddress: "127.0.0.1", Port: carrierPort, Transport: "tls"}

	edgeSpec := LinkSpec{
		LinkID: linkID, Name: "rev-test", Revision: 1, LocalRole: RoleEdge,
		LocalNodeID: "edge-1", PeerNodeID: "exit-1", PeerExpectedCN: "exit-node-1",
		Mode: ModeReverse, Preset: PresetBalanced, CarrierCount: 2,
		LoopbackAddr: "127.0.0.1", LoopbackPort: loopbackPort, BindIP: "127.0.0.1",
		LinkSecret: secret, Endpoints: []EndpointSpec{ep},
	}
	exitSpec := LinkSpec{
		LinkID: linkID, Name: "rev-test", Revision: 1, LocalRole: RoleExit,
		LocalNodeID: "exit-1", PeerNodeID: "edge-1", PeerExpectedCN: "edge-node-1",
		Mode: ModeReverse, Preset: PresetBalanced, CarrierCount: 2,
		BackboneTarget: backboneAddr, LinkSecret: secret, Endpoints: []EndpointSpec{ep},
	}

	unsigned := edgeSpec
	unsigned.LinkSecret = ""
	if err := edgeSup.Prepare(unsigned); err == nil {
		t.Fatal("prepared a link without authentication")
	}
	unsigned = edgeSpec
	unsigned.PeerExpectedCN = ""
	if err := edgeSup.Prepare(unsigned); err == nil {
		t.Fatal("prepared a TLS link without an expected identity")
	}
	// Prepare listener (edge) first, then dialer (exit), then activate both
	if err := edgeSup.Prepare(edgeSpec); err != nil {
		t.Fatalf("edge prepare failed: %v", err)
	}
	// Identical retry at same revision must succeed
	if err := edgeSup.Prepare(edgeSpec); err != nil {
		t.Fatalf("idempotent edge prepare retry failed: %v", err)
	}
	// Conflicting payload at same revision must fail
	badSpec := edgeSpec
	badSpec.CarrierCount = 4
	if err := edgeSup.Prepare(badSpec); err == nil {
		t.Fatal("expected conflicting payload at same revision to fail")
	}

	if err := exitSup.Prepare(exitSpec); err != nil {
		t.Fatalf("exit prepare failed: %v", err)
	}
	waitUntil(t, 5*time.Second, func() bool {
		st := edgeSup.Status()
		return len(st) == 1 && st[0].LiveCarriers >= 1
	}, "staged carrier")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := edgeSup.TestRevision(ctx, linkID, 2); err == nil {
		t.Fatal("verified an unknown revision")
	}
	if status, err := edgeSup.TestRevision(ctx, linkID, 1); err != nil || !status[ModeReverse].Healthy {
		t.Fatalf("staged probe failed: %+v %v", status, err)
	}
	if got, _ := roundTripLoopback(loopbackPort, []byte("staged")); len(got) > 0 {
		t.Fatal("staged revision carried user traffic")
	}
	if err := edgeSup.Activate(linkID, 1); err != nil {
		t.Fatal(err)
	}
	if err := exitSup.Activate(linkID, 1); err != nil {
		t.Fatal(err)
	}

	// Wait for reverse carriers to connect (exit -> edge)
	waitUntil(t, 5*time.Second, func() bool {
		st := edgeSup.Status()
		return len(st) == 1 && st[0].LiveCarriers >= 2
	}, "reverse carriers connected")

	// Traffic initiated from edge loopback reaches exit echo backbone (transparent half-close preserved)
	msg := []byte("hello-through-reverse-tls-carrier")
	got, err := roundTripLoopback(loopbackPort, msg)
	if err != nil {
		t.Fatalf("loopback roundtrip failed: %v", err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("payload mismatch: got %q want %q", got, msg)
	}

	// Rogue node under same trusted CA must be rejected by PeerExpectedCN check!
	tlsAdapter, _ := GetAdapter("tls")
	rogueConn, err := tlsAdapter.Dial(context.Background(), fmt.Sprintf("127.0.0.1:%d", carrierPort), ep, exitSpec, rogueTrust)
	if err == nil {
		// Dial TLS succeeded because same CA, now carrier handshake MUST reject rogue identity!
		err = PerformCarrierHandshake(rogueConn, true, exitSpec, ModeReverse, true)
		_ = rogueConn.Close()
		if err == nil {
			t.Fatal("expected rogue cert with wrong CN to be rejected by carrier handshake")
		}
	}

	// Kill switch must immediately stop listeners and prevent new traffic
	edgeSup.SetKillSwitch(true)
	if _, err := roundTripLoopback(loopbackPort, msg); err == nil {
		t.Fatal("expected loopback to fail closed after kill switch")
	}
}

func TestForwardLinkBlockedReaderIsolation(t *testing.T) {
	edgeTrust, exitTrust, _ := generateTestPKI(t)

	// Identify the stalled stream by its first byte. Probes and concurrent
	// streams may arrive at the backbone in any order.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	stalled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				var first [1]byte
				if _, err := io.ReadFull(nc, first[:]); err != nil {
					return // reachability probe
				}
				if first[0] == 'X' {
					close(stalled)
					<-release
					return
				}
				_, _ = nc.Write(first[:])
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()

	carrierPort := freeTCPPort(t)
	loopbackPort := freeTCPPort(t)
	edgeSup := NewSupervisor(edgeTrust)
	defer edgeSup.Shutdown()
	exitSup := NewSupervisor(exitTrust)
	defer exitSup.Shutdown()

	ep := EndpointSpec{ID: "ep-fwd-0", Direction: ModeForward, Position: 0, PeerAddress: "127.0.0.1", Port: carrierPort, Transport: "tls"}
	edgeSpec := LinkSpec{
		LinkID: "link-fwd-stall", Name: "fwd-stall", Revision: 1, LocalRole: RoleEdge,
		LocalNodeID: "edge-1", PeerNodeID: "exit-1", PeerExpectedCN: "exit-node-1", LinkSecret: "per-link-secret-32-bytes-unique!", Mode: ModeForward, Preset: PresetLowLatency,
		CarrierCount: 1, LoopbackAddr: "127.0.0.1", LoopbackPort: loopbackPort,
		StallTimeoutSec: 1, Endpoints: []EndpointSpec{ep},
	}
	exitSpec := LinkSpec{
		LinkID: "link-fwd-stall", Name: "fwd-stall", Revision: 1, LocalRole: RoleExit,
		LocalNodeID: "exit-1", PeerNodeID: "edge-1", PeerExpectedCN: "edge-node-1", LinkSecret: "per-link-secret-32-bytes-unique!", Mode: ModeForward, Preset: PresetLowLatency,
		CarrierCount: 1, BackboneTarget: ln.Addr().String(), BindIP: "127.0.0.1",
		StallTimeoutSec: 1, Endpoints: []EndpointSpec{ep},
	}

	if err := exitSup.Prepare(exitSpec); err != nil {
		t.Fatal(err)
	}
	if err := edgeSup.Prepare(edgeSpec); err != nil {
		t.Fatal(err)
	}
	_ = exitSup.Activate("link-fwd-stall", 1)
	_ = edgeSup.Activate("link-fwd-stall", 1)

	waitUntil(t, 5*time.Second, func() bool {
		st := edgeSup.Status()
		return len(st) == 1 && st[0].LiveCarriers == 1 && st[0].RedundancyState == "single_healthy"
	}, "forward carrier verified")

	// Open stalled stream and keep writing to trigger backpressure
	stalledConn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", loopbackPort))
	if err != nil {
		t.Fatal(err)
	}
	defer stalledConn.Close()
	go func() {
		chunk := bytes.Repeat([]byte("X"), 64*1024)
		for i := 0; i < 64; i++ {
			if _, err := stalledConn.Write(chunk); err != nil {
				return
			}
		}
	}()

	select {
	case <-stalled:
	case <-time.After(3 * time.Second):
		t.Fatal("stalled stream did not reach the backbone")
	}
	// Both streams must make use of the same carrier.
	got, err := roundTripLoopback(loopbackPort, []byte("concurrent-healthy-stream"))
	if err != nil {
		t.Fatalf("concurrent stream failed while another stream was blocked: %v", err)
	}
	if string(got) != "concurrent-healthy-stream" {
		t.Fatalf("unexpected concurrent payload: %q", got)
	}
}

func TestAutomaticModeLocalFailoverAndDegradedRedundancy(t *testing.T) {
	edgeTrust, exitTrust, _ := generateTestPKI(t)
	backboneAddr, stopBackbone := startEchoBackbone(t)
	defer stopBackbone()

	fwdPort := freeTCPPort(t)
	revPort := freeTCPPort(t)
	loopbackPort := freeTCPPort(t)

	edgeSup := NewSupervisor(edgeTrust)
	defer edgeSup.Shutdown()
	exitSup := NewSupervisor(exitTrust)
	defer exitSup.Shutdown()

	linkID := "link-auto-1"
	eps := []EndpointSpec{
		{ID: "ep-fwd", Direction: ModeForward, Position: 0, PeerAddress: "127.0.0.1", Port: fwdPort, Transport: "tls"},
		{ID: "ep-rev", Direction: ModeReverse, Position: 0, PeerAddress: "127.0.0.1", Port: revPort, Transport: "tls"},
	}

	edgeSpec := LinkSpec{
		LinkID: linkID, Name: "auto-test", Revision: 1, LocalRole: RoleEdge,
		LocalNodeID: "edge-1", PeerNodeID: "exit-1", PeerExpectedCN: "exit-node-1", LinkSecret: "per-link-secret-32-bytes-unique!", Mode: ModeAutomatic, Preset: PresetBalanced,
		CarrierCount: 2, LoopbackAddr: "127.0.0.1", LoopbackPort: loopbackPort, BindIP: "127.0.0.1",
		Endpoints: eps, ProbeIntervalMs: 150, ProbeTimeoutMs: 500, EvidenceTTLMs: 1200,
	}
	exitSpec := LinkSpec{
		LinkID: linkID, Name: "auto-test", Revision: 1, LocalRole: RoleExit,
		LocalNodeID: "exit-1", PeerNodeID: "edge-1", PeerExpectedCN: "edge-node-1", LinkSecret: "per-link-secret-32-bytes-unique!", Mode: ModeAutomatic, Preset: PresetBalanced,
		CarrierCount: 2, BackboneTarget: backboneAddr, BindIP: "127.0.0.1",
		Endpoints: eps, ProbeIntervalMs: 150, ProbeTimeoutMs: 500, EvidenceTTLMs: 1200,
	}

	if err := exitSup.Prepare(exitSpec); err != nil {
		t.Fatal(err)
	}
	if err := edgeSup.Prepare(edgeSpec); err != nil {
		t.Fatal(err)
	}
	_ = exitSup.Activate(linkID, 1)
	_ = edgeSup.Activate(linkID, 1)

	// Wait for BOTH directions to become healthy
	waitUntil(t, 5*time.Second, func() bool {
		st := edgeSup.Status()
		return len(st) == 1 && st[0].RedundancyState == "both_healthy"
	}, "automatic mode both_healthy")

	initialDir := edgeSup.Status()[0].ActiveDirection
	if initialDir != ModeForward && initialDir != ModeReverse {
		t.Fatalf("expected active direction forward or reverse, got %q", initialDir)
	}

	// Verify traffic works before fault injection
	got, err := roundTripLoopback(loopbackPort, []byte("before-failover"))
	if err != nil || string(got) != "before-failover" {
		t.Fatalf("pre-failover traffic failed: %v %q (edgeLogs=%+v exitLogs=%+v)", err, got, edgeSup.Logs(linkID, time.Time{}), exitSup.Logs(linkID, time.Time{}))
	}

	// Fault injection: kill the currently active direction pool on the edge
	edgeSup.mu.Lock()
	ml := edgeSup.active[linkID]
	edgeSup.mu.Unlock()
	if initialDir == ModeForward {
		ml.forwardPool.Close()
	} else {
		ml.reversePool.Close()
	}

	// Edge must switch locally to surviving direction and report degraded_redundancy
	expectedNewDir := ModeReverse
	if initialDir == ModeReverse {
		expectedNewDir = ModeForward
	}
	waitUntil(t, 4*time.Second, func() bool {
		st := edgeSup.Status()[0]
		return st.ActiveDirection == expectedNewDir && st.RedundancyState == "degraded_redundancy" && st.SwitchCount >= 1
	}, "local failover to standby direction")

	// New request through the exact same loopback port MUST succeed without backend round-trip!
	got2, err := roundTripLoopback(loopbackPort, []byte("after-local-failover"))
	if err != nil || string(got2) != "after-local-failover" {
		t.Fatalf("post-failover traffic failed: %v %q (status=%+v, logs=%+v)", err, got2, edgeSup.Status(), edgeSup.Logs(linkID, time.Time{}))
	}

	// Offline lease expiry must stop both pools and fail closed
	edgeSup.EnforceOfflineLease()
	if _, err := roundTripLoopback(loopbackPort, []byte("after-lease-expiry")); err == nil {
		t.Fatal("expected traffic to fail closed after offline lease expiry")
	}
}

func TestProxyProtoV2AndUDPFraming(t *testing.T) {
	hdr, err := EncodeProxyProtoV2(
		&net.TCPAddr{IP: net.ParseIP("203.0.113.5"), Port: 54321},
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8080},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(hdr) != 28 || hdr[12] != 0x21 || hdr[13] != 0x11 {
		t.Fatalf("unexpected PROXY v2 IPv4 header: len=%d bytes=%x", len(hdr), hdr)
	}

	var buf bytes.Buffer
	if err := WriteUDPFrame(&buf, []byte("pkt-1")); err != nil {
		t.Fatal(err)
	}
	if err := WriteUDPFrame(&buf, []byte("pkt-two")); err != nil {
		t.Fatal(err)
	}
	p1, err := ReadUDPFrame(&buf)
	if err != nil || string(p1) != "pkt-1" {
		t.Fatalf("expected pkt-1, got %q (%v)", p1, err)
	}
	p2, err := ReadUDPFrame(&buf)
	if err != nil || string(p2) != "pkt-two" {
		t.Fatalf("expected pkt-two, got %q (%v)", p2, err)
	}
}

func TestPoolProbeRecovery(t *testing.T) {
	p := new(CarrierPool)
	for i := 0; i < AutoFailureThresh; i++ {
		p.recordProbeResult(false, 0, io.EOF)
	}
	if p.healthy {
		t.Fatal("startup failure marked pool healthy")
	}
	p.recordProbeResult(true, 10, nil)
	if !p.healthy {
		t.Fatal("first verified probe did not make pool available")
	}
	for i := 0; i < AutoFailureThresh; i++ {
		p.recordProbeResult(false, 0, io.EOF)
	}
	if p.healthy {
		t.Fatal("failed pool still healthy")
	}
	for i := 1; i <= AutoRecoveryThresh; i++ {
		p.recordProbeResult(true, 10, nil)
		if p.healthy != (i == AutoRecoveryThresh) {
			t.Fatalf("wrong health after %d recovery probes", i)
		}
	}
}

func TestPeerIdentityRequiresTLSState(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if err := VerifyPeerTLSIdentity(a, "expected-peer"); err == nil {
		t.Fatal("accepted a peer without TLS state")
	}
}
