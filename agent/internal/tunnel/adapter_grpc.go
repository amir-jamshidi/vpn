package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

const grpcMaxMessageBytes = 256 * 1024

type grpcOptions struct {
	ServiceName string `json:"service_name,omitempty"`
}

func parseGRPCOptions(raw json.RawMessage) grpcOptions {
	var o grpcOptions
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	if o.ServiceName == "" {
		o.ServiceName = "atlas.tunnel.v1.Carrier/Stream"
	}
	if !strings.HasPrefix(o.ServiceName, "/") {
		o.ServiceName = "/" + o.ServiceName
	}
	return o
}

// GRPCAdapter implements bidirectional HTTP/2 gRPC-framed streaming over mutual TLS 1.3
// with strict message length limits, flow control, and clean cancellation.
type GRPCAdapter struct{}

func init() {
	RegisterAdapter(&GRPCAdapter{})
}

func (a *GRPCAdapter) Name() string       { return "grpc" }
func (a *GRPCAdapter) Experimental() bool { return false }
func (a *GRPCAdapter) RequiresTLS() bool  { return true }

func (a *GRPCAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if trust == nil {
		return nil, errors.New("grpc transport requires mutual TLS trust bundle")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	opts := parseGRPCOptions(ep.Options)

	tlsCfg := trust.ClientTLSConfig(host)
	tlsCfg.NextProtos = []string{"h2"}

	var savedState tls.ConnectionState
	var localAddr, remoteAddr net.Addr
	tr := &http2.Transport{
		TLSClientConfig: tlsCfg,
		DialTLSContext: func(dctx context.Context, network, dialAddr string, cfg *tls.Config) (net.Conn, error) {
			d := &net.Dialer{Timeout: DefaultHandshakeTimeout}
			raw, err := d.DialContext(dctx, network, dialAddr)
			if err != nil {
				return nil, err
			}
			tc := tls.Client(raw, cfg)
			if err := tc.HandshakeContext(dctx); err != nil {
				_ = raw.Close()
				return nil, err
			}
			savedState = tc.ConnectionState()
			localAddr = tc.LocalAddr()
			remoteAddr = tc.RemoteAddr()
			return tc, nil
		},
	}

	pr, pw := io.Pipe()
	reqCtx, reqCancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "https://"+addr+opts.ServiceName, pr)
	if err != nil {
		reqCancel()
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")

	// Start HTTP/2 request in background so full-duplex streaming works cleanly
	respCh := make(chan struct {
		resp *http.Response
		err  error
	}, 1)
	go func() {
		resp, rerr := tr.RoundTrip(req)
		respCh <- struct {
			resp *http.Response
			err  error
		}{resp, rerr}
	}()

	// Wait for response headers with handshake timeout
	select {
	case <-ctx.Done():
		reqCancel()
		_ = pw.Close()
		return nil, ctx.Err()
	case r := <-respCh:
		if r.err != nil {
			reqCancel()
			_ = pw.Close()
			return nil, fmt.Errorf("grpc roundtrip: %w", r.err)
		}
		if r.resp.StatusCode != http.StatusOK {
			_ = r.resp.Body.Close()
			reqCancel()
			_ = pw.Close()
			return nil, fmt.Errorf("grpc unexpected HTTP status %d", r.resp.StatusCode)
		}
		return &grpcStreamConn{
			r:          r.resp.Body,
			w:          pw,
			closeFn:    func() error { reqCancel(); _ = pw.Close(); return r.resp.Body.Close() },
			localAddr:  localAddr,
			remoteAddr: remoteAddr,
			tlsState:   savedState,
		}, nil
	}
}

func (a *GRPCAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if trust == nil {
		return nil, errors.New("grpc transport requires mutual TLS trust bundle")
	}
	opts := parseGRPCOptions(ep.Options)
	rawLn, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return nil, err
	}
	tlsCfg := trust.ServerTLSConfig()
	tlsCfg.NextProtos = []string{"h2"}
	tlsLn := tls.NewListener(rawLn, tlsCfg)

	ln := &chanListener{
		addr:   rawLn.Addr(),
		accept: make(chan net.Conn, 32),
		done:   make(chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc(opts.ServiceName, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		done := make(chan struct{})
		var state tls.ConnectionState
		if r.TLS != nil {
			state = *r.TLS
		}
		var remote net.Addr
		if addr, err := net.ResolveTCPAddr("tcp", r.RemoteAddr); err == nil {
			remote = addr
		}
		sc := &grpcStreamConn{
			r: r.Body,
			w: &flushWriter{w: w, f: flusher},
			closeFn: func() error {
				select {
				case <-done:
				default:
					close(done)
				}
				return r.Body.Close()
			},
			localAddr:  rawLn.Addr(),
			remoteAddr: remote,
			tlsState:   state,
		}
		select {
		case ln.accept <- sc:
		case <-ln.done:
			_ = sc.Close()
			return
		}
		select {
		case <-done:
		case <-r.Context().Done():
			_ = sc.Close()
		case <-ln.done:
			_ = sc.Close()
		}
		w.Header().Set("Grpc-Status", "0")
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: DefaultHandshakeTimeout,
	}
	_ = http2.ConfigureServer(srv, &http2.Server{
		MaxConcurrentStreams: 64,
		MaxReadFrameSize:     grpcMaxMessageBytes,
	})
	ln.onClose = func() {
		_ = srv.Close()
		_ = tlsLn.Close()
	}
	go func() {
		_ = srv.Serve(tlsLn)
		ln.Close()
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	return ln, nil
}

type flushWriter struct {
	mu sync.Mutex
	w  io.Writer
	f  http.Flusher
}

func (fw *flushWriter) Write(p []byte) (int, error) {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	n, err := fw.w.Write(p)
	if err == nil {
		fw.f.Flush()
	}
	return n, err
}

// grpcStreamConn frames bytes into gRPC length-prefixed messages ([0x00][uint32 len][payload]).
type grpcStreamConn struct {
	r          io.Reader
	w          io.Writer
	closeFn    func() error
	localAddr  net.Addr
	remoteAddr net.Addr
	tlsState   tls.ConnectionState
	rmu        sync.Mutex
	wmu        sync.Mutex
	pending    []byte
	once       sync.Once
}

func (c *grpcStreamConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	var hdr [5]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return 0, err
	}
	msgLen := int(binary.BigEndian.Uint32(hdr[1:5]))
	if msgLen <= 0 || msgLen > grpcMaxMessageBytes {
		return 0, fmt.Errorf("grpc message size %d exceeds limit %d", msgLen, grpcMaxMessageBytes)
	}
	buf := make([]byte, msgLen)
	if _, err := io.ReadFull(c.r, buf); err != nil {
		return 0, err
	}
	n := copy(p, buf)
	if n < len(buf) {
		c.pending = buf[n:]
	}
	return n, nil
}

func (c *grpcStreamConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	total := 0
	for total < len(p) {
		end := total + grpcMaxMessageBytes
		if end > len(p) {
			end = len(p)
		}
		chunk := p[total:end]
		frame := make([]byte, 5+len(chunk))
		frame[0] = 0 // uncompressed gRPC message
		binary.BigEndian.PutUint32(frame[1:5], uint32(len(chunk)))
		copy(frame[5:], chunk)
		if _, err := c.w.Write(frame); err != nil {
			return total, err
		}
		total = end
	}
	return total, nil
}

func (c *grpcStreamConn) Close() error {
	var err error
	c.once.Do(func() {
		if c.closeFn != nil {
			err = c.closeFn()
		}
	})
	return err
}

func (c *grpcStreamConn) LocalAddr() net.Addr                  { return c.localAddr }
func (c *grpcStreamConn) RemoteAddr() net.Addr                 { return c.remoteAddr }
func (c *grpcStreamConn) SetDeadline(time.Time) error          { return nil }
func (c *grpcStreamConn) SetReadDeadline(time.Time) error      { return nil }
func (c *grpcStreamConn) SetWriteDeadline(time.Time) error     { return nil }
func (c *grpcStreamConn) ConnectionState() tls.ConnectionState { return c.tlsState }
