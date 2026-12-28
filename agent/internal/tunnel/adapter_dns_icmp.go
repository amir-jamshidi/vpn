package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strconv"
	"sync"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// DNSUDPAdapter is an experimental packet adapter for two controlled lab test hosts.
// Encapsulates KCP packets inside RFC 1035 DNS-shaped UDP datagrams on non-53 isolated ports.
// Strictly refuses port 53 and public DNS infrastructure.
type DNSUDPAdapter struct{}

func init() {
	RegisterAdapter(&DNSUDPAdapter{})
	RegisterAdapter(&ICMPAdapter{})
}

func (a *DNSUDPAdapter) Name() string       { return "dns_udp" }
func (a *DNSUDPAdapter) Experimental() bool { return true }
func (a *DNSUDPAdapter) RequiresTLS() bool  { return false }

func (a *DNSUDPAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if !spec.LabMode {
		return nil, errors.New("dns_udp transport is experimental and requires lab_mode=true")
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if portStr == "53" {
		return nil, errors.New("dns_udp refuses port 53 to remain isolated from real DNS resolvers")
	}
	rawPC, err := net.ListenPacket("udp", ":0")
	if err != nil {
		return nil, err
	}
	shapedPC := &dnsShapedPacketConn{PacketConn: rawPC, isServer: false}
	sess, err := kcp.NewConn(addr, nil, 4, 1, shapedPC)
	if err != nil {
		_ = rawPC.Close()
		return nil, err
	}
	sess.SetStreamMode(true)
	sess.SetMtu(1100)
	sess.SetNoDelay(1, 20, 2, 1)
	return sess, nil
}

func (a *DNSUDPAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if !spec.LabMode {
		return nil, errors.New("dns_udp transport is experimental and requires lab_mode=true")
	}
	_, portStr, err := net.SplitHostPort(bindAddr)
	if err != nil {
		return nil, err
	}
	if portStr == "53" {
		return nil, errors.New("dns_udp refuses port 53 to remain isolated from real DNS resolvers")
	}
	rawPC, err := net.ListenPacket("udp", bindAddr)
	if err != nil {
		return nil, err
	}
	shapedPC := &dnsShapedPacketConn{PacketConn: rawPC, isServer: true}
	kln, err := kcp.ServeConn(nil, 4, 1, shapedPC)
	if err != nil {
		_ = rawPC.Close()
		return nil, err
	}
	ln := &chanListener{
		addr:   rawPC.LocalAddr(),
		accept: make(chan net.Conn, 16),
		done:   make(chan struct{}),
		onClose: func() {
			_ = kln.Close()
			_ = rawPC.Close()
		},
	}
	go func() {
		defer ln.Close()
		for {
			sess, err := kln.AcceptKCP()
			if err != nil {
				return
			}
			sess.SetStreamMode(true)
			sess.SetMtu(1100)
			sess.SetNoDelay(1, 20, 2, 1)
			select {
			case ln.accept <- sess:
			case <-ln.done:
				_ = sess.Close()
				return
			}
		}
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	return ln, nil
}

// dnsShapedPacketConn wraps each UDP packet with a minimal 12-byte RFC 1035 DNS header + 2-byte length.
type dnsShapedPacketConn struct {
	net.PacketConn
	isServer bool
}

const dnsWrapOverhead = 14

func (d *dnsShapedPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	pkt := make([]byte, dnsWrapOverhead+len(p))
	_, _ = rand.Read(pkt[0:2]) // random DNS transaction ID
	if d.isServer {
		binary.BigEndian.PutUint16(pkt[2:4], 0x8180) // standard query response
		binary.BigEndian.PutUint16(pkt[6:8], 1)      // ANCOUNT=1
	} else {
		binary.BigEndian.PutUint16(pkt[2:4], 0x0100) // standard query
		binary.BigEndian.PutUint16(pkt[4:6], 1)      // QDCOUNT=1
	}
	binary.BigEndian.PutUint16(pkt[12:14], uint16(len(p)))
	copy(pkt[14:], p)
	if _, err := d.PacketConn.WriteTo(pkt, addr); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (d *dnsShapedPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	buf := make([]byte, len(p)+dnsWrapOverhead+64)
	for {
		n, addr, err := d.PacketConn.ReadFrom(buf)
		if err != nil {
			return 0, addr, err
		}
		if n < dnsWrapOverhead {
			continue
		}
		payloadLen := int(binary.BigEndian.Uint16(buf[12:14]))
		if payloadLen <= 0 || dnsWrapOverhead+payloadLen > n {
			continue
		}
		copied := copy(p, buf[14:14+payloadLen])
		return copied, addr, nil
	}
}

// ICMPAdapter is an isolated Linux-only experimental test adapter using unprivileged/scoped ICMP sockets
// with bounded packet rates. Never alters host-wide ping settings or grants raw sockets to the main agent.
type ICMPAdapter struct{}

func (a *ICMPAdapter) Name() string       { return "icmp" }
func (a *ICMPAdapter) Experimental() bool { return true }
func (a *ICMPAdapter) RequiresTLS() bool  { return false }

func (a *ICMPAdapter) Dial(ctx context.Context, addr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Conn, error) {
	if !spec.LabMode {
		return nil, errors.New("icmp transport is experimental and requires lab_mode=true")
	}
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("icmp transport is unsupported on %s (Linux isolated helper only)", runtime.GOOS)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	sessionID, _ := strconv.Atoi(portStr)
	if sessionID <= 0 {
		sessionID = 1
	}
	pc, err := newICMPPacketConn("0.0.0.0", uint16(sessionID), false)
	if err != nil {
		return nil, err
	}
	target := &net.IPAddr{IP: net.ParseIP(host)}
	if target.IP == nil {
		_ = pc.Close()
		return nil, fmt.Errorf("icmp requires numeric IPv4 peer address, got %q", host)
	}
	sess, err := kcp.NewConn(target.String(), nil, 4, 1, pc)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	sess.SetStreamMode(true)
	sess.SetMtu(1000)
	return sess, nil
}

func (a *ICMPAdapter) Listen(ctx context.Context, bindAddr string, ep EndpointSpec, spec LinkSpec, trust *TrustBundle) (net.Listener, error) {
	if !spec.LabMode {
		return nil, errors.New("icmp transport is experimental and requires lab_mode=true")
	}
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("icmp transport is unsupported on %s (Linux isolated helper only)", runtime.GOOS)
	}
	host, portStr, err := net.SplitHostPort(bindAddr)
	if err != nil {
		return nil, err
	}
	sessionID, _ := strconv.Atoi(portStr)
	if sessionID <= 0 {
		sessionID = 1
	}
	pc, err := newICMPPacketConn(host, uint16(sessionID), true)
	if err != nil {
		return nil, err
	}
	kln, err := kcp.ServeConn(nil, 4, 1, pc)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	ln := &chanListener{
		addr:   pc.LocalAddr(),
		accept: make(chan net.Conn, 8),
		done:   make(chan struct{}),
		onClose: func() {
			_ = kln.Close()
			_ = pc.Close()
		},
	}
	go func() {
		defer ln.Close()
		for {
			sess, err := kln.AcceptKCP()
			if err != nil {
				return
			}
			sess.SetStreamMode(true)
			sess.SetMtu(1000)
			select {
			case ln.accept <- sess:
			case <-ln.done:
				_ = sess.Close()
				return
			}
		}
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	return ln, nil
}

// icmpPacketConn wraps golang.org/x/net/icmp with a strict token-bucket rate limit (<=1000 pkt/s).
type icmpPacketConn struct {
	pc        *icmp.PacketConn
	sessionID uint16
	isServer  bool
	mu        sync.Mutex
	seq       uint16
	tokens    int
	lastRef   time.Time
}

func newICMPPacketConn(bindIP string, sessionID uint16, isServer bool) (*icmpPacketConn, error) {
	// Prefer unprivileged udp4 ICMP socket (never requires CAP_NET_RAW on configured Linux ping_group_range)
	pc, err := icmp.ListenPacket("udp4", bindIP)
	if err != nil {
		return nil, fmt.Errorf("icmp socket unavailable (requires Linux ping_group_range or scoped helper): %w", err)
	}
	return &icmpPacketConn{
		pc:        pc,
		sessionID: sessionID,
		isServer:  isServer,
		tokens:    1000,
		lastRef:   time.Now(),
	}, nil
}

func (c *icmpPacketConn) allowPacket() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(c.lastRef).Seconds()
	if elapsed > 0 {
		c.tokens += int(elapsed * 1000)
		if c.tokens > 1000 {
			c.tokens = 1000
		}
		c.lastRef = now
	}
	if c.tokens <= 0 {
		return false
	}
	c.tokens--
	return true
}

func (c *icmpPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if !c.allowPacket() {
		return 0, errors.New("icmp rate limit exceeded")
	}
	c.mu.Lock()
	c.seq++
	seq := c.seq
	c.mu.Unlock()

	msgType := ipv4.ICMPTypeEcho
	if c.isServer {
		msgType = ipv4.ICMPTypeEchoReply
	}
	msg := icmp.Message{
		Type: msgType,
		Code: 0,
		Body: &icmp.Echo{
			ID:   int(c.sessionID),
			Seq:  int(seq),
			Data: p,
		},
	}
	wire, err := msg.Marshal(nil)
	if err != nil {
		return 0, err
	}
	if _, err := c.pc.WriteTo(wire, addr); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *icmpPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	buf := make([]byte, len(p)+64)
	for {
		n, addr, err := c.pc.ReadFrom(buf)
		if err != nil {
			return 0, addr, err
		}
		rm, err := icmp.ParseMessage(1, buf[:n])
		if err != nil {
			continue
		}
		echo, ok := rm.Body.(*icmp.Echo)
		if !ok || uint16(echo.ID) != c.sessionID {
			continue
		}
		copied := copy(p, echo.Data)
		return copied, addr, nil
	}
}

func (c *icmpPacketConn) Close() error                       { return c.pc.Close() }
func (c *icmpPacketConn) LocalAddr() net.Addr                { return c.pc.LocalAddr() }
func (c *icmpPacketConn) SetDeadline(t time.Time) error      { return c.pc.SetDeadline(t) }
func (c *icmpPacketConn) SetReadDeadline(t time.Time) error  { return c.pc.SetReadDeadline(t) }
func (c *icmpPacketConn) SetWriteDeadline(t time.Time) error { return c.pc.SetWriteDeadline(t) }
