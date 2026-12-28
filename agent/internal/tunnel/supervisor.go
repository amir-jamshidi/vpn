package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// managedLink holds the live runtime for one tunnel link (single or dual-pool automatic).
type managedLink struct {
	spec         LinkSpec
	payloadHash  string
	state        string // "staged" | "active" | "draining" | "stopped"
	stagedUntil  time.Time
	startedAt    time.Time
	counterEpoch string
	trust        *TrustBundle
	logs         *RingLog

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	forwardPool *CarrierPool
	reversePool *CarrierPool

	loopbackLn  net.Listener
	serviceLns  []net.Listener
	serviceUDPs []net.PacketConn

	mu               sync.Mutex
	activeDirection  string
	lastSwitchAt     *time.Time
	lastSwitchReason string
	switchCount      int
	stopped          bool

	bytesSent     atomic.Int64
	bytesReceived atomic.Int64
	overheadBytes atomic.Int64
	stalls        atomic.Int64
}

func newCounterEpoch() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%d-%s", time.Now().UTC().Unix(), hex.EncodeToString(b))
}

func (ml *managedLink) stallTimeout() time.Duration {
	if ml.spec.StallTimeoutSec > 0 {
		return time.Duration(ml.spec.StallTimeoutSec) * time.Second
	}
	return GetPresetBudget(ml.spec.Preset).StallWriteTimeout
}

func (ml *managedLink) probeInterval() time.Duration {
	if ml.spec.ProbeIntervalMs > 0 {
		return time.Duration(ml.spec.ProbeIntervalMs) * time.Millisecond
	}
	return AutoProbeInterval
}

func (ml *managedLink) probeTimeout() time.Duration {
	if ml.spec.ProbeTimeoutMs > 0 {
		return time.Duration(ml.spec.ProbeTimeoutMs) * time.Millisecond
	}
	return AutoProbeTimeout
}

func (ml *managedLink) evidenceTTL() time.Duration {
	if ml.spec.EvidenceTTLMs > 0 {
		return time.Duration(ml.spec.EvidenceTTLMs) * time.Millisecond
	}
	return AutoEvidenceTTL
}

func (ml *managedLink) start() error {
	fwdSlots, revSlots := ml.spec.ComputeSlots()
	var fwdEPs, revEPs []EndpointSpec
	for _, ep := range ml.spec.Endpoints {
		if ep.Direction == ModeForward {
			fwdEPs = append(fwdEPs, ep)
		} else if ep.Direction == ModeReverse {
			revEPs = append(revEPs, ep)
		}
	}

	var exitHandler func(net.Conn)
	if ml.spec.LocalRole == RoleExit {
		exitHandler = ml.handleExitStream
	}

	if fwdSlots > 0 {
		ml.forwardPool = NewCarrierPool(ml.ctx, ml.spec, ModeForward, fwdSlots, fwdEPs, ml.trust, ml.logs, exitHandler)
		if err := ml.forwardPool.Start(); err != nil {
			ml.stopNow()
			return err
		}
	}
	if revSlots > 0 {
		ml.reversePool = NewCarrierPool(ml.ctx, ml.spec, ModeReverse, revSlots, revEPs, ml.trust, ml.logs, exitHandler)
		if err := ml.reversePool.Start(); err != nil {
			ml.stopNow()
			return err
		}
	}

	// Set initial active direction on edge
	if ml.spec.LocalRole == RoleEdge {
		switch ml.spec.Mode {
		case ModeForward:
			ml.activeDirection = ModeForward
		case ModeReverse:
			ml.activeDirection = ModeReverse
		case ModeAutomatic:
			ml.activeDirection = ModeForward // updated once probes complete
		}
		if err := ml.startEdgeLoopback(); err != nil {
			ml.stopNow()
			return err
		}
		if err := ml.startServiceMaps(); err != nil {
			ml.stopNow()
			return err
		}
		ml.wg.Add(1)
		go ml.probeAndFailoverLoop()
	}

	return nil
}

func (ml *managedLink) startEdgeLoopback() error {
	if ml.spec.LoopbackPort <= 0 {
		return nil
	}
	addr := ml.spec.LoopbackAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(addr, strconv.Itoa(ml.spec.LoopbackPort)))
	if err != nil {
		return fmt.Errorf("bind loopback %s:%d: %w", addr, ml.spec.LoopbackPort, err)
	}
	ml.loopbackLn = ln
	ml.wg.Add(1)
	go func() {
		defer ml.wg.Done()
		for {
			localConn, err := ln.Accept()
			if err != nil {
				return
			}
			ml.wg.Add(1)
			go func(c net.Conn) {
				defer ml.wg.Done()
				ml.handleEdgeBackboneConn(c)
			}(localConn)
		}
	}()
	return nil
}

func (ml *managedLink) active() bool {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return ml.state == "active" && !ml.stopped
}

func (ml *managedLink) selectEdgePool() (*CarrierPool, string, error) {
	if !ml.active() {
		return nil, "", errors.New("link is not active")
	}
	now := time.Now().UTC()
	ttl := ml.evidenceTTL()

	if ml.spec.Mode == ModeForward || ml.spec.Mode == ModeReverse {
		pool := ml.forwardPool
		if ml.spec.Mode == ModeReverse {
			pool = ml.reversePool
		}
		if pool != nil {
			if ok, _ := pool.IsVerifiedHealthy(now, ttl); ok {
				return pool, ml.spec.Mode, nil
			}
		}
		return nil, "", fmt.Errorf("%s pool has no verified carriers", ml.spec.Mode)
	}

	// Automatic mode: edge selects locally without backend round-trip or Xray restart.
	ml.mu.Lock()
	cur := ml.activeDirection
	ml.mu.Unlock()

	fwdOK, fwdLat := false, 0
	revOK, revLat := false, 0
	if ml.forwardPool != nil {
		fwdOK, fwdLat = ml.forwardPool.IsVerifiedHealthy(now, ttl)
	}
	if ml.reversePool != nil {
		revOK, revLat = ml.reversePool.IsVerifiedHealthy(now, ttl)
	}

	// Keep current active direction while it is verified healthy (avoid flapping on minor latency jitter).
	if cur == ModeForward && fwdOK {
		return ml.forwardPool, ModeForward, nil
	}
	if cur == ModeReverse && revOK {
		return ml.reversePool, ModeReverse, nil
	}

	// Immediate local switch to verified standby when active pool fails or has no usable carriers.
	if fwdOK && !revOK {
		ml.recordSwitch(ModeForward, "active_unhealthy_switch_to_forward")
		return ml.forwardPool, ModeForward, nil
	}
	if revOK && !fwdOK {
		ml.recordSwitch(ModeReverse, "active_unhealthy_switch_to_reverse")
		return ml.reversePool, ModeReverse, nil
	}
	if fwdOK && revOK {
		// Both healthy (e.g. startup): pick lower latency, preferring forward on tie.
		if revLat > 0 && (fwdLat == 0 || revLat < fwdLat) {
			ml.recordSwitch(ModeReverse, "lower_latency_reverse")
			return ml.reversePool, ModeReverse, nil
		}
		ml.recordSwitch(ModeForward, "startup_or_tie_forward")
		return ml.forwardPool, ModeForward, nil
	}

	// Neither direction qualifies: fail closed (block new streams)!
	return nil, "", errors.New("automatic mode: neither forward nor reverse direction is healthy")
}

func (ml *managedLink) recordSwitch(newDir, reason string) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	if ml.activeDirection == newDir {
		return
	}
	now := time.Now().UTC()
	prev := ml.activeDirection
	ml.activeDirection = newDir
	ml.lastSwitchAt = &now
	ml.lastSwitchReason = reason
	ml.switchCount++
	if ml.logs != nil {
		ml.logs.Add("warn", "direction_switch", fmt.Sprintf("switched %s -> %s (%s)", prev, newDir, reason))
	}
}

func (ml *managedLink) probeAndFailoverLoop() {
	defer ml.wg.Done()

	// Run initial probe shortly after startup so healthy directions are verified quickly.
	runOnce := func(initial bool) {
		pctx, pcancel := context.WithTimeout(ml.ctx, ml.probeTimeout())
		defer pcancel()

		var wg sync.WaitGroup
		var fwdOK, revOK bool
		var fwdLat, revLat int

		if ml.forwardPool != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, lat, _ := ml.forwardPool.Probe(pctx)
				fwdOK, fwdLat = ok, lat
			}()
		}
		if ml.reversePool != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, lat, _ := ml.reversePool.Probe(pctx)
				revOK, revLat = ok, lat
			}()
		}
		wg.Wait()

		if ml.spec.Mode == ModeAutomatic {
			if initial && fwdOK && revOK {
				if revLat < fwdLat {
					ml.mu.Lock()
					ml.activeDirection = ModeReverse
					ml.mu.Unlock()
				} else {
					ml.mu.Lock()
					ml.activeDirection = ModeForward
					ml.mu.Unlock()
				}
				return
			}
			// Trigger local selection check to switch immediately if active direction failed.
			_, _, _ = ml.selectEdgePool()
		}
	}

	select {
	case <-ml.ctx.Done():
		return
	case <-time.After(150 * time.Millisecond):
		runOnce(true)
	}

	ticker := time.NewTicker(ml.probeInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ml.ctx.Done():
			return
		case <-ticker.C:
			runOnce(false)
		}
	}
}

func (ml *managedLink) handleEdgeBackboneConn(localConn net.Conn) {
	defer localConn.Close()
	pool, _, err := ml.selectEdgePool()
	if err != nil {
		if ml.logs != nil {
			ml.logs.Add("warn", "pool_select_failed", err.Error())
		}
		return
	}
	octx, ocancel := context.WithTimeout(ml.ctx, DefaultStreamOpenTimeout)
	stream, release, err := pool.OpenStream(octx)
	ocancel()
	if err != nil {
		if ml.logs != nil {
			ml.logs.Add("warn", "stream_open_failed", ClassifyError(err))
		}
		return
	}
	defer release()
	defer stream.Close()

	if err := WriteStreamHeader(stream, StreamKindBackbone, 0); err != nil {
		return
	}
	defer context.AfterFunc(ml.ctx, func() { _ = localConn.Close() })()
	RelayBidirectional(localConn, stream, ml.stallTimeout(), &ml.bytesSent, &ml.bytesReceived, &ml.stalls)
}

func (ml *managedLink) handleExitStream(stream net.Conn) {
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(DefaultStreamOpenTimeout))
	kind, svcIdx, err := ReadStreamHeader(stream)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		if ml.logs != nil {
			ml.logs.Add("warn", "exit_header_err", err.Error())
		}
		return
	}

	if kind != StreamKindProbe && !ml.active() {
		return
	}

	backboneTarget := ml.spec.BackboneTarget
	if backboneTarget == "" {
		backboneTarget = "127.0.0.1:2087"
	}

	switch kind {
	case StreamKindProbe:
		// Verify local exit Xray backbone socket is accepting connections.
		d := net.Dialer{Timeout: ml.probeTimeout()}
		conn, err := d.DialContext(ml.ctx, "tcp", backboneTarget)
		if err != nil {
			_, _ = stream.Write([]byte{0x01})
			return
		}
		_ = conn.Close()
		_, _ = stream.Write([]byte{0x00})

	case StreamKindBackbone:
		// Fixed destination ONLY — never accept arbitrary target from peer!
		d := net.Dialer{Timeout: DefaultStreamOpenTimeout}
		dst, err := d.DialContext(ml.ctx, "tcp", backboneTarget)
		if err != nil {
			return
		}
		defer dst.Close()
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		defer context.AfterFunc(ml.ctx, func() { _ = dst.Close() })()
		RelayBidirectional(dst, stream, ml.stallTimeout(), &ml.bytesSent, &ml.bytesReceived, &ml.stalls)

	case StreamKindServiceTCP:
		if int(svcIdx) >= len(ml.spec.ServiceMaps) {
			return
		}
		sm := ml.spec.ServiceMaps[svcIdx]
		if sm.Protocol != "tcp" || (sm.RemoteHost != "127.0.0.1" && sm.RemoteHost != "::1") {
			return
		}
		target := net.JoinHostPort(sm.RemoteHost, strconv.Itoa(sm.RemotePort))
		d := net.Dialer{Timeout: DefaultStreamOpenTimeout}
		dst, err := d.DialContext(ml.ctx, "tcp", target)
		if err != nil {
			return
		}
		defer dst.Close()
		defer context.AfterFunc(ml.ctx, func() { _ = dst.Close() })()
		RelayBidirectional(dst, stream, ml.stallTimeout(), &ml.bytesSent, &ml.bytesReceived, &ml.stalls)

	case StreamKindServiceUDP:
		if int(svcIdx) >= len(ml.spec.ServiceMaps) {
			return
		}
		sm := ml.spec.ServiceMaps[svcIdx]
		if sm.Protocol != "udp" || (sm.RemoteHost != "127.0.0.1" && sm.RemoteHost != "::1") {
			return
		}
		target := net.JoinHostPort(sm.RemoteHost, strconv.Itoa(sm.RemotePort))
		udpConn, err := net.DialTimeout("udp", target, DefaultStreamOpenTimeout)
		if err != nil {
			return
		}
		defer udpConn.Close()
		defer context.AfterFunc(ml.ctx, func() { _ = udpConn.Close() })()
		idle := time.Duration(sm.IdleSec) * time.Second
		if idle <= 0 {
			idle = 60 * time.Second
		}
		ml.relayExitUDPStream(stream, udpConn, idle)
	}
}

func (ml *managedLink) relayExitUDPStream(stream net.Conn, udpConn net.Conn, idle time.Duration) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, maxUDPDatagramSize)
		for {
			_ = udpConn.SetReadDeadline(time.Now().Add(idle))
			n, err := udpConn.Read(buf)
			if err != nil {
				_ = stream.Close()
				return
			}
			ml.bytesSent.Add(int64(n))
			if err := WriteUDPFrame(stream, buf[:n]); err != nil {
				return
			}
		}
	}()

	for {
		_ = stream.SetReadDeadline(time.Now().Add(idle))
		pkt, err := ReadUDPFrame(stream)
		if err != nil {
			_ = udpConn.Close()
			break
		}
		ml.bytesReceived.Add(int64(len(pkt)))
		if _, err := udpConn.Write(pkt); err != nil {
			_ = udpConn.Close()
			break
		}
	}
	<-done
}

// startServiceMaps binds explicitly registered TCP & UDP service ports on the edge agent.
func (ml *managedLink) startServiceMaps() error {
	for idx, sm := range ml.spec.ServiceMaps {
		endPort := sm.LocalPort
		if sm.LocalEnd >= sm.LocalPort {
			endPort = sm.LocalEnd
		}
		for p := sm.LocalPort; p <= endPort; p++ {
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(p))
			if sm.Protocol == "tcp" {
				ln, err := net.Listen("tcp", addr)
				if err != nil {
					return fmt.Errorf("service map %s tcp %s: %w", sm.Name, addr, err)
				}
				ml.serviceLns = append(ml.serviceLns, ln)
				svcIdx := uint16(idx)
				proxyV2 := sm.ProxyProto2
				ml.wg.Add(1)
				go func(l net.Listener) {
					defer ml.wg.Done()
					for {
						c, err := l.Accept()
						if err != nil {
							return
						}
						ml.wg.Add(1)
						go func(local net.Conn) {
							defer ml.wg.Done()
							defer local.Close()
							pool, _, err := ml.selectEdgePool()
							if err != nil {
								return
							}
							octx, ocancel := context.WithTimeout(ml.ctx, DefaultStreamOpenTimeout)
							st, release, err := pool.OpenStream(octx)
							ocancel()
							if err != nil {
								return
							}
							defer release()
							defer st.Close()
							if err := WriteStreamHeader(st, StreamKindServiceTCP, svcIdx); err != nil {
								return
							}
							if proxyV2 {
								hdr, herr := EncodeProxyProtoV2(local.RemoteAddr(), local.LocalAddr())
								if herr != nil || writeRelayData(st, hdr, ml.stallTimeout()) != nil {
									return
								}
							}
							defer context.AfterFunc(ml.ctx, func() { _ = local.Close() })()
							RelayBidirectional(local, st, ml.stallTimeout(), &ml.bytesSent, &ml.bytesReceived, &ml.stalls)
						}(c)
					}
				}(ln)
			} else if sm.Protocol == "udp" {
				pc, err := net.ListenPacket("udp", addr)
				if err != nil {
					return fmt.Errorf("service map %s udp %s: %w", sm.Name, addr, err)
				}
				ml.serviceUDPs = append(ml.serviceUDPs, pc)
				ml.wg.Add(1)
				go ml.serveEdgeUDPMap(pc, uint16(idx), sm)
			}
		}
	}
	return nil
}

func (ml *managedLink) serveEdgeUDPMap(pc net.PacketConn, svcIdx uint16, sm ServicePortMap) {
	defer ml.wg.Done()
	maxFlows := sm.MaxFlows
	if maxFlows <= 0 {
		maxFlows = 256
	}
	idle := time.Duration(sm.IdleSec) * time.Second
	if idle <= 0 {
		idle = 60 * time.Second
	}

	type udpFlow struct {
		stream   net.Conn
		release  func()
		lastUsed time.Time
	}
	var mu sync.Mutex
	flows := map[string]*udpFlow{}
	defer func() {
		mu.Lock()
		for _, f := range flows {
			_ = f.stream.Close()
			f.release()
		}
		mu.Unlock()
	}()

	buf := make([]byte, maxUDPDatagramSize)
	for {
		n, clientAddr, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		key := clientAddr.String()
		mu.Lock()
		// Expire idle flows
		now := time.Now()
		for k, f := range flows {
			if now.Sub(f.lastUsed) > idle {
				_ = f.stream.Close()
				f.release()
				delete(flows, k)
			}
		}
		flow, exists := flows[key]
		if !exists {
			if len(flows) >= maxFlows {
				mu.Unlock()
				continue
			}
			mu.Unlock()
			pool, _, perr := ml.selectEdgePool()
			if perr != nil {
				continue
			}
			octx, ocancel := context.WithTimeout(ml.ctx, DefaultStreamOpenTimeout)
			st, rel, serr := pool.OpenStream(octx)
			ocancel()
			if serr != nil {
				continue
			}
			if herr := WriteStreamHeader(st, StreamKindServiceUDP, svcIdx); herr != nil {
				_ = st.Close()
				rel()
				continue
			}
			flow = &udpFlow{stream: st, release: rel, lastUsed: time.Now()}
			mu.Lock()
			flows[key] = flow
			mu.Unlock()

			// Reader goroutine returns UDP datagrams back to clientAddr
			go func(cAddr net.Addr, f *udpFlow, k string) {
				defer func() {
					mu.Lock()
					if flows[k] == f {
						delete(flows, k)
					}
					mu.Unlock()
					_ = f.stream.Close()
					f.release()
				}()
				for {
					_ = f.stream.SetReadDeadline(time.Now().Add(idle))
					pkt, rerr := ReadUDPFrame(f.stream)
					if rerr != nil {
						return
					}
					ml.bytesReceived.Add(int64(len(pkt)))
					_, _ = pc.WriteTo(pkt, cAddr)
				}
			}(clientAddr, flow, key)
		} else {
			flow.lastUsed = now
			mu.Unlock()
		}

		ml.bytesSent.Add(int64(n))
		_ = WriteUDPFrame(flow.stream, buf[:n])
	}
}

func (ml *managedLink) testDirections(ctx context.Context) map[string]DirectionStatus {
	res := map[string]DirectionStatus{}
	for _, pool := range []*CarrierPool{ml.forwardPool, ml.reversePool} {
		if pool == nil {
			continue
		}
		var ok bool
		if ml.spec.LocalRole == RoleEdge {
			ok, _, _ = pool.Probe(ctx)
		}
		status := pool.Status(time.Now().UTC(), ml.evidenceTTL())
		// A cutover needs a successful probe now, even when the rolling
		// health verdict tolerates one intermittent failure.
		if ml.spec.LocalRole == RoleEdge && !ok {
			status.Healthy = false
		}
		res[pool.direction] = status
	}
	return res
}

func (ml *managedLink) status() LinkStatus {
	now := time.Now().UTC()
	ttl := ml.evidenceTTL()
	var dirs []DirectionStatus
	var desired, live, activeStreams int
	var reconnects int64
	var lastSuccess *time.Time
	var lastFailure string
	var rttPtr *int

	if ml.forwardPool != nil {
		ds := ml.forwardPool.Status(now, ttl)
		dirs = append(dirs, ds)
		desired += ds.DesiredCarriers
		live += ds.LiveCarriers
		activeStreams += ds.ActiveStreams
		reconnects += ml.forwardPool.reconnects.Load()
		if ds.LatencyMs > 0 {
			lat := ds.LatencyMs
			rttPtr = &lat
		}
		if ds.FailureClass != "" {
			lastFailure = ds.FailureClass
		}
		ml.forwardPool.mu.Lock()
		if ml.forwardPool.lastSuccessAt != nil {
			t := *ml.forwardPool.lastSuccessAt
			lastSuccess = &t
		}
		ml.forwardPool.mu.Unlock()
	}
	if ml.reversePool != nil {
		ds := ml.reversePool.Status(now, ttl)
		dirs = append(dirs, ds)
		desired += ds.DesiredCarriers
		live += ds.LiveCarriers
		activeStreams += ds.ActiveStreams
		reconnects += ml.reversePool.reconnects.Load()
		if rttPtr == nil && ds.LatencyMs > 0 {
			lat := ds.LatencyMs
			rttPtr = &lat
		}
		if lastFailure == "" && ds.FailureClass != "" {
			lastFailure = ds.FailureClass
		}
		ml.reversePool.mu.Lock()
		if ml.reversePool.lastSuccessAt != nil && (lastSuccess == nil || ml.reversePool.lastSuccessAt.After(*lastSuccess)) {
			t := *ml.reversePool.lastSuccessAt
			lastSuccess = &t
		}
		ml.reversePool.mu.Unlock()
	}

	redundancy := "unknown"
	if ml.spec.Mode == ModeAutomatic {
		fwdHealthy := len(dirs) > 0 && dirs[0].Healthy
		revHealthy := len(dirs) > 1 && dirs[1].Healthy
		switch {
		case fwdHealthy && revHealthy:
			redundancy = "both_healthy"
		case fwdHealthy || revHealthy:
			redundancy = "degraded_redundancy"
		default:
			redundancy = "down"
		}
	} else {
		if len(dirs) == 1 && dirs[0].Healthy {
			redundancy = "single_healthy"
		} else {
			redundancy = "down"
		}
	}

	ml.mu.Lock()
	activeDir := ml.activeDirection
	lastSwitch := ml.lastSwitchAt
	switchReason := ml.lastSwitchReason
	switchCount := ml.switchCount
	state := ml.state
	ml.mu.Unlock()

	return LinkStatus{
		LinkID:           ml.spec.LinkID,
		Name:             ml.spec.Name,
		Revision:         ml.spec.Revision,
		State:            state,
		Mode:             ml.spec.Mode,
		ActiveDirection:  activeDir,
		RedundancyState:  redundancy,
		LastSwitchAt:     lastSwitch,
		LastSwitchReason: switchReason,
		SwitchCount:      switchCount,
		DesiredCarriers:  desired,
		LiveCarriers:     live,
		ActiveStreams:    activeStreams,
		BytesSent:        ml.bytesSent.Load(),
		BytesReceived:    ml.bytesReceived.Load(),
		OverheadBytes:    ml.overheadBytes.Load(),
		Reconnects:       reconnects,
		Stalls:           ml.stalls.Load(),
		AgeSeconds:       int64(time.Since(ml.startedAt).Seconds()),
		RTTMs:            rttPtr,
		LastSuccessAt:    lastSuccess,
		LastFailureClass: lastFailure,
		CounterEpoch:     ml.counterEpoch,
		Directions:       dirs,
	}
}

func (ml *managedLink) drainAndStop(timeout time.Duration) {
	ml.mu.Lock()
	if ml.stopped {
		ml.mu.Unlock()
		return
	}
	ml.state = "draining"
	ml.mu.Unlock()

	if ml.loopbackLn != nil {
		_ = ml.loopbackLn.Close()
	}
	for _, ln := range ml.serviceLns {
		_ = ln.Close()
	}
	for _, pc := range ml.serviceUDPs {
		_ = pc.Close()
	}
	if ml.forwardPool != nil {
		ml.forwardPool.DrainAndClose(timeout)
	}
	if ml.reversePool != nil {
		ml.reversePool.DrainAndClose(timeout)
	}
	ml.stopNow()
}

func (ml *managedLink) stopNow() {
	ml.mu.Lock()
	if ml.stopped {
		ml.mu.Unlock()
		return
	}
	ml.stopped = true
	ml.state = "stopped"
	ml.mu.Unlock()

	ml.cancel()
	if ml.loopbackLn != nil {
		_ = ml.loopbackLn.Close()
	}
	for _, ln := range ml.serviceLns {
		_ = ln.Close()
	}
	for _, pc := range ml.serviceUDPs {
		_ = pc.Close()
	}
	if ml.forwardPool != nil {
		ml.forwardPool.Close()
	}
	if ml.reversePool != nil {
		ml.reversePool.Close()
	}
	ml.wg.Wait()
}

// Supervisor coordinates all tunnel links on a node agent with monotonic revisions,
// staged listener lease expiration, kill-switch/offline-lease enforcement, and redacted logging.
type Supervisor struct {
	changeMu   sync.Mutex // serialize prepare, activate, remove and restart
	mu         sync.Mutex
	generation uint64 // invalidates in-flight starts on kill or lease expiry
	trust      *TrustBundle
	killed     bool
	active     map[string]*managedLink
	staged     map[string]*managedLink
	maxRev     map[string]int64
	stopCh     chan struct{}
	stopped    bool
}

func NewSupervisor(trust *TrustBundle) *Supervisor {
	s := &Supervisor{
		trust:  trust,
		active: map[string]*managedLink{},
		staged: map[string]*managedLink{},
		maxRev: map[string]int64{},
		stopCh: make(chan struct{}),
	}
	go s.expireStagedLoop()
	return s
}

func (s *Supervisor) expireStagedLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			now := time.Now().UTC()
			var expired []*managedLink
			s.mu.Lock()
			for id, ml := range s.staged {
				if !ml.stagedUntil.IsZero() && now.After(ml.stagedUntil) {
					expired = append(expired, ml)
					delete(s.staged, id)
				}
			}
			s.mu.Unlock()
			for _, ml := range expired {
				ml.stopNow()
			}
		}
	}
}

func hashSpec(spec LinkSpec) string {
	b, _ := json.Marshal(spec)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validateSpec(spec LinkSpec) error {
	if spec.LocalNodeID == "" || spec.PeerNodeID == "" || spec.LocalNodeID == spec.PeerNodeID || len(spec.LinkSecret) < 32 {
		return errors.New("distinct node identities and a scoped link secret are required")
	}
	if spec.Mode != ModeForward && spec.Mode != ModeReverse && spec.Mode != ModeAutomatic {
		return fmt.Errorf("unsupported pooled tunnel mode %q", spec.Mode)
	}
	if spec.CarrierCount < 1 || spec.CarrierCount > 8 || (spec.Mode == ModeAutomatic && spec.CarrierCount < 2) {
		return errors.New("invalid tunnel carrier count")
	}
	if spec.LocalRole == RoleEdge {
		if spec.LoopbackPort < 1024 || spec.LoopbackPort > 65535 ||
			(spec.LoopbackAddr != "" && !net.ParseIP(spec.LoopbackAddr).IsLoopback()) {
			return errors.New("invalid tunnel loopback socket")
		}
	}
	if spec.LocalRole == RoleExit && spec.BackboneTarget != "" {
		host, _, err := net.SplitHostPort(spec.BackboneTarget)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return errors.New("exit backbone must use a loopback socket")
		}
	}
	if len(spec.Endpoints) > 32 || len(spec.ServiceMaps) > 32 {
		return errors.New("too many tunnel endpoints or service maps")
	}
	for _, ep := range spec.Endpoints {
		if ep.Direction != ModeForward && ep.Direction != ModeReverse || ep.PeerAddress == "" || ep.Port < 1 || ep.Port > 65535 {
			return errors.New("invalid tunnel endpoint")
		}
		a, ok := GetAdapter(ep.Transport)
		if !ok || (a.Experimental() && !spec.LabMode) {
			return fmt.Errorf("unsupported or disabled transport %q", ep.Transport)
		}
		if a.RequiresTLS() && spec.PeerExpectedCN == "" {
			return errors.New("expected TLS peer identity is required")
		}
	}
	for _, sm := range spec.ServiceMaps {
		if sm.LocalPort < 1024 || sm.LocalPort > 65535 || sm.LocalEnd > 65535 || (sm.LocalEnd != 0 && sm.LocalEnd < sm.LocalPort) || sm.LocalEnd-sm.LocalPort > 64 ||
			(sm.RemoteHost != "127.0.0.1" && sm.RemoteHost != "::1") || sm.RemotePort < 1 || sm.RemotePort > 65535 ||
			(sm.Protocol != "tcp" && sm.Protocol != "udp") || (sm.ProxyProto2 && sm.Protocol != "tcp") {
			return errors.New("invalid service port map or unsupported PROXY protocol")
		}
	}
	return nil
}

// Prepare stages a link at spec.Revision.
// Identical retries at the same revision succeed idempotently; different payloads at the same revision fail;
// lower revisions are rejected as stale.
func (s *Supervisor) Prepare(spec LinkSpec) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	if spec.LinkID == "" || spec.Revision <= 0 {
		return errors.New("link_id and positive revision are required")
	}
	if spec.LocalRole != RoleEdge && spec.LocalRole != RoleExit {
		return fmt.Errorf("invalid local_role %q", spec.LocalRole)
	}
	if err := validateSpec(spec); err != nil {
		return err
	}
	h := hashSpec(spec)

	s.mu.Lock()
	generation := s.generation
	if s.killed || s.stopped {
		s.mu.Unlock()
		return errors.New("agent is stopped or killed")
	}
	// Idempotency & monotonicity check against active and staged revisions
	if act, ok := s.active[spec.LinkID]; ok {
		if spec.Revision < act.spec.Revision {
			s.mu.Unlock()
			return fmt.Errorf("stale revision %d < active %d", spec.Revision, act.spec.Revision)
		}
		if spec.Revision == act.spec.Revision {
			s.mu.Unlock()
			if act.payloadHash == h {
				return nil
			}
			return fmt.Errorf("conflicting payload at revision %d", spec.Revision)
		}
	}
	if stg, ok := s.staged[spec.LinkID]; ok {
		if spec.Revision < stg.spec.Revision {
			s.mu.Unlock()
			return fmt.Errorf("stale revision %d < staged %d", spec.Revision, stg.spec.Revision)
		}
		if spec.Revision == stg.spec.Revision {
			s.mu.Unlock()
			if stg.payloadHash == h {
				return nil
			}
			return fmt.Errorf("conflicting payload at staged revision %d", spec.Revision)
		}
		// Replace older staged candidate
		delete(s.staged, spec.LinkID)
		s.mu.Unlock()
		stg.stopNow()
		s.mu.Lock()
	}
	if prevMax, ok := s.maxRev[spec.LinkID]; ok && spec.Revision < prevMax {
		s.mu.Unlock()
		return fmt.Errorf("stale revision %d < previous %d", spec.Revision, prevMax)
	}
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	ml := &managedLink{
		spec:         spec,
		payloadHash:  h,
		state:        "staged",
		stagedUntil:  time.Now().UTC().Add(DefaultStageLeaseTTL),
		startedAt:    time.Now().UTC(),
		counterEpoch: newCounterEpoch(),
		trust:        s.trust,
		logs:         NewRingLog(200),
		ctx:          ctx,
		cancel:       cancel,
	}
	if err := ml.start(); err != nil {
		return err
	}

	s.mu.Lock()
	if s.killed || s.stopped || s.generation != generation {
		s.mu.Unlock()
		ml.stopNow()
		return errors.New("agent killed during prepare")
	}
	s.staged[spec.LinkID] = ml
	if spec.Revision > s.maxRev[spec.LinkID] {
		s.maxRev[spec.LinkID] = spec.Revision
	}
	s.mu.Unlock()
	return nil
}

// Activate promotes a staged revision to active and gracefully drains any previous generation.
func (s *Supervisor) Activate(linkID string, revision int64) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	s.mu.Lock()
	if s.killed {
		s.mu.Unlock()
		return errors.New("agent is in emergency kill-switch state")
	}
	if act, ok := s.active[linkID]; ok && act.spec.Revision == revision {
		s.mu.Unlock()
		return nil // idempotent retry
	}
	stg, ok := s.staged[linkID]
	if !ok || stg.spec.Revision != revision {
		s.mu.Unlock()
		return fmt.Errorf("staged link %s at revision %d not found", linkID, revision)
	}
	old := s.active[linkID]
	stg.mu.Lock()
	stg.state = "active"
	stg.stagedUntil = time.Time{}
	stg.mu.Unlock()
	s.active[linkID] = stg
	delete(s.staged, linkID)
	s.mu.Unlock()

	if old != nil {
		go old.drainAndStop(DefaultDrainTimeout)
	}
	return nil
}

// Remove stops and removes both staged and active generations of a link.
func (s *Supervisor) Remove(linkID string, drain bool) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	s.mu.Lock()
	act := s.active[linkID]
	stg := s.staged[linkID]
	delete(s.active, linkID)
	delete(s.staged, linkID)
	s.mu.Unlock()

	if stg != nil {
		stg.stopNow()
	}
	if act != nil {
		if drain {
			act.drainAndStop(DefaultDrainTimeout)
		} else {
			act.stopNow()
		}
	}
	return nil
}

// TestRevision probes only the generation the control plane intends to activate.
func (s *Supervisor) TestRevision(ctx context.Context, linkID string, revision int64) (map[string]DirectionStatus, error) {
	s.mu.Lock()
	ml := s.staged[linkID]
	if ml == nil {
		ml = s.active[linkID]
	}
	s.mu.Unlock()
	if ml == nil || ml.spec.Revision != revision {
		return nil, errors.New("requested tunnel revision is not prepared")
	}
	return ml.testDirections(ctx), nil
}

// Action performs operator link actions: start, stop, drain, restart, or test.
func (s *Supervisor) Action(ctx context.Context, linkID, action string) (any, error) {
	if action != "test" {
		s.changeMu.Lock()
		defer s.changeMu.Unlock()
	}
	s.mu.Lock()
	generation := s.generation
	ml := s.active[linkID]
	if ml == nil && action == "test" {
		ml = s.staged[linkID]
	}
	s.mu.Unlock()
	if ml == nil {
		return nil, fmt.Errorf("link %s not found", linkID)
	}

	switch action {
	case "test":
		return ml.testDirections(ctx), nil
	case "drain":
		ml.drainAndStop(DefaultDrainTimeout)
		return map[string]string{"status": "drained"}, nil
	case "stop":
		ml.stopNow()
		return map[string]string{"status": "stopped"}, nil
	case "restart", "start":
		spec := ml.spec
		s.mu.Lock()
		if s.killed {
			s.mu.Unlock()
			return nil, errors.New("agent is killed")
		}
		delete(s.active, linkID)
		s.mu.Unlock()
		ml.stopNow()

		nctx, ncancel := context.WithCancel(context.Background())
		restarted := &managedLink{
			spec:         spec,
			payloadHash:  ml.payloadHash,
			state:        "active",
			startedAt:    time.Now().UTC(),
			counterEpoch: newCounterEpoch(),
			trust:        s.trust,
			logs:         ml.logs,
			ctx:          nctx,
			cancel:       ncancel,
		}
		if err := restarted.start(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.killed || s.stopped || generation != s.generation {
			s.mu.Unlock()
			restarted.stopNow()
			return nil, errors.New("restart interrupted by shutdown, kill or lease expiry")
		}
		s.active[linkID] = restarted
		s.mu.Unlock()
		return map[string]string{"status": "started"}, nil
	default:
		return nil, fmt.Errorf("unsupported action %q", action)
	}
}

// Status returns live telemetry for all active and staged links.
func (s *Supervisor) Status() []LinkStatus {
	s.mu.Lock()
	var list []*managedLink
	for _, ml := range s.active {
		list = append(list, ml)
	}
	for _, ml := range s.staged {
		list = append(list, ml)
	}
	s.mu.Unlock()

	out := make([]LinkStatus, 0, len(list))
	for _, ml := range list {
		out = append(out, ml.status())
	}
	return out
}

// Logs returns redacted, time-bounded logs for a link.
func (s *Supervisor) Logs(linkID string, since time.Time) []LogEntry {
	s.mu.Lock()
	ml := s.active[linkID]
	if ml == nil {
		ml = s.staged[linkID]
	}
	s.mu.Unlock()
	if ml == nil || ml.logs == nil {
		return []LogEntry{}
	}
	return ml.logs.List(since)
}

// SetKillSwitch enforces kill state across all tunnel listeners, reconnect loops, and live streams
// even when Xray is already stopped.
func (s *Supervisor) SetKillSwitch(kill bool) {
	s.mu.Lock()
	s.killed = kill
	if !kill {
		s.mu.Unlock()
		return
	}
	s.generation++
	var all []*managedLink
	for id, ml := range s.active {
		all = append(all, ml)
		delete(s.active, id)
	}
	for id, ml := range s.staged {
		all = append(all, ml)
		delete(s.staged, id)
	}
	s.mu.Unlock()

	for _, ml := range all {
		ml.stopNow()
	}
}

// EnforceOfflineLease stops all active/staged links when the Control Plane offline lease expires.
func (s *Supervisor) EnforceOfflineLease() {
	s.mu.Lock()
	s.generation++
	var all []*managedLink
	for id, ml := range s.active {
		all = append(all, ml)
		delete(s.active, id)
	}
	for id, ml := range s.staged {
		all = append(all, ml)
		delete(s.staged, id)
	}
	s.mu.Unlock()
	for _, ml := range all {
		ml.stopNow()
	}
}

// Shutdown stops all links cleanly during routine agent shutdown.
func (s *Supervisor) Shutdown() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	close(s.stopCh)
	s.generation++
	var all []*managedLink
	for id, ml := range s.active {
		all = append(all, ml)
		delete(s.active, id)
	}
	for id, ml := range s.staged {
		all = append(all, ml)
		delete(s.staged, id)
	}
	s.mu.Unlock()

	for _, ml := range all {
		ml.stopNow()
	}
}
