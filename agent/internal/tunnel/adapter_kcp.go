package tunnel

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
)

type kcpOptions struct {
	DataShards   int `json:"data_shards,omitempty"`
	ParityShards int `json:"parity_shards,omitempty"`
	MTU          int `json:"mtu,omitempty"`
	NoDelay      int `json:"nodelay,omitempty"`
	Interval     int `json:"interval,omitempty"`
	Resend       int `json:"resend,omitempty"`
	NC           int `json:"nc,omitempty"`
}

func parseKCPOptions(raw json.RawMessage) kcpOptions {
	o := kcpOptions{
		DataShards:   10,
		ParityShards: 3,
		MTU:          1350,
		NoDelay:      1,
		Interval:     20,
		Resend:       2,
		NC:           1,
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	// Enforce bounded FEC presets to avoid amplification or CPU exhaustion
	if o.DataShards < 0 {
		o.DataShards = 0
	}
	if o.DataShards > 16 {
		o.DataShards = 16
	}
	if o.ParityShards < 0 {
		o.ParityShards = 0
	}
	if o.ParityShards > 8 {
		o.ParityShards = 8
	}
	if o.MTU < 512 || o.MTU > 1420 {
		o.MTU = 1350
	}
	return o
}

func configureKCPSession(sess *kcp.UDPSession, o kcpOptions) {
	sess.SetStreamMode(true)
	sess.SetWriteDelay(false)
	sess.SetNoDelay(o.NoDelay, o.Interval, o.Resend, o.NC)
	sess.SetWindowSize(128, 128)
	sess.SetMtu(o.MTU)
	sess.SetACKNoDelay(true)
}

// KCPAdapter implements KCP with bounded Reed-Solomon FEC layered with mutual TLS 1.3 authentication.
type KCPAdapter struct{}

func init() {
	RegisterAdapter(&KCPAdapter{})
}

func (a *KCPAdapter) Name() string       { return "kcp" }
func (a *KCPAdapter) Experimental() bool { return false }
func (a *KCPAdapter) RequiresTLS() bool  { return true }

func (a *KCPAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if trust == nil {
		return nil, errors.New("kcp transport requires mutual TLS trust bundle")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	opts := parseKCPOptions(ep.Options)
	sess, err := kcp.DialWithOptions(addr, nil, opts.DataShards, opts.ParityShards)
	if err != nil {
		return nil, fmt.Errorf("kcp dial: %w", err)
	}
	configureKCPSession(sess, opts)

	tc := tls.Client(sess, trust.ClientTLSConfig(host))
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("kcp tls handshake: %w", err)
	}
	return tc, nil
}

func (a *KCPAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if trust == nil {
		return nil, errors.New("kcp transport requires mutual TLS trust bundle")
	}
	opts := parseKCPOptions(ep.Options)
	kln, err := kcp.ListenWithOptions(bindAddr, nil, opts.DataShards, opts.ParityShards)
	if err != nil {
		return nil, fmt.Errorf("kcp listen: %w", err)
	}
	tlsCfg := trust.ServerTLSConfig()
	ln := &chanListener{
		addr:   kln.Addr(),
		accept: make(chan net.Conn, 32),
		done:   make(chan struct{}),
		onClose: func() {
			_ = kln.Close()
		},
	}

	go func() {
		defer ln.Close()
		for {
			sess, err := kln.AcceptKCP()
			if err != nil {
				return
			}
			configureKCPSession(sess, opts)
			go func(s *kcp.UDPSession) {
				tc := tls.Server(s, tlsCfg)
				_ = tc.SetDeadline(time.Now().Add(DefaultHandshakeTimeout))
				if err := tc.Handshake(); err != nil {
					_ = tc.Close()
					return
				}
				_ = tc.SetDeadline(time.Time{})
				select {
				case ln.accept <- tc:
				case <-ln.done:
					_ = tc.Close()
				}
			}(sess)
		}
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	return ln, nil
}
