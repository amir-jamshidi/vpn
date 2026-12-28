package tunnel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	StreamKindBackbone   byte = 0x01
	StreamKindProbe      byte = 0x02
	StreamKindServiceTCP byte = 0x03
	StreamKindServiceUDP byte = 0x04

	maxUDPDatagramSize = 65507
)

type streamCounters struct {
	bytesSent     *atomic.Int64
	bytesReceived *atomic.Int64
	stalls        *atomic.Int64
}

// WriteStreamHeader writes the 3-byte logical stream header [kind][serviceIndex:uint16].
func WriteStreamHeader(w io.Writer, kind byte, serviceIdx uint16) error {
	var hdr [3]byte
	hdr[0] = kind
	binary.BigEndian.PutUint16(hdr[1:3], serviceIdx)
	_, err := w.Write(hdr[:])
	return err
}

// ReadStreamHeader reads the 3-byte logical stream header.
func ReadStreamHeader(r io.Reader) (byte, uint16, error) {
	var hdr [3]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, err
	}
	return hdr[0], binary.BigEndian.Uint16(hdr[1:3]), nil
}

const (
	relayFrameData      byte = 0x01
	relayFrameHalfClose byte = 0x02
)

// Service metadata and payload both travel as DATA frames. Only the local
// service receives the raw PROXY header, after the exit decodes the frame.
func writeRelayData(dst net.Conn, data []byte, timeout time.Duration) error {
	var hdr [5]byte
	hdr[0] = relayFrameData
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(data)))
	if err := writeAllWithStallTimeout(dst, hdr[:], timeout); err != nil {
		return err
	}
	return writeAllWithStallTimeout(dst, data, timeout)
}

// RelayBidirectional copies bytes between localTCP and tunnelStream with:
// - lossless half-close framing over smux v1.5.57 (avoids smux tryHalfCloseCleanup buffer truncation)
// - per-direction stalled-write timeout (refreshed on every successful progress write)
// - isolated stream teardown so a slow reader only loses its own stream.
func RelayBidirectional(localTCP, tunnelStream net.Conn, stallTimeout time.Duration, sentCounter, recvCounter, stallCounter *atomic.Int64) {
	if stallTimeout <= 0 {
		stallTimeout = DefaultStallWriteTimeout
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// localTCP -> tunnelStream (encodes DATA and HALF_CLOSE frames)
	go func() {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		var hdr [5]byte
		for {
			nr, rerr := localTCP.Read(buf)
			if nr > 0 {
				if err := writeRelayData(tunnelStream, buf[:nr], stallTimeout); err != nil {
					if isTimeoutErr(err) && stallCounter != nil {
						stallCounter.Add(1)
					}
					_ = tunnelStream.Close()
					_ = localTCP.Close()
					return
				}
				if sentCounter != nil {
					sentCounter.Add(int64(nr))
				}
			}
			if rerr != nil {
				hdr[0] = relayFrameHalfClose
				binary.BigEndian.PutUint32(hdr[1:5], 0)
				if !errors.Is(rerr, io.EOF) || writeAllWithStallTimeout(tunnelStream, hdr[:], stallTimeout) != nil {
					_ = tunnelStream.Close()
					_ = localTCP.Close()
				}
				return
			}
		}
	}()

	// tunnelStream -> localTCP (decodes DATA and HALF_CLOSE frames)
	go func() {
		defer wg.Done()
		var hdr [5]byte
		buf := make([]byte, 32*1024)
		for {
			if _, err := io.ReadFull(tunnelStream, hdr[:]); err != nil {
				_ = localTCP.Close()
				return
			}
			kind := hdr[0]
			frameLen := int(binary.BigEndian.Uint32(hdr[1:5]))
			if kind == relayFrameHalfClose {
				if cw, ok := localTCP.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				} else {
					_ = localTCP.Close()
				}
				return
			}
			if kind != relayFrameData || frameLen < 0 || frameLen > 1<<20 {
				_ = localTCP.Close()
				_ = tunnelStream.Close()
				return
			}
			remaining := frameLen
			for remaining > 0 {
				chunk := buf
				if remaining < len(chunk) {
					chunk = buf[:remaining]
				}
				nr, err := io.ReadFull(tunnelStream, chunk)
				if nr > 0 {
					if werr := writeAllWithStallTimeout(localTCP, chunk[:nr], stallTimeout); werr != nil {
						if isTimeoutErr(werr) && stallCounter != nil {
							stallCounter.Add(1)
						}
						_ = localTCP.Close()
						_ = tunnelStream.Close()
						return
					}
					if recvCounter != nil {
						recvCounter.Add(int64(nr))
					}
					remaining -= nr
				}
				if err != nil {
					_ = localTCP.Close()
					return
				}
			}
		}
	}()

	wg.Wait()
	_ = localTCP.Close()
	_ = tunnelStream.Close()
}

func writeAllWithStallTimeout(dst net.Conn, data []byte, stallTimeout time.Duration) error {
	for len(data) > 0 {
		_ = dst.SetWriteDeadline(time.Now().Add(stallTimeout))
		nw, err := dst.Write(data)
		if nw > 0 {
			data = data[nw:]
		}
		if err != nil {
			return err
		}
		if nw == 0 {
			return io.ErrShortWrite
		}
	}
	_ = dst.SetWriteDeadline(time.Time{})
	return nil
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// EncodeProxyProtoV2 builds a valid PROXY protocol v2 header for TCP/UDP IPv4/IPv6 connections.
// Only used for explicitly approved registered service maps (NEVER for Trojan/TLS backbone!).
func EncodeProxyProtoV2(src, dst net.Addr) ([]byte, error) {
	sig := []byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

	var srcIP, dstIP net.IP
	var srcPort, dstPort int
	isUDP := false

	switch s := src.(type) {
	case *net.TCPAddr:
		srcIP, srcPort = s.IP, s.Port
	case *net.UDPAddr:
		srcIP, srcPort = s.IP, s.Port
		isUDP = true
	default:
		return nil, fmt.Errorf("unsupported source addr type %T", src)
	}
	switch d := dst.(type) {
	case *net.TCPAddr:
		dstIP, dstPort = d.IP, d.Port
	case *net.UDPAddr:
		dstIP, dstPort = d.IP, d.Port
	default:
		return nil, fmt.Errorf("unsupported dest addr type %T", dst)
	}

	out := make([]byte, 0, 52)
	out = append(out, sig...)
	out = append(out, 0x21) // version 2, PROXY command

	if s4, d4 := srcIP.To4(), dstIP.To4(); s4 != nil && d4 != nil {
		famProto := byte(0x11) // AF_INET + STREAM
		if isUDP {
			famProto = 0x12 // AF_INET + DGRAM
		}
		out = append(out, famProto)
		out = append(out, 0x00, 12) // length = 12 bytes
		out = append(out, s4...)
		out = append(out, d4...)
		var ports [4]byte
		binary.BigEndian.PutUint16(ports[0:2], uint16(srcPort))
		binary.BigEndian.PutUint16(ports[2:4], uint16(dstPort))
		out = append(out, ports[:]...)
		return out, nil
	}

	s16, d16 := srcIP.To16(), dstIP.To16()
	if s16 == nil || d16 == nil {
		return nil, errors.New("invalid IP addresses for PROXY v2")
	}
	famProto := byte(0x21) // AF_INET6 + STREAM
	if isUDP {
		famProto = 0x22 // AF_INET6 + DGRAM
	}
	out = append(out, famProto)
	out = append(out, 0x00, 36) // length = 36 bytes
	out = append(out, s16...)
	out = append(out, d16...)
	var ports [4]byte
	binary.BigEndian.PutUint16(ports[0:2], uint16(srcPort))
	binary.BigEndian.PutUint16(ports[2:4], uint16(dstPort))
	out = append(out, ports[:]...)
	return out, nil
}

// WriteUDPFrame frames a single UDP datagram over a reliable stream preserving message boundaries.
func WriteUDPFrame(w io.Writer, payload []byte) error {
	if len(payload) > maxUDPDatagramSize {
		return fmt.Errorf("udp datagram too large: %d > %d", len(payload), maxUDPDatagramSize)
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadUDPFrame reads a single length-prefixed UDP datagram from a stream.
func ReadUDPFrame(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n > maxUDPDatagramSize {
		return nil, fmt.Errorf("udp frame exceeds limit: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
