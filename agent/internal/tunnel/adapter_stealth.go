package tunnel

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

// StealthAdapter is an experimental lab-only authenticated encrypted-stream transport using ONLY
// standard audited primitives: RFC 7748 X25519 + RFC 5869 HKDF-SHA256 + RFC 8439 ChaCha20-Poly1305,
// with random frame padding and an operator-owned HTTP response for unauthenticated probes.
// Never uses a custom cipher and never claims Midos wire compatibility or undetectability.
type StealthAdapter struct{}

func init() {
	RegisterAdapter(&StealthAdapter{})
}

func (a *StealthAdapter) Name() string       { return "stealth" }
func (a *StealthAdapter) Experimental() bool { return true }
func (a *StealthAdapter) RequiresTLS() bool  { return false }

const (
	stealthMaxChunk = 16384
	stealthMaxPad   = 64
)

func (a *StealthAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if !spec.LabMode {
		return nil, errors.New("stealth transport is experimental and requires lab_mode=true")
	}
	if spec.LinkSecret == "" {
		return nil, errors.New("stealth transport requires link_secret for handshake authentication")
	}
	d := &net.Dialer{Timeout: DefaultHandshakeTimeout}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	conn, err := stealthHandshake(raw, true, spec.LinkSecret)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return conn, nil
}

func (a *StealthAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if !spec.LabMode {
		return nil, errors.New("stealth transport is experimental and requires lab_mode=true")
	}
	if spec.LinkSecret == "" {
		return nil, errors.New("stealth transport requires link_secret for handshake authentication")
	}
	rawLn, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return nil, err
	}
	ln := &chanListener{
		addr:   rawLn.Addr(),
		accept: make(chan net.Conn, 32),
		done:   make(chan struct{}),
		onClose: func() {
			_ = rawLn.Close()
		},
	}
	go func() {
		defer ln.Close()
		for {
			raw, err := rawLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				sc, err := stealthHandshake(c, false, spec.LinkSecret)
				if err != nil {
					// Return clean benign response to unauthenticated probe without leaking tunnel details
					_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nOK"))
					if tc, ok := c.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
					time.Sleep(15 * time.Millisecond)
					_ = c.Close()
					return
				}
				select {
				case ln.accept <- sc:
				case <-ln.done:
					_ = sc.Close()
				}
			}(raw)
		}
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	return ln, nil
}

// stealthHandshake executes X25519 ephemeral key exchange authenticated with HMAC-SHA256(linkSecret)
// and derives directional ChaCha20-Poly1305 AEAD keys via HKDF-SHA256.
func stealthHandshake(raw net.Conn, isClient bool, secret string) (net.Conn, error) {
	_ = raw.SetDeadline(time.Now().Add(DefaultHandshakeTimeout))
	defer raw.SetDeadline(time.Time{})

	curve := ecdh.X25519()
	priv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pubBytes := priv.PublicKey().Bytes() // 32 bytes

	macFn := func(roleTag string, pub []byte) []byte {
		m := hmac.New(sha256.New, []byte("atlas-stealth-v1:"+secret))
		m.Write([]byte(roleTag))
		m.Write(pub)
		return m.Sum(nil) // 32 bytes
	}

	var peerPubBytes []byte
	if isClient {
		msg := append(append([]byte(nil), pubBytes...), macFn("C", pubBytes)...)
		if _, err := raw.Write(msg); err != nil {
			return nil, err
		}
		var reply [64]byte
		if _, err := io.ReadFull(raw, reply[:]); err != nil {
			return nil, err
		}
		if !hmac.Equal(reply[32:], macFn("S", reply[:32])) {
			return nil, errors.New("stealth server auth failed")
		}
		peerPubBytes = reply[:32]
	} else {
		var req [64]byte
		if _, err := io.ReadFull(raw, req[:]); err != nil {
			return nil, err
		}
		if !hmac.Equal(req[32:], macFn("C", req[:32])) {
			return nil, errors.New("stealth client auth failed")
		}
		peerPubBytes = req[:32]
		reply := append(append([]byte(nil), pubBytes...), macFn("S", pubBytes)...)
		if _, err := raw.Write(reply); err != nil {
			return nil, err
		}
	}

	peerPub, err := curve.NewPublicKey(peerPubBytes)
	if err != nil {
		return nil, err
	}
	shared, err := priv.ECDH(peerPub)
	if err != nil {
		return nil, err
	}

	r := hkdf.New(sha256.New, shared, []byte("atlas-stealth-salt:"+secret), []byte("atlas-stealth-keys"))
	c2sKey := make([]byte, chacha20poly1305.KeySize)
	s2cKey := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(r, c2sKey); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, s2cKey); err != nil {
		return nil, err
	}

	var sendKey, recvKey []byte
	if isClient {
		sendKey, recvKey = c2sKey, s2cKey
	} else {
		sendKey, recvKey = s2cKey, c2sKey
	}
	sendAEAD, err := chacha20poly1305.New(sendKey)
	if err != nil {
		return nil, err
	}
	recvAEAD, err := chacha20poly1305.New(recvKey)
	if err != nil {
		return nil, err
	}

	return &aeadStreamConn{
		Conn:     raw,
		sendAEAD: sendAEAD,
		recvAEAD: recvAEAD,
	}, nil
}

type aeadStreamConn struct {
	net.Conn
	sendAEAD cipher.AEAD
	recvAEAD cipher.AEAD
	sendSeq  uint64
	recvSeq  uint64
	rmu      sync.Mutex
	wmu      sync.Mutex
	pending  []byte
}

func makeSeqNonce(seq uint64) []byte {
	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:12], seq)
	return nonce[:]
}

func (c *aeadStreamConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	total := 0
	for total < len(p) {
		end := total + stealthMaxChunk
		if end > len(p) {
			end = len(p)
		}
		chunk := p[total:end]
		var padByte [1]byte
		_, _ = rand.Read(padByte[:])
		padLen := int(padByte[0]) % (stealthMaxPad + 1)

		plain := make([]byte, 2+len(chunk)+padLen)
		binary.BigEndian.PutUint16(plain[0:2], uint16(len(chunk)))
		copy(plain[2:2+len(chunk)], chunk)
		if padLen > 0 {
			_, _ = rand.Read(plain[2+len(chunk):])
		}

		c.sendSeq++
		ct := c.sendAEAD.Seal(nil, makeSeqNonce(c.sendSeq), plain, nil)
		var hdr [2]byte
		binary.BigEndian.PutUint16(hdr[:], uint16(len(ct)))
		if _, err := c.Conn.Write(hdr[:]); err != nil {
			return total, err
		}
		if _, err := c.Conn.Write(ct); err != nil {
			return total, err
		}
		total = end
	}
	return total, nil
}

func (c *aeadStreamConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	var hdr [2]byte
	if _, err := io.ReadFull(c.Conn, hdr[:]); err != nil {
		return 0, err
	}
	ctLen := int(binary.BigEndian.Uint16(hdr[:]))
	if ctLen <= c.recvAEAD.Overhead() || ctLen > stealthMaxChunk+stealthMaxPad+64 {
		return 0, fmt.Errorf("invalid stealth frame size %d", ctLen)
	}
	ct := make([]byte, ctLen)
	if _, err := io.ReadFull(c.Conn, ct); err != nil {
		return 0, err
	}
	c.recvSeq++
	plain, err := c.recvAEAD.Open(nil, makeSeqNonce(c.recvSeq), ct, nil)
	if err != nil {
		return 0, fmt.Errorf("stealth decrypt failed: %w", err)
	}
	if len(plain) < 2 {
		return 0, errors.New("truncated stealth frame")
	}
	dataLen := int(binary.BigEndian.Uint16(plain[0:2]))
	if dataLen > len(plain)-2 {
		return 0, errors.New("invalid stealth payload length")
	}
	data := plain[2 : 2+dataLen]
	n := copy(p, data)
	if n < len(data) {
		c.pending = append([]byte(nil), data[n:]...)
	}
	return n, nil
}
