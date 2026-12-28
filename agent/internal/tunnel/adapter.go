package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// TransportAdapter is the unified contract implemented by all 10 Atlas tunnel transports.
type TransportAdapter interface {
	Name() string
	Experimental() bool
	RequiresTLS() bool
	Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error)
	Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error)
}

var (
	adaptersMu sync.RWMutex
	adapters   = map[string]TransportAdapter{}
)

// RegisterAdapter registers a transport adapter by canonical name.
func RegisterAdapter(a TransportAdapter) {
	adaptersMu.Lock()
	defer adaptersMu.Unlock()
	adapters[a.Name()] = a
}

// GetAdapter retrieves a registered transport adapter.
func GetAdapter(name string) (TransportAdapter, bool) {
	adaptersMu.RLock()
	defer adaptersMu.RUnlock()
	a, ok := adapters[name]
	return a, ok
}

// ListAdapters returns production and experimental transport adapter names.
func ListAdapters() (production []string, experimental []string) {
	adaptersMu.RLock()
	defer adaptersMu.RUnlock()
	for name, a := range adapters {
		if a.Experimental() {
			experimental = append(experimental, name)
		} else {
			production = append(production, name)
		}
	}
	return production, experimental
}

// TLSAdapter is the baseline mutual-TLS 1.3 over TCP carrier adapter,
// with optional opt-in TLS compatibility profile (ClientHello fragmentation & padding).
type TLSAdapter struct{}

func init() {
	RegisterAdapter(&TLSAdapter{})
}

func (a *TLSAdapter) Name() string       { return "tls" }
func (a *TLSAdapter) Experimental() bool { return false }
func (a *TLSAdapter) RequiresTLS() bool  { return true }

func (a *TLSAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if trust == nil {
		return nil, errors.New("tls transport requires mutual TLS trust bundle")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: DefaultHandshakeTimeout, KeepAlive: 30 * time.Second}
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	var baseConn net.Conn = rawConn
	if spec.TLSCompat != nil && spec.TLSCompat.Enabled && spec.TLSCompat.ClientHelloFragment && spec.TLSCompat.FragmentLength > 0 {
		baseConn = &fragmentFirstWriteConn{
			Conn:      rawConn,
			chunkSize: spec.TLSCompat.FragmentLength,
			delay:     time.Duration(spec.TLSCompat.FragmentDelayMs) * time.Millisecond,
		}
	}

	tlsCfg := trust.ClientTLSConfig(host)
	tlsConn := tls.Client(baseConn, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("tls handshake: %w", err)
	}
	return tlsConn, nil
}

func (a *TLSAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if trust == nil {
		return nil, errors.New("tls transport requires mutual TLS trust bundle")
	}
	lc := net.ListenConfig{KeepAlive: 30 * time.Second}
	rawLn, err := lc.Listen(ctx, "tcp", bindAddr)
	if err != nil {
		return nil, err
	}
	tlsCfg := trust.ServerTLSConfig()
	return &tlsHandshakeListener{
		Listener: rawLn,
		tlsCfg:   tlsCfg,
	}, nil
}

// tlsHandshakeListener completes the TLS 1.3 handshake on Accept with a strict timeout.
type tlsHandshakeListener struct {
	net.Listener
	tlsCfg *tls.Config
}

func (l *tlsHandshakeListener) Accept() (net.Conn, error) {
	for {
		raw, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if tc, ok := raw.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		tc := tls.Server(raw, l.tlsCfg)
		_ = tc.SetDeadline(time.Now().Add(DefaultHandshakeTimeout))
		if err := tc.Handshake(); err != nil {
			_ = tc.Close()
			continue
		}
		_ = tc.SetDeadline(time.Time{})
		return tc, nil
	}
}

// fragmentFirstWriteConn splits only the first TLS ClientHello write into configured chunks with optional delay.
type fragmentFirstWriteConn struct {
	net.Conn
	chunkSize int
	delay     time.Duration
	done      bool
	mu        sync.Mutex
}

func (c *fragmentFirstWriteConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	first := !c.done
	if first {
		c.done = true
	}
	c.mu.Unlock()

	if !first || c.chunkSize <= 0 || len(p) <= c.chunkSize {
		return c.Conn.Write(p)
	}
	written := 0
	for written < len(p) {
		end := written + c.chunkSize
		if end > len(p) {
			end = len(p)
		}
		n, err := c.Conn.Write(p[written:end])
		written += n
		if err != nil {
			return written, err
		}
		if written < len(p) && c.delay > 0 {
			time.Sleep(c.delay)
		}
	}
	return written, nil
}

// WritePadding writes random padding bytes when TLS compatibility padding is enabled.
func WritePadding(w io.Writer, minBytes, maxBytes int) error {
	if maxBytes <= 0 || maxBytes < minBytes {
		return nil
	}
	n := minBytes
	if maxBytes > minBytes {
		var b [2]byte
		_, _ = rand.Read(b[:])
		n += int(uint16(b[0])<<8|uint16(b[1])) % (maxBytes - minBytes + 1)
	}
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	_, err := w.Write(buf)
	return err
}
