package tunnel

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xtaci/smux"
)

type carrierEntry struct {
	id           int
	endpointID   string
	transport    string
	session      *smux.Session
	conn         net.Conn
	createdAt    time.Time
	draining     atomic.Bool
	activeStream atomic.Int64
}

// CarrierPool manages persistent multiplexed carriers for one direction ("forward" or "reverse").
// Edge always acts as smux.Client (opening streams); Exit always acts as smux.Server (accepting streams),
// regardless of whether edge or exit initiated the underlying transport connection!
type CarrierPool struct {
	spec      LinkSpec
	direction string
	desired   int
	endpoints []EndpointSpec
	trust     *TrustBundle
	budget    PresetBudget
	logs      *RingLog
	onStream  func(stream net.Conn) // Exit-side handler for incoming streams

	ctx    context.Context
	cancel context.CancelFunc

	mu               sync.Mutex
	carriers         []*carrierEntry
	listeners        []net.Listener
	lastSuccessIdx   int
	draining         bool
	stopped          bool
	lastCheckedAt    *time.Time
	lastLatencyMs    int
	lastFailureClass string
	lastSuccessAt    *time.Time
	lastEndpointID   string
	lastTransport    string

	// Health hysteresis counters (used by Automatic mode & status reporting)
	consecFailures  int
	consecSuccesses int
	healthy         bool

	bytesSent     atomic.Int64
	bytesReceived atomic.Int64
	reconnects    atomic.Int64
	stalls        atomic.Int64
	activeStreams atomic.Int64
	pendingOpens  atomic.Int64
	wg            sync.WaitGroup
}

func NewCarrierPool(parentCtx context.Context, spec LinkSpec, direction string, desired int, endpoints []EndpointSpec, trust *TrustBundle, logs *RingLog, onStream func(net.Conn)) *CarrierPool {
	ctx, cancel := context.WithCancel(parentCtx)
	return &CarrierPool{
		spec:      spec,
		direction: direction,
		desired:   desired,
		endpoints: endpoints,
		trust:     trust,
		budget:    GetPresetBudget(spec.Preset),
		logs:      logs,
		onStream:  onStream,
		ctx:       ctx,
		cancel:    cancel,
	}
}

func (p *CarrierPool) isLocalDialer() bool {
	if p.spec.LocalRole == RoleEdge {
		return p.direction == ModeForward
	}
	return p.direction == ModeReverse
}

func (p *CarrierPool) smuxConfig() *smux.Config {
	cfg := smux.DefaultConfig()
	cfg.Version = 2
	cfg.MaxReceiveBuffer = p.budget.MaxReceiveBuffer
	cfg.MaxStreamBuffer = p.budget.MaxStreamBuffer
	cfg.KeepAliveInterval = p.budget.KeepAliveInterval
	cfg.KeepAliveTimeout = p.budget.KeepAliveTimeout
	return cfg
}

// Start launches listeners (if local end listens for this direction) or slot dialer loops (if local end dials).
func (p *CarrierPool) Start() error {
	if len(p.endpoints) == 0 || p.desired <= 0 {
		return fmt.Errorf("pool %s has no endpoints or zero desired carriers", p.direction)
	}
	if p.isLocalDialer() {
		for slot := 0; slot < p.desired; slot++ {
			p.wg.Add(1)
			go p.dialSlotLoop(slot)
		}
		return nil
	}

	// Local end is the listener for this direction.
	bindIP := p.spec.BindIP
	if bindIP == "" {
		bindIP = "0.0.0.0"
	}
	for _, ep := range p.endpoints {
		adapter, ok := GetAdapter(ep.Transport)
		if !ok {
			p.Close()
			return fmt.Errorf("unsupported transport adapter %q", ep.Transport)
		}
		if adapter.Experimental() && !p.spec.LabMode {
			p.Close()
			return fmt.Errorf("experimental transport %q requires lab_mode=true", ep.Transport)
		}
		listenAddr := net.JoinHostPort(bindIP, strconv.Itoa(ep.Port))
		ln, err := adapter.Listen(p.ctx, listenAddr, ep, p.spec, p.trust)
		if err != nil {
			p.Close()
			return fmt.Errorf("listen %s (%s): %w", listenAddr, ep.Transport, err)
		}
		p.mu.Lock()
		p.listeners = append(p.listeners, ln)
		p.mu.Unlock()

		p.wg.Add(1)
		go p.acceptLoop(ln, ep, adapter)
	}
	return nil
}

func (p *CarrierPool) acceptLoop(ln net.Listener, ep EndpointSpec, adapter TransportAdapter) {
	defer p.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if p.ctx.Err() != nil {
				return
			}
			p.recordFailure(err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		p.wg.Add(1)
		go func(c net.Conn) {
			defer p.wg.Done()
			if err := PerformCarrierHandshake(c, false, p.spec, p.direction, adapter.RequiresTLS()); err != nil {
				p.recordFailure(err)
				if p.logs != nil {
					p.logs.Add("warn", "carrier_rejected", fmt.Sprintf("%s carrier rejected: %s", p.direction, ClassifyError(err)))
				}
				_ = c.Close()
				return
			}
			p.attachCarrier(c, ep)
		}(conn)
	}
}

func (p *CarrierPool) dialSlotLoop(slot int) {
	defer p.wg.Done()
	backoff := 200 * time.Millisecond
	const maxBackoff = 15 * time.Second

	for {
		if p.ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		draining := p.draining || p.stopped
		startIdx := p.lastSuccessIdx
		p.mu.Unlock()
		if draining {
			return
		}

		// Try approved endpoints starting from last authenticated success (never skipping identity checks).
		var established *carrierEntry
		for attempt := 0; attempt < len(p.endpoints); attempt++ {
			if p.ctx.Err() != nil {
				return
			}
			idx := (startIdx + attempt) % len(p.endpoints)
			ep := p.endpoints[idx]
			adapter, ok := GetAdapter(ep.Transport)
			if !ok {
				continue
			}
			if adapter.Experimental() && !p.spec.LabMode {
				continue
			}
			addr := net.JoinHostPort(ep.PeerAddress, strconv.Itoa(ep.Port))
			dctx, dcancel := context.WithTimeout(p.ctx, DefaultHandshakeTimeout)
			conn, err := adapter.Dial(dctx, addr, ep, p.spec, p.trust)
			dcancel()
			if err != nil {
				p.recordFailure(err)
				continue
			}
			if err := PerformCarrierHandshake(conn, true, p.spec, p.direction, adapter.RequiresTLS()); err != nil {
				p.recordFailure(err)
				_ = conn.Close()
				continue
			}
			p.mu.Lock()
			p.lastSuccessIdx = idx
			p.mu.Unlock()
			established = p.attachCarrier(conn, ep)
			break
		}

		if established == nil {
			p.reconnects.Add(1)
			jitter := time.Duration(rand.Int63n(int64(backoff/2 + 1)))
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(backoff + jitter):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		backoff = 200 * time.Millisecond

		// Optional planned connection renewal if configured in TLSCompat
		var renewTimer *time.Timer
		var renewCh <-chan time.Time
		if p.spec.TLSCompat != nil && p.spec.TLSCompat.Enabled && p.spec.TLSCompat.ConnectionRenewSec > 0 {
			renewTimer = time.NewTimer(time.Duration(p.spec.TLSCompat.ConnectionRenewSec) * time.Second)
			renewCh = renewTimer.C
		}

		// Wait until carrier session closes, context cancels, or planned renewal triggers.
		select {
		case <-p.ctx.Done():
			if renewTimer != nil {
				renewTimer.Stop()
			}
			return
		case <-established.session.CloseChan():
			if renewTimer != nil {
				renewTimer.Stop()
			}
			p.removeCarrier(established)
			p.reconnects.Add(1)
		case <-renewCh:
			// Planned carrier retirement: mark draining, stop assigning new work, drain with deadline.
			established.draining.Store(true)
			go func(ce *carrierEntry) {
				deadline := time.Now().Add(DefaultDrainTimeout)
				for time.Now().Before(deadline) && ce.activeStream.Load() > 0 {
					time.Sleep(50 * time.Millisecond)
				}
				_ = ce.session.Close()
				p.removeCarrier(ce)
			}(established)
		}
	}
}

func (p *CarrierPool) attachCarrier(conn net.Conn, ep EndpointSpec) *carrierEntry {
	var sess *smux.Session
	var err error
	if p.spec.LocalRole == RoleEdge {
		// Edge ALWAYS opens logical streams -> smux.Client
		sess, err = smux.Client(conn, p.smuxConfig())
	} else {
		// Exit ALWAYS accepts logical streams -> smux.Server
		sess, err = smux.Server(conn, p.smuxConfig())
	}
	if err != nil {
		p.recordFailure(err)
		_ = conn.Close()
		return nil
	}

	now := time.Now().UTC()
	entry := &carrierEntry{
		endpointID: ep.ID,
		transport:  ep.Transport,
		session:    sess,
		conn:       conn,
		createdAt:  now,
	}

	p.mu.Lock()
	if p.stopped || p.draining {
		p.mu.Unlock()
		_ = sess.Close()
		return nil
	}
	p.carriers = append(p.carriers, entry)
	p.lastEndpointID = ep.ID
	p.lastTransport = ep.Transport
	p.lastFailureClass = ""
	p.mu.Unlock()

	if p.logs != nil {
		p.logs.Add("info", "carrier_up", fmt.Sprintf("%s carrier connected via %s", p.direction, ep.Transport))
	}

	if p.spec.LocalRole == RoleExit {
		p.wg.Add(1)
		go p.serveExitStreams(entry)
	} else {
		// Cleanup watcher when edge carrier drops unexpectedly
		p.wg.Add(1)
		go func(ce *carrierEntry) {
			defer p.wg.Done()
			select {
			case <-p.ctx.Done():
			case <-ce.session.CloseChan():
				p.removeCarrier(ce)
			}
		}(entry)
	}

	return entry
}

func (p *CarrierPool) serveExitStreams(entry *carrierEntry) {
	defer p.wg.Done()
	defer p.removeCarrier(entry)

	for {
		stream, err := entry.session.AcceptStream()
		if err != nil {
			return
		}
		if int(p.activeStreams.Load()) >= p.budget.MaxStreamsPerLink {
			_ = stream.Close()
			continue
		}
		entry.activeStream.Add(1)
		p.activeStreams.Add(1)
		p.wg.Add(1)
		go func(st net.Conn) {
			defer p.wg.Done()
			defer p.activeStreams.Add(-1)
			defer entry.activeStream.Add(-1)
			if p.onStream != nil {
				p.onStream(st)
			} else {
				_ = st.Close()
			}
		}(stream)
	}
}

func (p *CarrierPool) removeCarrier(target *carrierEntry) {
	p.mu.Lock()
	for i, c := range p.carriers {
		if c == target {
			p.carriers = append(p.carriers[:i], p.carriers[i+1:]...)
			if len(p.carriers) == 0 {
				p.healthy = false
				p.consecSuccesses = 0
			}
			break
		}
	}
	p.mu.Unlock()
	if target.session != nil {
		_ = target.session.Close()
	}
}

func (p *CarrierPool) recordFailure(err error) {
	if err == nil {
		return
	}
	p.mu.Lock()
	p.lastFailureClass = ClassifyError(err)
	p.mu.Unlock()
}

// LiveCarrierCount returns the number of currently open, non-draining carriers.
func (p *CarrierPool) LiveCarrierCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for _, c := range p.carriers {
		if !c.draining.Load() && !c.session.IsClosed() {
			count++
		}
	}
	return count
}

// OpenStream opens one logical smux stream on the least-loaded healthy carrier.
func (p *CarrierPool) OpenStream(ctx context.Context) (net.Conn, func(), error) {
	if p.spec.LocalRole != RoleEdge {
		return nil, nil, errors.New("only edge role can open logical streams")
	}
	if int(p.activeStreams.Load()) >= p.budget.MaxStreamsPerLink {
		return nil, nil, errors.New("link active stream budget exceeded")
	}
	if int(p.pendingOpens.Add(1)) > p.budget.MaxPendingOpens {
		p.pendingOpens.Add(-1)
		return nil, nil, errors.New("link pending stream open budget exceeded")
	}
	defer p.pendingOpens.Add(-1)

	p.mu.Lock()
	var best *carrierEntry
	for _, c := range p.carriers {
		if c.draining.Load() || c.session.IsClosed() {
			continue
		}
		if best == nil || c.activeStream.Load() < best.activeStream.Load() {
			best = c
		}
	}
	p.mu.Unlock()

	if best == nil {
		return nil, nil, errors.New("no healthy carrier available")
	}

	type res struct {
		st  net.Conn
		err error
	}
	ch := make(chan res)
	go func() {
		st, err := best.session.OpenStream()
		select {
		case ch <- res{st, err}:
		case <-ctx.Done():
			if err == nil {
				_ = st.Close()
			}
		}
	}()

	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			p.recordFailure(r.err)
			if best.session.IsClosed() {
				p.removeCarrier(best)
			}
			return nil, nil, r.err
		}
		best.activeStream.Add(1)
		p.activeStreams.Add(1)
		var once sync.Once
		release := func() {
			once.Do(func() {
				best.activeStream.Add(-1)
				p.activeStreams.Add(-1)
			})
		}
		return r.st, release, nil
	}
}

// Probe tests end-to-end carrier + exit local backbone reachability on this pool (used even on idle standby).
func (p *CarrierPool) Probe(ctx context.Context) (bool, int, error) {
	start := time.Now()
	st, release, err := p.OpenStream(ctx)
	if err != nil {
		p.recordProbeResult(false, 0, err)
		return false, 0, err
	}
	defer func() {
		_ = st.Close()
		release()
	}()

	deadline := time.Now().Add(AutoProbeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = st.SetDeadline(deadline)

	if err := WriteStreamHeader(st, StreamKindProbe, 0); err != nil {
		p.recordProbeResult(false, 0, err)
		return false, 0, err
	}
	var ack [1]byte
	if _, err := st.Read(ack[:]); err != nil {
		p.recordProbeResult(false, 0, err)
		return false, 0, err
	}
	latMs := int(time.Since(start).Milliseconds())
	if ack[0] != 0x00 {
		perr := errors.New("exit backbone probe failed")
		p.recordProbeResult(false, latMs, perr)
		return false, latMs, perr
	}
	p.recordProbeResult(true, latMs, nil)
	return true, latMs, nil
}

func (p *CarrierPool) recordProbeResult(ok bool, latencyMs int, err error) {
	now := time.Now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastCheckedAt = &now
	if ok {
		firstSuccess := p.lastSuccessAt == nil
		p.lastLatencyMs = latencyMs
		p.lastSuccessAt = &now
		p.lastFailureClass = ""
		p.consecFailures = 0
		p.consecSuccesses++
		if firstSuccess || p.consecSuccesses >= AutoRecoveryThresh {
			p.healthy = true
		}
	} else {
		p.consecSuccesses = 0
		p.consecFailures++
		p.lastFailureClass = ClassifyError(err)
		if p.consecFailures >= AutoFailureThresh {
			p.healthy = false
		}
	}
}

// IsVerifiedHealthy returns true if the pool has at least one live carrier AND fresh verified probe evidence.
func (p *CarrierPool) IsVerifiedHealthy(now time.Time, evidenceTTL time.Duration) (bool, int) {
	if p.LiveCarrierCount() == 0 {
		p.mu.Lock()
		p.healthy = false
		p.consecSuccesses = 0
		p.mu.Unlock()
		return false, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.healthy || p.lastSuccessAt == nil {
		return false, p.lastLatencyMs
	}
	if evidenceTTL > 0 && now.Sub(*p.lastSuccessAt) > evidenceTTL {
		p.consecSuccesses = 0
		p.healthy = false
		return false, p.lastLatencyMs
	}
	return true, p.lastLatencyMs
}

func (p *CarrierPool) Status(now time.Time, evidenceTTL time.Duration) DirectionStatus {
	live := p.LiveCarrierCount()
	verified, _ := p.IsVerifiedHealthy(now, evidenceTTL)
	p.mu.Lock()
	defer p.mu.Unlock()
	// For exit side (which does not initiate probes), healthy means live carriers > 0.
	healthy := verified
	if p.spec.LocalRole == RoleExit {
		healthy = live > 0
	}
	return DirectionStatus{
		Direction:       p.direction,
		Healthy:         healthy,
		DesiredCarriers: p.desired,
		LiveCarriers:    live,
		ActiveStreams:   int(p.activeStreams.Load()),
		LatencyMs:       p.lastLatencyMs,
		EndpointID:      p.lastEndpointID,
		Transport:       p.lastTransport,
		LastCheckedAt:   p.lastCheckedAt,
		FailureClass:    p.lastFailureClass,
	}
}

// DrainAndClose stops assigning new streams, waits up to timeout for active streams to drain, and tears down.
func (p *CarrierPool) DrainAndClose(timeout time.Duration) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.draining = true
	for _, c := range p.carriers {
		c.draining.Store(true)
	}
	p.mu.Unlock()

	if timeout > 0 {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) && p.activeStreams.Load() > 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	p.Close()
}

// Close immediately cancels dialers, closes listeners and carriers, and waits for goroutines to exit.
func (p *CarrierPool) Close() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	p.draining = true
	lns := append([]net.Listener(nil), p.listeners...)
	p.listeners = nil
	cs := append([]*carrierEntry(nil), p.carriers...)
	p.carriers = nil
	p.mu.Unlock()

	p.cancel()
	for _, ln := range lns {
		_ = ln.Close()
	}
	for _, c := range cs {
		if c.session != nil {
			_ = c.session.Close()
		}
		if c.conn != nil {
			_ = c.conn.Close()
		}
	}
	p.wg.Wait()
}
