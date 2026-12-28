package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	wsMaxFrameBytes = 64 * 1024
	wsPingInterval  = 20 * time.Second
	wsPongWait      = 45 * time.Second
)

type wsOptions struct {
	Path          string `json:"path,omitempty"`
	HostHeader    string `json:"host_header,omitempty"`
	AllowedOrigin string `json:"allowed_origin,omitempty"`
}

func parseWSOptions(raw json.RawMessage) wsOptions {
	var o wsOptions
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	if o.Path == "" {
		o.Path = "/atlas-ws"
	}
	if !strings.HasPrefix(o.Path, "/") {
		o.Path = "/" + o.Path
	}
	return o
}

// WSAdapter implements WSS (WebSocket over mutual TLS 1.3) with bounded binary frames,
// validated origin checks, keepalives, and optional operator-owned landing site response.
type WSAdapter struct{}

func init() {
	RegisterAdapter(&WSAdapter{})
}

func (a *WSAdapter) Name() string       { return "ws" }
func (a *WSAdapter) Experimental() bool { return false }
func (a *WSAdapter) RequiresTLS() bool  { return true }

func (a *WSAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if trust == nil {
		return nil, errors.New("ws transport requires mutual TLS trust bundle")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	opts := parseWSOptions(ep.Options)
	u := url.URL{Scheme: "wss", Host: addr, Path: opts.Path}

	headers := http.Header{}
	if opts.HostHeader != "" {
		headers.Set("Host", opts.HostHeader)
	}
	if opts.AllowedOrigin != "" {
		headers.Set("Origin", opts.AllowedOrigin)
	}

	dialer := websocket.Dialer{
		TLSClientConfig:  trust.ClientTLSConfig(host),
		HandshakeTimeout: DefaultHandshakeTimeout,
		ReadBufferSize:   wsMaxFrameBytes,
		WriteBufferSize:  wsMaxFrameBytes,
	}
	wsConn, _, err := dialer.DialContext(ctx, u.String(), headers)
	if err != nil {
		return nil, fmt.Errorf("wss dial: %w", err)
	}
	wsConn.SetReadLimit(wsMaxFrameBytes)
	return newWSNetConn(wsConn), nil
}

func (a *WSAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if trust == nil {
		return nil, errors.New("ws transport requires mutual TLS trust bundle")
	}
	opts := parseWSOptions(ep.Options)
	rawLn, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return nil, err
	}
	tlsLn := tls.NewListener(rawLn, trust.ServerTLSConfig())

	ln := &chanListener{
		addr:   rawLn.Addr(),
		accept: make(chan net.Conn, 32),
		done:   make(chan struct{}),
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  wsMaxFrameBytes,
		WriteBufferSize: wsMaxFrameBytes,
		CheckOrigin: func(r *http.Request) bool {
			if opts.AllowedOrigin == "" {
				return true
			}
			return strings.EqualFold(strings.TrimSpace(r.Header.Get("Origin")), opts.AllowedOrigin)
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc(opts.Path, func(w http.ResponseWriter, r *http.Request) {
		wsConn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		wsConn.SetReadLimit(wsMaxFrameBytes)
		nc := newWSNetConn(wsConn)
		select {
		case ln.accept <- nc:
		case <-ln.done:
			_ = nc.Close()
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Safe non-leaking response for non-WS requests
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: DefaultHandshakeTimeout,
	}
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

// wsNetConn adapts *websocket.Conn to net.Conn with binary frames and ping/pong keepalives.
type wsNetConn struct {
	ws     *websocket.Conn
	rmu    sync.Mutex
	wmu    sync.Mutex
	reader io.Reader
	done   chan struct{}
	once   sync.Once
}

func newWSNetConn(ws *websocket.Conn) *wsNetConn {
	c := &wsNetConn{ws: ws, done: make(chan struct{})}
	_ = ws.SetReadDeadline(time.Now().Add(wsPongWait))
	ws.SetPongHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(wsPongWait))
		return nil
	})
	go c.pingLoop()
	return c
}

func (c *wsNetConn) pingLoop() {
	t := time.NewTicker(wsPingInterval)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			c.wmu.Lock()
			err := c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			c.wmu.Unlock()
			if err != nil {
				_ = c.Close()
				return
			}
		}
	}
}

func (c *wsNetConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	for {
		if c.reader == nil {
			msgType, r, err := c.ws.NextReader()
			if err != nil {
				return 0, err
			}
			if msgType != websocket.BinaryMessage {
				continue
			}
			c.reader = r
		}
		n, err := c.reader.Read(p)
		if errors.Is(err, io.EOF) {
			c.reader = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (c *wsNetConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	total := 0
	for total < len(p) {
		end := total + wsMaxFrameBytes
		if end > len(p) {
			end = len(p)
		}
		if err := c.ws.WriteMessage(websocket.BinaryMessage, p[total:end]); err != nil {
			return total, err
		}
		total = end
	}
	return total, nil
}

func (c *wsNetConn) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		err = c.ws.Close()
	})
	return err
}

func (c *wsNetConn) LocalAddr() net.Addr  { return c.ws.LocalAddr() }
func (c *wsNetConn) RemoteAddr() net.Addr { return c.ws.RemoteAddr() }
func (c *wsNetConn) SetDeadline(t time.Time) error {
	_ = c.ws.SetReadDeadline(t)
	return c.ws.SetWriteDeadline(t)
}
func (c *wsNetConn) SetReadDeadline(t time.Time) error  { return c.ws.SetReadDeadline(t) }
func (c *wsNetConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }
func (c *wsNetConn) ConnectionState() tls.ConnectionState {
	if tc, ok := c.ws.NetConn().(*tls.Conn); ok {
		return tc.ConnectionState()
	}
	return tls.ConnectionState{}
}

// chanListener is a reusable channel-backed net.Listener for HTTP/2, WS, QUIC, SSH, and packet adapters.
type chanListener struct {
	addr    net.Addr
	accept  chan net.Conn
	done    chan struct{}
	once    sync.Once
	onClose func()
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c, ok := <-l.accept:
		if !ok {
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		if l.onClose != nil {
			l.onClose()
		}
	})
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
