package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

const quicALPN = "atlas-tunnel-quic-v1"

// QUICAdapter implements mutual-TLS 1.3 QUIC carriers via github.com/quic-go/quic-go.
type QUICAdapter struct{}

func init() {
	RegisterAdapter(&QUICAdapter{})
}

func (a *QUICAdapter) Name() string       { return "quic" }
func (a *QUICAdapter) Experimental() bool { return false }
func (a *QUICAdapter) RequiresTLS() bool  { return true }

func (a *QUICAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if trust == nil {
		return nil, errors.New("quic transport requires mutual TLS trust bundle")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	tlsCfg := trust.ClientTLSConfig(host)
	tlsCfg.NextProtos = []string{quicALPN}

	qcfg := &quic.Config{
		HandshakeIdleTimeout: DefaultHandshakeTimeout,
		MaxIdleTimeout:       45 * time.Second,
		KeepAlivePeriod:      15 * time.Second,
	}
	qconn, err := quic.DialAddr(ctx, addr, tlsCfg, qcfg)
	if err != nil {
		return nil, fmt.Errorf("quic dial: %w", err)
	}
	st, err := qconn.OpenStreamSync(ctx)
	if err != nil {
		_ = qconn.CloseWithError(0, "stream open failed")
		return nil, fmt.Errorf("quic open carrier stream: %w", err)
	}
	return &quicStreamConn{qconn: qconn, stream: st}, nil
}

func (a *QUICAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if trust == nil {
		return nil, errors.New("quic transport requires mutual TLS trust bundle")
	}
	tlsCfg := trust.ServerTLSConfig()
	tlsCfg.NextProtos = []string{quicALPN}

	qcfg := &quic.Config{
		HandshakeIdleTimeout: DefaultHandshakeTimeout,
		MaxIdleTimeout:       45 * time.Second,
		KeepAlivePeriod:      15 * time.Second,
	}
	qln, err := quic.ListenAddr(bindAddr, tlsCfg, qcfg)
	if err != nil {
		return nil, fmt.Errorf("quic listen: %w", err)
	}

	ln := &chanListener{
		addr:   qln.Addr(),
		accept: make(chan net.Conn, 32),
		done:   make(chan struct{}),
		onClose: func() {
			_ = qln.Close()
		},
	}

	go func() {
		defer ln.Close()
		for {
			qconn, err := qln.Accept(ctx)
			if err != nil {
				return
			}
			go func(qc quic.Connection) {
				actx, cancel := context.WithTimeout(ctx, DefaultHandshakeTimeout)
				st, err := qc.AcceptStream(actx)
				cancel()
				if err != nil {
					_ = qc.CloseWithError(0, "accept stream failed")
					return
				}
				select {
				case ln.accept <- &quicStreamConn{qconn: qc, stream: st}:
				case <-ln.done:
					_ = qc.CloseWithError(0, "listener closed")
				}
			}(qconn)
		}
	}()

	return ln, nil
}

type quicStreamConn struct {
	qconn  quic.Connection
	stream quic.Stream
}

func (c *quicStreamConn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *quicStreamConn) Write(p []byte) (int, error) { return c.stream.Write(p) }
func (c *quicStreamConn) Close() error {
	_ = c.stream.Close()
	// Allow QUIC stream FIN + final buffered bytes to flush before closing connection
	go func(qc quic.Connection) {
		time.Sleep(50 * time.Millisecond)
		_ = qc.CloseWithError(0, "closed")
	}(c.qconn)
	return nil
}
func (c *quicStreamConn) LocalAddr() net.Addr                { return c.qconn.LocalAddr() }
func (c *quicStreamConn) RemoteAddr() net.Addr               { return c.qconn.RemoteAddr() }
func (c *quicStreamConn) SetDeadline(t time.Time) error      { return c.stream.SetDeadline(t) }
func (c *quicStreamConn) SetReadDeadline(t time.Time) error  { return c.stream.SetReadDeadline(t) }
func (c *quicStreamConn) SetWriteDeadline(t time.Time) error { return c.stream.SetWriteDeadline(t) }
func (c *quicStreamConn) ConnectionState() tls.ConnectionState {
	return c.qconn.ConnectionState().TLS
}
