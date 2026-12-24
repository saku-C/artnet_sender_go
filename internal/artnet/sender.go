package artnet

import (
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Port is the standard Art-Net UDP port.
	Port = 6454

	MaxUniverse = 32767
	MinChannel  = 1
	MaxChannel  = 512
	MaxDMXValue = 255

	DefaultTargetIP    = "127.0.0.1"
	DefaultBroadcastIP = "255.255.255.255"
	SendInterval       = 25 * time.Millisecond // 40Hz

	headerSize = 18
	dmxSize    = 512
	packetSize = headerSize + dmxSize
)

// ChannelValue represents a single DMX channel assignment used when loading state.
type ChannelValue struct {
	Universe int
	Channel  int
	Value    int
}

// packetConn is the minimal UDP interface used by Sender, allowing unit tests to inject fakes.
type packetConn interface {
	WriteTo(p []byte, addr net.Addr) (int, error)
	Close() error
}

// ValidateIPv4 validates and normalizes an IPv4 address string.
// IPv6 addresses and IPv4-mapped IPv6 addresses are rejected.
func ValidateIPv4(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	addr, err := netip.ParseAddr(cleaned)
	if err != nil || !addr.Is4() {
		display := cleaned
		if display == "" {
			display = "(empty)"
		}
		return "", fmt.Errorf("Invalid IPv4 address: %s", display)
	}
	return addr.String(), nil
}

// MakePacket builds a 530-byte ArtDMX (OpOutput 0x5000, ProtVer 14) packet.
func MakePacket(universe int, dmx []byte) []byte {
	pkt := make([]byte, packetSize)
	copy(pkt[0:8], "Art-Net\x00")
	// OpOutput / ArtDMX (little-endian 0x5000)
	pkt[8] = 0x00
	pkt[9] = 0x50
	// Protocol version 14 (big-endian)
	pkt[10] = 0x00
	pkt[11] = 0x0E
	// Sequence & Physical
	pkt[12] = 0x00
	pkt[13] = 0x00
	// Universe (little-endian)
	pkt[14] = byte(universe & 0xFF)
	pkt[15] = byte((universe >> 8) & 0xFF)
	// DMX length = 512 (big-endian)
	pkt[16] = 0x02
	pkt[17] = 0x00
	copy(pkt[18:], dmx)
	return pkt
}

// Sender continuously transmits active Art-Net DMX universes at 40Hz over UDP.
type Sender struct {
	mu        sync.Mutex
	conn      packetConn
	targetIP  string
	lastError string
	universes map[int][dmxSize]byte
	running   bool
	stopCh    chan struct{}
	doneCh    chan struct{}
	interval  time.Duration
}

// NewSender creates and starts a Sender bound to an ephemeral IPv4 UDP socket with SO_BROADCAST enabled.
func NewSender() (*Sender, error) {
	conn, err := listenUDP4(":0", false)
	if err != nil {
		return nil, fmt.Errorf("failed to open UDP socket: %w", err)
	}
	return newSenderWithConn(conn, SendInterval), nil
}

func newSenderWithConn(conn packetConn, interval time.Duration) *Sender {
	if interval <= 0 {
		interval = SendInterval
	}
	s := &Sender{
		conn:      conn,
		targetIP:  DefaultTargetIP,
		universes: make(map[int][dmxSize]byte),
		running:   true,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
		interval:  interval,
	}
	go s.sendLoop()
	return s
}

// SetIP validates and updates the Art-Net destination IPv4 address.
func (s *Sender) SetIP(ip string) (string, error) {
	validated, err := ValidateIPv4(ip)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.targetIP = validated
	s.lastError = ""
	s.mu.Unlock()
	return validated, nil
}

// LoadState atomically replaces the target IP and all active universe buffers.
func (s *Sender) LoadState(targetIP string, entries []ChannelValue) (string, error) {
	validated, err := ValidateIPv4(targetIP)
	if err != nil {
		return "", err
	}

	nextUniverses := make(map[int][dmxSize]byte)
	for _, e := range entries {
		if e.Universe < 0 || e.Universe > MaxUniverse {
			continue
		}
		if e.Channel < MinChannel || e.Channel > MaxChannel {
			continue
		}
		clamped := clampDMX(e.Value)
		buf := nextUniverses[e.Universe]
		buf[e.Channel-1] = byte(clamped)
		nextUniverses[e.Universe] = buf
	}

	s.mu.Lock()
	s.targetIP = validated
	s.lastError = ""
	s.universes = nextUniverses
	s.mu.Unlock()
	return validated, nil
}

// SetValue updates a single DMX channel value (clamped to 0..255).
// Out-of-range universes or channels are ignored.
func (s *Sender) SetValue(universe, channel, value int) {
	if universe < 0 || universe > MaxUniverse {
		return
	}
	if channel < MinChannel || channel > MaxChannel {
		return
	}
	clamped := clampDMX(value)

	s.mu.Lock()
	buf := s.universes[universe]
	buf[channel-1] = byte(clamped)
	s.universes[universe] = buf
	s.mu.Unlock()
}

// Status returns the active target IPv4 address and the latest send error (if any).
func (s *Sender) Status() (targetIP string, lastError string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.targetIP, s.lastError
}

// SnapshotUniverses returns a copy of all active universe DMX buffers.
func (s *Sender) SnapshotUniverses() map[int][dmxSize]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int][dmxSize]byte, len(s.universes))
	for k, v := range s.universes {
		out[k] = v
	}
	return out
}

// Stop stops the background send loop and closes the UDP socket. It is safe to call multiple times.
func (s *Sender) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	close(s.stopCh)
	conn := s.conn
	s.mu.Unlock()

	select {
	case <-s.doneCh:
	case <-time.After(500 * time.Millisecond):
	}

	if conn != nil {
		_ = conn.Close()
	}
}

func (s *Sender) sendLoop() {
	defer close(s.doneCh)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		s.sendOnce()

		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}
	}
}

func (s *Sender) sendOnce() {
	s.mu.Lock()
	if !s.running || len(s.universes) == 0 {
		s.mu.Unlock()
		return
	}
	targetIP := s.targetIP
	conn := s.conn
	keys := make([]int, 0, len(s.universes))
	snapshot := make(map[int][dmxSize]byte, len(s.universes))
	for k, v := range s.universes {
		keys = append(keys, k)
		snapshot[k] = v
	}
	s.mu.Unlock()

	sort.Ints(keys)
	addr := &net.UDPAddr{
		IP:   net.ParseIP(targetIP),
		Port: Port,
	}

	var sendErr string
	for _, u := range keys {
		dmx := snapshot[u]
		pkt := MakePacket(u, dmx[:])
		if _, err := conn.WriteTo(pkt, addr); err != nil {
			sendErr = fmt.Sprintf("Send failed (%s:%d): %v", targetIP, Port, err)
			break
		}
	}

	s.mu.Lock()
	if s.targetIP == targetIP {
		s.lastError = sendErr
	}
	s.mu.Unlock()
}

func clampDMX(v int) int {
	if v < 0 {
		return 0
	}
	if v > MaxDMXValue {
		return MaxDMXValue
	}
	return v
}
