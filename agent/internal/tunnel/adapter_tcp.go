package tunnel

import (
	"context"
	"errors"
	"net"
	"time"
)

// TCPAdapter is an experimental raw TCP carrier adapter for isolated synthetic lab testing ONLY.
// It is marked Experimental=true so deployed links enforce authenticated protection and never negotiate plaintext fallback.
type TCPAdapter struct{}

func init() {
	RegisterAdapter(&TCPAdapter{})
}

func (a *TCPAdapter) Name() string       { return "tcp" }
func (a *TCPAdapter) Experimental() bool { return true }
func (a *TCPAdapter) RequiresTLS() bool  { return false }

func (a *TCPAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if !spec.LabMode {
		return nil, errors.New("raw tcp transport is restricted to isolated lab_mode testing")
	}
	d := &net.Dialer{Timeout: DefaultHandshakeTimeout, KeepAlive: 30 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	return c, nil
}

func (a *TCPAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if !spec.LabMode {
		return nil, errors.New("raw tcp transport is restricted to isolated lab_mode testing")
	}
	lc := net.ListenConfig{KeepAlive: 30 * time.Second}
	return lc.Listen(ctx, "tcp", bindAddr)
}
