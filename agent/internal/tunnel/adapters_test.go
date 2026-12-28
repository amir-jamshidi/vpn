package tunnel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"runtime"
	"testing"
	"time"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port
}

func TestAllTenTransportAdaptersRegisteredAndRoundTrip(t *testing.T) {
	prod, exp := ListAdapters()
	if len(prod)+len(exp) != 10 {
		t.Fatalf("expected 10 registered adapters, got prod=%v exp=%v", prod, exp)
	}

	edgeTrust, exitTrust, _ := generateTestPKI(t)
	secret := "shared-transport-test-secret-32b!"

	cases := []struct {
		name    string
		udp     bool
		labMode bool
		compat  *TLSCompatConfig
	}{
		{name: "tls", compat: &TLSCompatConfig{Enabled: true, ClientHelloFragment: true, FragmentLength: 16, FragmentDelayMs: 1}},
		{name: "ws"},
		{name: "grpc"},
		{name: "tcp", labMode: true},
		{name: "quic", udp: true},
		{name: "kcp", udp: true},
		{name: "ssh"},
		{name: "stealth", labMode: true},
		{name: "dns_udp", udp: true, labMode: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adapter, ok := GetAdapter(tc.name)
			if !ok {
				t.Fatalf("adapter %s not registered", tc.name)
			}
			var port int
			if tc.udp {
				port = freeUDPPort(t)
			} else {
				port = freeTCPPort(t)
			}
			addr := fmt.Sprintf("127.0.0.1:%d", port)
			ep := EndpointSpec{ID: "ep-" + tc.name, Direction: ModeForward, PeerAddress: "127.0.0.1", Port: port, Transport: tc.name}
			srvSpec := LinkSpec{
				LinkID: "lk-" + tc.name, Revision: 1, LocalRole: RoleExit, LocalNodeID: "exit-1", PeerNodeID: "edge-1",
				LinkSecret: secret, LabMode: tc.labMode, TLSCompat: tc.compat,
			}
			cliSpec := LinkSpec{
				LinkID: "lk-" + tc.name, Revision: 1, LocalRole: RoleEdge, LocalNodeID: "edge-1", PeerNodeID: "exit-1",
				LinkSecret: secret, LabMode: tc.labMode, TLSCompat: tc.compat,
			}

			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()

			ln, err := adapter.Listen(ctx, addr, ep, srvSpec, exitTrust)
			if err != nil {
				t.Fatalf("listen %s failed: %v", tc.name, err)
			}
			defer ln.Close()

			errCh := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					errCh <- err
					return
				}
				defer conn.Close()
				if err := PerformCarrierHandshake(conn, false, srvSpec, ModeForward, adapter.RequiresTLS()); err != nil {
					errCh <- err
					return
				}
				buf := make([]byte, 64)
				n, err := conn.Read(buf)
				if err != nil {
					errCh <- err
					return
				}
				_, err = conn.Write(buf[:n])
				errCh <- err
			}()

			conn, err := adapter.Dial(ctx, addr, ep, cliSpec, edgeTrust)
			if err != nil {
				t.Fatalf("dial %s failed: %v", tc.name, err)
			}
			defer conn.Close()
			if err := PerformCarrierHandshake(conn, true, cliSpec, ModeForward, adapter.RequiresTLS()); err != nil {
				t.Fatalf("carrier handshake %s failed: %v", tc.name, err)
			}

			payload := []byte("atlas-transport-echo-" + tc.name)
			if _, err := conn.Write(payload); err != nil {
				t.Fatalf("write %s failed: %v", tc.name, err)
			}
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Fatalf("read %s failed: %v", tc.name, err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("echo mismatch for %s: got %q want %q", tc.name, got, payload)
			}
			if serr := <-errCh; serr != nil {
				t.Fatalf("server error for %s: %v", tc.name, serr)
			}
		})
	}

	// Verify DNS-UDP rejects port 53 to stay isolated from real resolvers
	dnsAdapter, _ := GetAdapter("dns_udp")
	if _, err := dnsAdapter.Listen(context.Background(), "127.0.0.1:53", EndpointSpec{Port: 53, Transport: "dns_udp"}, LinkSpec{LabMode: true}, nil); err == nil {
		t.Fatal("expected dns_udp to reject port 53")
	}

	// Verify ICMP rejects non-lab mode and reports clean unsupported error on non-Linux
	icmpAdapter, _ := GetAdapter("icmp")
	if _, err := icmpAdapter.Listen(context.Background(), "127.0.0.1:1001", EndpointSpec{Port: 1001, Transport: "icmp"}, LinkSpec{LabMode: false}, nil); err == nil {
		t.Fatal("expected icmp without lab_mode to be rejected")
	}
	if runtime.GOOS != "linux" {
		if _, err := icmpAdapter.Listen(context.Background(), "127.0.0.1:1001", EndpointSpec{Port: 1001, Transport: "icmp"}, LinkSpec{LabMode: true}, nil); err == nil {
			t.Fatal("expected icmp to return unsupported error on non-Linux host")
		}
	}

	// Verify Stealth unauthenticated HTTP probe gets benign 200 OK instead of leaking tunnel error
	stealthPort := freeTCPPort(t)
	stealthAddr := fmt.Sprintf("127.0.0.1:%d", stealthPort)
	stealthAdapter, _ := GetAdapter("stealth")
	sctx, scancel := context.WithCancel(context.Background())
	defer scancel()
	sln, err := stealthAdapter.Listen(sctx, stealthAddr, EndpointSpec{Port: stealthPort, Transport: "stealth"}, LinkSpec{LabMode: true, LinkSecret: secret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sln.Close()
	probeConn, err := net.DialTimeout("tcp", stealthAddr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer probeConn.Close()
	_, _ = probeConn.Write(bytes.Repeat([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"), 3))
	respBytes, _ := io.ReadAll(probeConn)
	if !bytes.Contains(respBytes, []byte("200 OK")) {
		t.Fatalf("expected benign 200 OK fallback on unauthenticated stealth probe, got %q", respBytes)
	}
}
