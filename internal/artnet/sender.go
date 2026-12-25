package artnet

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Port is the standard Art-Net UDP port.
	Port    = 6454
	MinPort = 1
	MaxPort = 65535

	MaxUniverse = 32767
	MinChannel  = 1
	MaxChannel  = 512
	MaxDMXValue = 255

	DefaultTargetIP    = "127.0.0.1"
	DefaultBroadcastIP = "255.255.255.255"
	SendInterval       = 25 * time.Millisecond // 40Hz

	OutputArtNet       = "artnet"
	OutputEnttecUSBPro = "enttec_usb_pro"

	headerSize = 18
	dmxSize    = 512
	packetSize = headerSize + dmxSize

	enttecStartByte  = 0x7E
	enttecEndByte    = 0xE7
	enttecLabelDMX   = 0x06
	enttecPacketSize = 4 + 1 + dmxSize + 1 // header(4) + startcode(1) + dmx(512) + end(1) = 518
)

// ChannelValue represents a single DMX channel assignment used when loading state.
// If TargetIP is empty, the sender's global target IP/port is used.
type ChannelValue struct {
	TargetIP   string
	TargetPort int
	Universe   int
	Channel    int
	Value      int
}

type targetEndpoint struct {
	ip   string
	port int
}

// OutputConfig describes the active output transport configuration.
type OutputConfig struct {
	OutputMode     string `json:"output_mode"` // "artnet" or "enttec_usb_pro"
	ArtNetPort     int    `json:"artnet_port"`
	SerialPort     string `json:"serial_port"`
	EnttecUniverse int    `json:"enttec_universe"`
}

// packetConn is the minimal UDP interface used by Sender, allowing unit tests to inject fakes.
type packetConn interface {
	WriteTo(p []byte, addr net.Addr) (int, error)
	Close() error
}

// serialWriter is the minimal serial port interface for Enttec DMX USB Pro.
type serialWriter interface {
	io.Writer
	io.Closer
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

// ValidatePort validates a UDP port number (1..65535).
func ValidatePort(port int) error {
	if port < MinPort || port > MaxPort {
		return fmt.Errorf("Port must be between %d and %d.", MinPort, MaxPort)
	}
	return nil
}

// ParseTargetAddr parses either "IPv4" (defaulting to port 6454) or "IPv4:Port".
func ParseTargetAddr(raw string) (ip string, port int, explicitPort bool, err error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", 0, false, fmt.Errorf("Invalid IPv4 address: (empty)")
	}
	if strings.Count(cleaned, ":") == 1 {
		host, portStr, _ := strings.Cut(cleaned, ":")
		validIP, verr := ValidateIPv4(host)
		if verr != nil {
			return "", 0, false, verr
		}
		var p int
		if _, serr := fmt.Sscanf(strings.TrimSpace(portStr), "%d", &p); serr != nil || fmt.Sprintf("%d", p) != strings.TrimSpace(portStr) {
			return "", 0, false, fmt.Errorf("Invalid port: %s", portStr)
		}
		if verr := ValidatePort(p); verr != nil {
			return "", 0, false, verr
		}
		return validIP, p, true, nil
	}
	validIP, verr := ValidateIPv4(cleaned)
	if verr != nil {
		return "", 0, false, verr
	}
	return validIP, Port, false, nil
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

// MakeEnttecUSBProPacket builds a 518-byte Enttec DMX USB Pro Output Only Send DMX frame (Label 0x06).
func MakeEnttecUSBProPacket(dmx []byte) []byte {
	pkt := make([]byte, enttecPacketSize)
	pkt[0] = enttecStartByte
	pkt[1] = enttecLabelDMX
	// Payload length = 1 (DMX start code) + 512 (channels) = 513 (little-endian: 0x01, 0x02)
	payloadLen := 1 + dmxSize
	pkt[2] = byte(payloadLen & 0xFF)
	pkt[3] = byte((payloadLen >> 8) & 0xFF)
	// DMX512 start code = 0x00
	pkt[4] = 0x00
	copy(pkt[5:5+dmxSize], dmx)
	pkt[5+dmxSize] = enttecEndByte
	return pkt
}

// Sender continuously transmits active DMX universes at 40Hz over Art-Net UDP or Enttec DMX USB Pro.
type Sender struct {
	mu             sync.Mutex
	conn           packetConn
	serial         serialWriter
	openSerialFn   func(string) (serialWriter, error)
	outputMode     string
	artnetPort     int
	serialPort     string
	enttecUniverse int
	targetIP       string
	lastError      string

	// universes stores global-target DMX buffers (used when targetIP == "").
	universes map[int][dmxSize]byte
	// targetUniverses stores per-endpoint DMX buffers keyed by (IPv4, port) (used when per-page IP is enabled).
	targetUniverses map[targetEndpoint]map[int][dmxSize]byte

	running  bool
	stopCh   chan struct{}
	doneCh   chan struct{}
	interval time.Duration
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
		conn:            conn,
		openSerialFn:    openSerialPort,
		outputMode:      OutputArtNet,
		artnetPort:      Port,
		enttecUniverse:  0,
		targetIP:        DefaultTargetIP,
		universes:       make(map[int][dmxSize]byte),
		targetUniverses: make(map[targetEndpoint]map[int][dmxSize]byte),
		running:         true,
		stopCh:          make(chan struct{}),
		doneCh:          make(chan struct{}),
		interval:        interval,
	}
	go s.sendLoop()
	return s
}

// SetIP validates and updates the global Art-Net destination IPv4 address (and resets port to 6454).
func (s *Sender) SetIP(ip string) (string, error) {
	validIP, port, _, err := ParseTargetAddr(ip)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.targetIP = validIP
	s.artnetPort = port
	s.lastError = ""
	s.mu.Unlock()
	return validIP, nil
}

// SetTarget validates and updates the global Art-Net destination IPv4 address and optional port ("IP" or "IP:Port").
func (s *Sender) SetTarget(raw string) (ip string, port int, err error) {
	validIP, p, _, err := ParseTargetAddr(raw)
	if err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	s.targetIP = validIP
	s.artnetPort = p
	s.lastError = ""
	s.mu.Unlock()
	return validIP, p, nil
}

// OutputConfig returns the current output transport configuration.
func (s *Sender) OutputConfig() OutputConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return OutputConfig{
		OutputMode:     s.outputMode,
		ArtNetPort:     s.artnetPort,
		SerialPort:     s.serialPort,
		EnttecUniverse: s.enttecUniverse,
	}
}

// ConfigureOutput updates output mode (artnet / enttec_usb_pro), Art-Net port, serial port, and Enttec universe.
func (s *Sender) ConfigureOutput(cfg OutputConfig) (OutputConfig, error) {
	mode := strings.TrimSpace(cfg.OutputMode)
	if mode == "" {
		mode = OutputArtNet
	}
	if mode != OutputArtNet && mode != OutputEnttecUSBPro {
		return OutputConfig{}, fmt.Errorf("Invalid output mode: %q", mode)
	}
	if cfg.ArtNetPort == 0 {
		s.mu.Lock()
		cfg.ArtNetPort = s.artnetPort
		s.mu.Unlock()
	}
	if err := ValidatePort(cfg.ArtNetPort); err != nil {
		return OutputConfig{}, err
	}
	if cfg.EnttecUniverse < 0 || cfg.EnttecUniverse > MaxUniverse {
		return OutputConfig{}, fmt.Errorf("Enttec universe must be between 0 and %d.", MaxUniverse)
	}
	serialName := strings.TrimSpace(cfg.SerialPort)
	if mode == OutputEnttecUSBPro && serialName == "" {
		return OutputConfig{}, fmt.Errorf("Serial port is required for Enttec DMX USB Pro.")
	}

	// Open serial port before taking lock if switching to Enttec or changing COM port.
	s.mu.Lock()
	needReopen := mode == OutputEnttecUSBPro && (s.outputMode != OutputEnttecUSBPro || s.serialPort != serialName || s.serial == nil)
	openFn := s.openSerialFn
	oldSerial := s.serial
	if needReopen && oldSerial != nil {
		// Close existing handle before reopening the same or another COM port.
		s.serial = nil
	}
	s.mu.Unlock()

	if needReopen && oldSerial != nil {
		_ = oldSerial.Close()
		oldSerial = nil
	}

	var newSerial serialWriter
	if needReopen {
		sw, err := openFn(serialName)
		if err != nil {
			return OutputConfig{}, err
		}
		newSerial = sw
	}

	s.mu.Lock()
	var toClose serialWriter
	if mode == OutputArtNet {
		if s.serial != nil {
			toClose = s.serial
			s.serial = nil
		}
	} else if newSerial != nil {
		toClose = s.serial
		s.serial = newSerial
	}
	s.outputMode = mode
	s.artnetPort = cfg.ArtNetPort
	s.serialPort = serialName
	s.enttecUniverse = cfg.EnttecUniverse
	s.lastError = ""
	applied := OutputConfig{
		OutputMode:     s.outputMode,
		ArtNetPort:     s.artnetPort,
		SerialPort:     s.serialPort,
		EnttecUniverse: s.enttecUniverse,
	}
	s.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
	return applied, nil
}

// LoadState atomically replaces the global target IP and all active universe buffers.
func (s *Sender) LoadState(targetIP string, entries []ChannelValue) (string, error) {
	validated, err := ValidateIPv4(targetIP)
	if err != nil {
		return "", err
	}

	nextGlobal := make(map[int][dmxSize]byte)
	nextPerTarget := make(map[targetEndpoint]map[int][dmxSize]byte)

	for _, e := range entries {
		if e.Universe < 0 || e.Universe > MaxUniverse {
			continue
		}
		if e.Channel < MinChannel || e.Channel > MaxChannel {
			continue
		}
		clamped := clampDMX(e.Value)
		if e.TargetIP != "" {
			tIP, err := ValidateIPv4(e.TargetIP)
			if err != nil {
				continue
			}
			tPort := e.TargetPort
			if tPort <= 0 {
				tPort = Port
			}
			ep := targetEndpoint{ip: tIP, port: tPort}
			uMap, ok := nextPerTarget[ep]
			if !ok {
				uMap = make(map[int][dmxSize]byte)
				nextPerTarget[ep] = uMap
			}
			buf := uMap[e.Universe]
			buf[e.Channel-1] = byte(clamped)
			uMap[e.Universe] = buf
		} else {
			buf := nextGlobal[e.Universe]
			buf[e.Channel-1] = byte(clamped)
			nextGlobal[e.Universe] = buf
		}
	}

	s.mu.Lock()
	s.targetIP = validated
	s.lastError = ""
	s.universes = nextGlobal
	s.targetUniverses = nextPerTarget
	s.mu.Unlock()
	return validated, nil
}

// SetValue updates a single DMX channel value (clamped to 0..255) on the global target.
func (s *Sender) SetValue(universe, channel, value int) {
	s.SetValueForTarget("", 0, universe, channel, value)
}

// SetValueForTarget updates a single DMX channel value for a specific (targetIP, targetPort) endpoint
// (or global target when targetIP == "").
func (s *Sender) SetValueForTarget(targetIP string, targetPort int, universe, channel, value int) {
	if universe < 0 || universe > MaxUniverse {
		return
	}
	if channel < MinChannel || channel > MaxChannel {
		return
	}
	clamped := clampDMX(value)

	if targetIP != "" {
		validated, err := ValidateIPv4(targetIP)
		if err != nil {
			return
		}
		if targetPort <= 0 {
			targetPort = Port
		}
		ep := targetEndpoint{ip: validated, port: targetPort}
		s.mu.Lock()
		uMap, ok := s.targetUniverses[ep]
		if !ok {
			uMap = make(map[int][dmxSize]byte)
			s.targetUniverses[ep] = uMap
		}
		buf := uMap[universe]
		buf[channel-1] = byte(clamped)
		uMap[universe] = buf
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	buf := s.universes[universe]
	buf[channel-1] = byte(clamped)
	s.universes[universe] = buf
	s.mu.Unlock()
}

// Status returns the active global target IPv4 address and the latest send error (if any).
func (s *Sender) Status() (targetIP string, lastError string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.targetIP, s.lastError
}

// SnapshotUniverses returns a merged copy of active universe DMX buffers (global + per-target).
func (s *Sender) SnapshotUniverses() map[int][dmxSize]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int][dmxSize]byte, len(s.universes))
	for k, v := range s.universes {
		out[k] = v
	}
	for _, uMap := range s.targetUniverses {
		for u, buf := range uMap {
			merged := out[u]
			for i := 0; i < dmxSize; i++ {
				if buf[i] > merged[i] {
					merged[i] = buf[i]
				}
			}
			out[u] = merged
		}
	}
	return out
}

// SnapshotDMX returns the live 512-channel buffer for the given universe (and optional targetIP).
// If targetIP is empty, it returns the global buffer (or HTP-merged per-target buffer for that universe).
func (s *Sender) SnapshotDMX(targetIP string, universe int) [dmxSize]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if targetIP != "" {
		var merged [dmxSize]byte
		found := false
		for ep, uMap := range s.targetUniverses {
			if ep.ip != targetIP {
				continue
			}
			if buf, ok := uMap[universe]; ok {
				found = true
				for i := 0; i < dmxSize; i++ {
					if buf[i] > merged[i] {
						merged[i] = buf[i]
					}
				}
			}
		}
		if found {
			return merged
		}
		if targetIP == s.targetIP {
			if buf, ok := s.universes[universe]; ok {
				return buf
			}
		}
		return [dmxSize]byte{}
	}
	if buf, ok := s.universes[universe]; ok {
		return buf
	}
	var merged [dmxSize]byte
	for _, uMap := range s.targetUniverses {
		if buf, ok := uMap[universe]; ok {
			for i := 0; i < dmxSize; i++ {
				if buf[i] > merged[i] {
					merged[i] = buf[i]
				}
			}
		}
	}
	return merged
}

// ActiveUniverses returns a sorted list of currently active universe numbers.
func (s *Sender) ActiveUniverses() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := make(map[int]struct{})
	for u := range s.universes {
		seen[u] = struct{}{}
	}
	for _, uMap := range s.targetUniverses {
		for u := range uMap {
			seen[u] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return []int{0}
	}
	out := make([]int, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	sort.Ints(out)
	return out
}

// Stop stops the background send loop and closes the UDP socket and serial port. It is safe to call multiple times.
func (s *Sender) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	close(s.stopCh)
	conn := s.conn
	ser := s.serial
	s.serial = nil
	s.mu.Unlock()

	select {
	case <-s.doneCh:
	case <-time.After(500 * time.Millisecond):
	}

	if conn != nil {
		_ = conn.Close()
	}
	if ser != nil {
		_ = ser.Close()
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
	if !s.running {
		s.mu.Unlock()
		return
	}
	mode := s.outputMode
	port := s.artnetPort
	targetIP := s.targetIP
	enttecUni := s.enttecUniverse
	serialPortName := s.serialPort
	conn := s.conn
	ser := s.serial

	if mode == OutputEnttecUSBPro {
		// Merge global + per-target values for enttecUni (HTP) so Enttec outputs all faders on that universe.
		var dmx [dmxSize]byte
		hasData := false
		if buf, ok := s.universes[enttecUni]; ok {
			dmx = buf
			hasData = true
		}
		for _, uMap := range s.targetUniverses {
			if buf, ok := uMap[enttecUni]; ok {
				hasData = true
				for i := 0; i < dmxSize; i++ {
					if buf[i] > dmx[i] {
						dmx[i] = buf[i]
					}
				}
			}
		}
		s.mu.Unlock()

		if ser == nil {
			s.mu.Lock()
			if s.outputMode == OutputEnttecUSBPro && s.serialPort == serialPortName {
				s.lastError = fmt.Sprintf("Enttec USB Pro not connected (%s)", serialPortName)
			}
			s.mu.Unlock()
			return
		}
		_ = hasData // Enttec continuously refreshes 512ch frame even at 0 so fixtures stay in sync
		pkt := MakeEnttecUSBProPacket(dmx[:])
		var sendErr string
		if _, err := ser.Write(pkt); err != nil {
			sendErr = fmt.Sprintf("Enttec send failed (%s): %v", serialPortName, err)
		}
		s.mu.Lock()
		if s.outputMode == OutputEnttecUSBPro && s.serialPort == serialPortName {
			s.lastError = sendErr
		}
		s.mu.Unlock()
		return
	}

	// Art-Net UDP mode: gather global + per-target frames.
	type frame struct {
		ip       string
		port     int
		universe int
		dmx      [dmxSize]byte
	}
	var frames []frame
	if len(s.universes) > 0 {
		keys := make([]int, 0, len(s.universes))
		for u := range s.universes {
			keys = append(keys, u)
		}
		sort.Ints(keys)
		for _, u := range keys {
			frames = append(frames, frame{ip: targetIP, port: port, universe: u, dmx: s.universes[u]})
		}
	}
	if len(s.targetUniverses) > 0 {
		eps := make([]targetEndpoint, 0, len(s.targetUniverses))
		for ep := range s.targetUniverses {
			eps = append(eps, ep)
		}
		sort.Slice(eps, func(i, j int) bool {
			if eps[i].ip != eps[j].ip {
				return eps[i].ip < eps[j].ip
			}
			return eps[i].port < eps[j].port
		})
		for _, ep := range eps {
			uMap := s.targetUniverses[ep]
			keys := make([]int, 0, len(uMap))
			for u := range uMap {
				keys = append(keys, u)
			}
			sort.Ints(keys)
			for _, u := range keys {
				frames = append(frames, frame{ip: ep.ip, port: ep.port, universe: u, dmx: uMap[u]})
			}
		}
	}
	s.mu.Unlock()

	if len(frames) == 0 {
		return
	}

	var sendErr string
	for _, fr := range frames {
		addr := &net.UDPAddr{
			IP:   net.ParseIP(fr.ip),
			Port: fr.port,
		}
		pkt := MakePacket(fr.universe, fr.dmx[:])
		if _, err := conn.WriteTo(pkt, addr); err != nil {
			sendErr = fmt.Sprintf("Send failed (%s:%d): %v", fr.ip, fr.port, err)
			break
		}
	}

	s.mu.Lock()
	if s.outputMode == OutputArtNet && s.targetIP == targetIP && s.artnetPort == port {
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
