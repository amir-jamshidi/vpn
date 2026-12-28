package tunnel

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const (
	handshakeMagic   = "ATLS1"
	maxHandshakeSize = 4096
)

// CarrierHello is exchanged immediately after transport connection establishment,
// BEFORE smux session setup, binding every carrier to one approved link, role, direction, and generation.
type CarrierHello struct {
	Magic      string `json:"magic"`
	LinkID     string `json:"link_id"`
	Revision   int64  `json:"revision"`
	Direction  string `json:"direction"` // "forward" | "reverse"
	Role       string `json:"role"`      // "iran_edge" | "foreign_exit"
	NodeID     string `json:"node_id"`
	PeerNodeID string `json:"peer_node_id"`
	Nonce      string `json:"nonce"`
	MAC        string `json:"mac,omitempty"`
}

func computeHelloMAC(secret string, h CarrierHello) string {
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte("atlas-carrier-v1:"+secret))
	mac.Write([]byte(h.Magic))
	mac.Write([]byte("|" + h.LinkID))
	mac.Write([]byte(fmt.Sprintf("|%d", h.Revision)))
	mac.Write([]byte("|" + h.Direction))
	mac.Write([]byte("|" + h.Role))
	mac.Write([]byte("|" + h.NodeID))
	mac.Write([]byte("|" + h.PeerNodeID))
	mac.Write([]byte("|" + h.Nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func randomNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeFramedJSON(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > maxHandshakeSize {
		return errors.New("handshake frame too large")
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(raw)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func readFramedJSON(r io.Reader, out any) error {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n == 0 || n > maxHandshakeSize {
		return fmt.Errorf("invalid handshake frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, out)
}

// VerifyPeerTLSIdentity validates the peer TLS certificate chain and optional expected CN/SAN.
func VerifyPeerTLSIdentity(conn net.Conn, expectedCN string) error {
	type tlsConn interface {
		ConnectionState() tls.ConnectionState
	}
	tc, ok := conn.(tlsConn)
	if !ok {
		return errors.New("required TLS connection state is unavailable")
	}
	st := tc.ConnectionState()
	if !st.HandshakeComplete {
		return errors.New("tls handshake incomplete")
	}
	if st.Version < tls.VersionTLS13 {
		return fmt.Errorf("tls version 0x%x below required TLS 1.3", st.Version)
	}
	if len(st.VerifiedChains) == 0 || len(st.PeerCertificates) == 0 {
		return errors.New("peer presented no verified certificate chain")
	}
	if expectedCN != "" {
		leaf := st.PeerCertificates[0]
		matched := strings.EqualFold(leaf.Subject.CommonName, expectedCN)
		if !matched {
			for _, dns := range leaf.DNSNames {
				if strings.EqualFold(dns, expectedCN) {
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, ip := range leaf.IPAddresses {
				if strings.EqualFold(ip.String(), expectedCN) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return fmt.Errorf("peer certificate identity %q does not match expected %q", leaf.Subject.CommonName, expectedCN)
		}
	}
	return nil
}

// PerformCarrierHandshake executes mutual link/role/generation/identity verification on a carrier conn.
// Both dialer and listener call this; dialer sends first, listener validates and replies.
func PerformCarrierHandshake(conn net.Conn, isDialer bool, spec LinkSpec, direction string, requireTLS bool) error {
	_ = conn.SetDeadline(time.Now().Add(DefaultHandshakeTimeout))
	defer conn.SetDeadline(time.Time{})

	if requireTLS {
		if err := VerifyPeerTLSIdentity(conn, spec.PeerExpectedCN); err != nil {
			return fmt.Errorf("identity check failed: %w", err)
		}
	}

	expectedPeerRole := RoleExit
	if spec.LocalRole == RoleExit {
		expectedPeerRole = RoleEdge
	}

	localHello := CarrierHello{
		Magic:      handshakeMagic,
		LinkID:     spec.LinkID,
		Revision:   spec.Revision,
		Direction:  direction,
		Role:       spec.LocalRole,
		NodeID:     spec.LocalNodeID,
		PeerNodeID: spec.PeerNodeID,
		Nonce:      randomNonce(),
	}
	localHello.MAC = computeHelloMAC(spec.LinkSecret, localHello)

	var remoteHello CarrierHello
	if isDialer {
		if err := writeFramedJSON(conn, localHello); err != nil {
			return fmt.Errorf("write carrier hello: %w", err)
		}
		if err := readFramedJSON(conn, &remoteHello); err != nil {
			return fmt.Errorf("read carrier hello ack: %w", err)
		}
	} else {
		if err := readFramedJSON(conn, &remoteHello); err != nil {
			return fmt.Errorf("read carrier hello: %w", err)
		}
		if err := validateRemoteHello(remoteHello, spec, direction, expectedPeerRole); err != nil {
			return err
		}
		if err := writeFramedJSON(conn, localHello); err != nil {
			return fmt.Errorf("write carrier hello ack: %w", err)
		}
		return nil
	}

	return validateRemoteHello(remoteHello, spec, direction, expectedPeerRole)
}

func validateRemoteHello(h CarrierHello, spec LinkSpec, direction, expectedPeerRole string) error {
	if h.Magic != handshakeMagic {
		return errors.New("invalid carrier handshake magic")
	}
	if h.LinkID != spec.LinkID {
		return fmt.Errorf("carrier link_id mismatch: got %s want %s", h.LinkID, spec.LinkID)
	}
	if h.Revision != spec.Revision {
		return fmt.Errorf("carrier revision mismatch: got %d want %d", h.Revision, spec.Revision)
	}
	if h.Direction != direction {
		return fmt.Errorf("carrier direction mismatch: got %s want %s", h.Direction, direction)
	}
	if h.Role != expectedPeerRole {
		return fmt.Errorf("carrier peer role mismatch: got %s want %s", h.Role, expectedPeerRole)
	}
	if spec.PeerNodeID != "" && h.NodeID != spec.PeerNodeID {
		return fmt.Errorf("carrier peer node_id mismatch: got %s want %s", h.NodeID, spec.PeerNodeID)
	}
	if spec.LocalNodeID != "" && h.PeerNodeID != spec.LocalNodeID {
		return fmt.Errorf("carrier intended local node_id mismatch")
	}
	if spec.LinkSecret != "" {
		wantMAC := computeHelloMAC(spec.LinkSecret, h)
		if !hmac.Equal([]byte(h.MAC), []byte(wantMAC)) {
			return errors.New("carrier link authentication MAC mismatch")
		}
	}
	return nil
}
