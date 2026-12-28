package tunnel

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const sshChannelType = "atlas-tunnel"

type sshOptions struct {
	Username             string `json:"username,omitempty"`
	PrivateKeyPath       string `json:"private_key_path,omitempty"`
	HostKeyPath          string `json:"host_key_path,omitempty"`
	AuthorizedPeerPubKey string `json:"authorized_peer_pubkey,omitempty"`
	PinnedHostKey        string `json:"pinned_host_key,omitempty"`
	PinnedHostKeySHA256  string `json:"pinned_host_key_sha256,omitempty"`
	// Scoped in-memory PEMs allowed for unit tests / ephemeral certs (never logged)
	PrivateKeyPEM string `json:"private_key_pem,omitempty"`
	HostKeyPEM    string `json:"host_key_pem,omitempty"`
}

func parseSSHOptions(raw json.RawMessage) sshOptions {
	var o sshOptions
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	if o.Username == "" {
		o.Username = "atlas-tunnel"
	}
	return o
}

func loadSSHSigner(pemInline, path string) (ssh.Signer, error) {
	var raw []byte
	var err error
	if pemInline != "" {
		raw = []byte(pemInline)
	} else if path != "" {
		raw, err = os.ReadFile(path)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("ssh scoped private key is required")
	}
	return ssh.ParsePrivateKey(raw)
}

func deriveScopedSSHSigner(secret, purpose string) (ssh.Signer, error) {
	if secret == "" {
		return nil, errors.New("ssh scoped key or link secret required")
	}
	sum := sha256.Sum256([]byte("atlas-ssh-scoped:" + purpose + ":" + secret))
	priv := ed25519.NewKeyFromSeed(sum[:])
	return ssh.NewSignerFromKey(priv)
}

// SSHAdapter implements pinned-host-identity SSH carriers with a dedicated restricted forwarding account
// and custom channel type ("atlas-tunnel"), completely isolated from host provisioning SSH credentials.
type SSHAdapter struct{}

func init() {
	RegisterAdapter(&SSHAdapter{})
}

func (a *SSHAdapter) Name() string       { return "ssh" }
func (a *SSHAdapter) Experimental() bool { return false }
func (a *SSHAdapter) RequiresTLS() bool  { return false }

func (a *SSHAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	opts := parseSSHOptions(ep.Options)

	var clientSigner ssh.Signer
	var err error
	if opts.PrivateKeyPEM != "" || opts.PrivateKeyPath != "" {
		clientSigner, err = loadSSHSigner(opts.PrivateKeyPEM, opts.PrivateKeyPath)
	} else {
		clientSigner, err = deriveScopedSSHSigner(spec.LinkSecret, "client:"+spec.LocalNodeID)
	}
	if err != nil {
		return nil, fmt.Errorf("ssh client key: %w", err)
	}

	// Strictly pin peer host identity (never InsecureIgnoreHostKey!)
	var hostKeyCallback ssh.HostKeyCallback
	if opts.PinnedHostKey != "" {
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(opts.PinnedHostKey))
		if err != nil {
			return nil, fmt.Errorf("invalid pinned_host_key: %w", err)
		}
		hostKeyCallback = ssh.FixedHostKey(pub)
	} else if opts.PinnedHostKeySHA256 != "" {
		expectedFP := strings.TrimSpace(opts.PinnedHostKeySHA256)
		hostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			got := ssh.FingerprintSHA256(key)
			if got != expectedFP {
				return fmt.Errorf("ssh host key mismatch: got %s want %s", got, expectedFP)
			}
			return nil
		}
	} else if spec.LinkSecret != "" {
		expectedHostSigner, err := deriveScopedSSHSigner(spec.LinkSecret, "host:"+spec.PeerNodeID)
		if err != nil {
			return nil, err
		}
		hostKeyCallback = ssh.FixedHostKey(expectedHostSigner.PublicKey())
	} else {
		return nil, errors.New("ssh transport requires pinned_host_key, pinned_host_key_sha256, or link_secret")
	}

	sshCfg := &ssh.ClientConfig{
		User:            opts.Username,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         DefaultHandshakeTimeout,
	}

	d := &net.Dialer{Timeout: DefaultHandshakeTimeout}
	rawConn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	cc, chans, reqs, err := ssh.NewClientConn(rawConn, addr, sshCfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("ssh client handshake: %w", err)
	}
	client := ssh.NewClient(cc, chans, reqs)

	ch, chReqs, err := client.OpenChannel(sshChannelType, nil)
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ssh open %s channel: %w", sshChannelType, err)
	}
	go ssh.DiscardRequests(chReqs)

	return &sshChannelConn{
		ch:         ch,
		closeFn:    func() error { _ = ch.Close(); return client.Close() },
		localAddr:  rawConn.LocalAddr(),
		remoteAddr: rawConn.RemoteAddr(),
	}, nil
}

func (a *SSHAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	opts := parseSSHOptions(ep.Options)

	var hostSigner ssh.Signer
	var err error
	if opts.HostKeyPEM != "" || opts.HostKeyPath != "" {
		hostSigner, err = loadSSHSigner(opts.HostKeyPEM, opts.HostKeyPath)
	} else {
		hostSigner, err = deriveScopedSSHSigner(spec.LinkSecret, "host:"+spec.LocalNodeID)
	}
	if err != nil {
		return nil, fmt.Errorf("ssh host key: %w", err)
	}

	var authorizedPub ssh.PublicKey
	if opts.AuthorizedPeerPubKey != "" {
		authorizedPub, _, _, _, err = ssh.ParseAuthorizedKey([]byte(opts.AuthorizedPeerPubKey))
		if err != nil {
			return nil, fmt.Errorf("invalid authorized_peer_pubkey: %w", err)
		}
	} else if spec.LinkSecret != "" {
		peerSigner, err := deriveScopedSSHSigner(spec.LinkSecret, "client:"+spec.PeerNodeID)
		if err != nil {
			return nil, err
		}
		authorizedPub = peerSigner.PublicKey()
	} else {
		return nil, errors.New("ssh listener requires authorized_peer_pubkey or link_secret")
	}

	srvCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if conn.User() != opts.Username {
				return nil, fmt.Errorf("unauthorized ssh user %q", conn.User())
			}
			if !bytes.Equal(key.Marshal(), authorizedPub.Marshal()) {
				return nil, errors.New("unauthorized ssh peer public key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	srvCfg.AddHostKey(hostSigner)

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
				_ = c.SetDeadline(time.Now().Add(DefaultHandshakeTimeout))
				sconn, chans, reqs, err := ssh.NewServerConn(c, srvCfg)
				if err != nil {
					_ = c.Close()
					return
				}
				_ = c.SetDeadline(time.Time{})
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					// Refuse ALL arbitrary channel types (direct-tcpip, session, etc.)!
					// Only the restricted "atlas-tunnel" channel is accepted.
					if newCh.ChannelType() != sshChannelType {
						_ = newCh.Reject(ssh.Prohibited, "only atlas-tunnel channel permitted")
						continue
					}
					ch, chReqs, err := newCh.Accept()
					if err != nil {
						continue
					}
					go ssh.DiscardRequests(chReqs)
					nc := &sshChannelConn{
						ch:         ch,
						closeFn:    func() error { _ = ch.Close(); return sconn.Close() },
						localAddr:  c.LocalAddr(),
						remoteAddr: c.RemoteAddr(),
					}
					select {
					case ln.accept <- nc:
					case <-ln.done:
						_ = nc.Close()
						return
					}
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

type sshChannelConn struct {
	ch         ssh.Channel
	closeFn    func() error
	localAddr  net.Addr
	remoteAddr net.Addr
	once       sync.Once
}

func (c *sshChannelConn) Read(p []byte) (int, error)  { return c.ch.Read(p) }
func (c *sshChannelConn) Write(p []byte) (int, error) { return c.ch.Write(p) }
func (c *sshChannelConn) Close() error {
	var err error
	c.once.Do(func() { err = c.closeFn() })
	return err
}
func (c *sshChannelConn) CloseWrite() error                { return c.ch.CloseWrite() }
func (c *sshChannelConn) LocalAddr() net.Addr              { return c.localAddr }
func (c *sshChannelConn) RemoteAddr() net.Addr             { return c.remoteAddr }
func (c *sshChannelConn) SetDeadline(time.Time) error      { return nil }
func (c *sshChannelConn) SetReadDeadline(time.Time) error  { return nil }
func (c *sshChannelConn) SetWriteDeadline(time.Time) error { return nil }
