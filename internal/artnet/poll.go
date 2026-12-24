package artnet

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	opPoll      = 0x2000
	opPollReply = 0x2100

	artPollPacketSize   = 14
	artPollReplyMinSize = 207
	defaultPollTimeout  = 1200 * time.Millisecond
)

// BroadcastInterface describes a local IPv4 interface's directed broadcast address.
type BroadcastInterface struct {
	IP        string `json:"ip"`
	Interface string `json:"interface"`
	LocalIP   string `json:"local_ip"`
}

// PollNode describes an Art-Net node discovered via ArtPollReply (OpCode 0x2100).
type PollNode struct {
	IP              string `json:"ip"`
	SourceIP        string `json:"source_ip"`
	Port            int    `json:"port"`
	ShortName       string `json:"short_name"`
	LongName        string `json:"long_name"`
	NodeReport      string `json:"node_report,omitempty"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
	OutputUniverses []int  `json:"output_universes,omitempty"`
	InputUniverses  []int  `json:"input_universes,omitempty"`
	MAC             string `json:"mac,omitempty"`
	RTTMs           int64  `json:"rtt_ms"`
}

// PingResult holds the optional ICMP ping check result for unicast targets.
type PingResult struct {
	Attempted bool   `json:"attempted"`
	Reachable bool   `json:"reachable"`
	RTTMs     *int64 `json:"rtt_ms,omitempty"`
	Message   string `json:"message,omitempty"`
}

// PollResult aggregates Art-Net ArtPoll discovery and optional ICMP ping results.
type PollResult struct {
	OK              bool        `json:"ok"`
	TargetArtPollOK bool        `json:"target_artpoll_ok"`
	IsBroadcast     bool        `json:"is_broadcast"`
	TargetIP        string      `json:"target_ip"`
	SentTo          []string    `json:"sent_to"`
	BoundPort       int         `json:"bound_port"`
	Nodes           []PollNode  `json:"nodes"`
	Ping            *PingResult `json:"ping,omitempty"`
}

// MakeArtPollPacket builds a standard 14-byte Art-Net 4 ArtPoll (OpCode 0x2000) packet.
func MakeArtPollPacket() []byte {
	pkt := make([]byte, artPollPacketSize)
	copy(pkt[0:8], "Art-Net\x00")
	// OpPoll = 0x2000 (little-endian)
	pkt[8] = 0x00
	pkt[9] = 0x20
	// ProtVer = 14 (big-endian)
	pkt[10] = 0x00
	pkt[11] = 0x0E
	// Flags = 0x00 (on-demand poll), DiagPriority = 0x00
	pkt[12] = 0x00
	pkt[13] = 0x00
	return pkt
}

// ParseArtPollReply parses an Art-Net ArtPollReply (OpCode 0x2100) packet.
func ParseArtPollReply(pkt []byte, sourceIP string) (*PollNode, error) {
	if len(pkt) < artPollReplyMinSize {
		return nil, fmt.Errorf("packet too short for ArtPollReply: %d bytes", len(pkt))
	}
	if !bytes.Equal(pkt[0:8], []byte("Art-Net\x00")) {
		return nil, errors.New("invalid Art-Net header")
	}
	op := binary.LittleEndian.Uint16(pkt[8:10])
	if op != opPollReply {
		return nil, fmt.Errorf("unexpected opcode: 0x%04x", op)
	}

	nodeIP := net.IPv4(pkt[10], pkt[11], pkt[12], pkt[13]).String()
	if nodeIP == "0.0.0.0" && sourceIP != "" {
		nodeIP = sourceIP
	}
	port := int(binary.LittleEndian.Uint16(pkt[14:16]))
	if port == 0 {
		port = Port
	}
	fw := fmt.Sprintf("%d.%d", pkt[16], pkt[17])
	netSwitch := int(pkt[18] & 0x7F)
	subSwitch := int(pkt[19] & 0x0F)

	shortName := trimCString(pkt[26:44])
	longName := trimCString(pkt[44:108])
	nodeReport := trimCString(pkt[108:172])

	numPorts := int(binary.BigEndian.Uint16(pkt[172:174]))
	if numPorts > 4 {
		numPorts = 4
	}

	var outUniverses []int
	var inUniverses []int
	for i := 0; i < numPorts; i++ {
		portType := pkt[174+i]
		// Bit 7: can output data from Art-Net network (DMX output port)
		if portType&0x80 != 0 {
			u := (netSwitch << 8) | (subSwitch << 4) | int(pkt[190+i]&0x0F)
			outUniverses = append(outUniverses, u)
		}
		// Bit 6: can input data onto Art-Net network (DMX input port)
		if portType&0x40 != 0 {
			u := (netSwitch << 8) | (subSwitch << 4) | int(pkt[186+i]&0x0F)
			inUniverses = append(inUniverses, u)
		}
	}

	var mac string
	if len(pkt) >= 207 {
		m := pkt[201:207]
		if m[0]|m[1]|m[2]|m[3]|m[4]|m[5] != 0 {
			mac = fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", m[0], m[1], m[2], m[3], m[4], m[5])
		}
	}

	return &PollNode{
		IP:              nodeIP,
		SourceIP:        sourceIP,
		Port:            port,
		ShortName:       shortName,
		LongName:        longName,
		NodeReport:      nodeReport,
		FirmwareVersion: fw,
		OutputUniverses: outUniverses,
		InputUniverses:  inUniverses,
		MAC:             mac,
	}, nil
}

func trimCString(b []byte) string {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		b = b[:idx]
	}
	return strings.TrimSpace(string(b))
}

// BroadcastInterfaces returns directed IPv4 broadcast addresses for all active non-loopback interfaces.
func BroadcastInterfaces() []BroadcastInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []BroadcastInterface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || len(ipNet.Mask) != net.IPv4len || ip4.IsLinkLocalUnicast() {
				continue
			}
			bcast := make(net.IP, net.IPv4len)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^ipNet.Mask[i]
			}
			s := bcast.String()
			if s == ip4.String() {
				// Point-to-point /32 interface has no distinct broadcast address
				continue
			}
			if _, exists := seen[s]; !exists {
				seen[s] = struct{}{}
				out = append(out, BroadcastInterface{
					IP:        s,
					Interface: iface.Name,
					LocalIP:   ip4.String(),
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		pi, pj := bcastPriority(out[i].IP), bcastPriority(out[j].IP)
		if pi != pj {
			return pi < pj
		}
		return out[i].IP < out[j].IP
	})
	return out
}

func bcastPriority(ip string) int {
	switch {
	case strings.HasPrefix(ip, "192.168."):
		return 0
	case strings.HasPrefix(ip, "10."):
		return 1
	case strings.HasPrefix(ip, "172."):
		return 2
	default:
		return 3
	}
}

// SubnetBroadcastIPs returns directed IPv4 broadcast address strings of active local interfaces.
func SubnetBroadcastIPs() []string {
	ifaces := BroadcastInterfaces()
	out := make([]string, len(ifaces))
	for i, bi := range ifaces {
		out[i] = bi.IP
	}
	return out
}

// IsBroadcastAddress reports whether ip is 255.255.255.255 or a local interface's subnet broadcast address.
func IsBroadcastAddress(ip string) bool {
	cleaned := strings.TrimSpace(ip)
	if cleaned == DefaultBroadcastIP {
		return true
	}
	for _, b := range SubnetBroadcastIPs() {
		if cleaned == b {
			return true
		}
	}
	return false
}

// Poll sends Art-Net ArtPoll packets to the target IP and local broadcast addresses to both check
// target liveness and discover Art-Net nodes across all connected networks.
// For unicast targets, it also runs an ICMP ping in parallel.
func Poll(ctx context.Context, targetIP string, timeout time.Duration) (*PollResult, error) {
	validatedIP, err := ValidateIPv4(targetIP)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = defaultPollTimeout
	}

	conn, err := listenUDP4(fmt.Sprintf(":%d", Port), true)
	if err != nil {
		conn, err = listenUDP4(":0", false)
		if err != nil {
			return nil, fmt.Errorf("failed to open ArtPoll UDP socket: %w", err)
		}
	}
	defer conn.Close()

	boundPort := 0
	if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		boundPort = udpAddr.Port
	}

	isBroadcast := IsBroadcastAddress(validatedIP)

	// Send ArtPoll to targetIP plus global/subnet broadcasts and localhost so all reachable
	// Art-Net nodes are discovered for IP suggestions.
	destSet := make(map[string]struct{})
	var destinations []string
	addDest := func(ip string) {
		if _, ok := destSet[ip]; !ok {
			destSet[ip] = struct{}{}
			destinations = append(destinations, ip)
		}
	}
	addDest(validatedIP)
	addDest(DefaultBroadcastIP)
	for _, b := range SubnetBroadcastIPs() {
		addDest(b)
	}
	addDest(DefaultTargetIP)

	var pingRes *PingResult
	var wg sync.WaitGroup
	if !isBroadcast {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pingRes = pingHost(ctx, validatedIP, timeout)
		}()
	}

	pollPkt := MakeArtPollPacket()
	startTime := time.Now()
	var sentTo []string
	for _, dst := range destinations {
		addr := &net.UDPAddr{IP: net.ParseIP(dst), Port: Port}
		if _, err := conn.WriteTo(pollPkt, addr); err == nil {
			sentTo = append(sentTo, dst)
		}
	}

	deadline := startTime.Add(timeout)
	_ = conn.SetReadDeadline(deadline)

	buf := make([]byte, 1024)
	nodesByKey := make(map[string]PollNode)

	for {
		if ctx.Err() != nil {
			break
		}
		n, raddr, rerr := conn.ReadFrom(buf)
		if rerr != nil {
			break
		}
		srcIP := ""
		if udpAddr, ok := raddr.(*net.UDPAddr); ok {
			srcIP = udpAddr.IP.String()
		}
		node, perr := ParseArtPollReply(buf[:n], srcIP)
		if perr != nil {
			continue
		}
		node.RTTMs = time.Since(startTime).Milliseconds()
		key := fmt.Sprintf("%s|%s|%v", node.IP, node.ShortName, node.OutputUniverses)
		if _, exists := nodesByKey[key]; !exists {
			nodesByKey[key] = *node
		}
	}

	wg.Wait()

	nodes := make([]PollNode, 0, len(nodesByKey))
	targetArtPollOK := false
	for _, n := range nodesByKey {
		nodes = append(nodes, n)
		if isBroadcast || n.IP == validatedIP || n.SourceIP == validatedIP {
			targetArtPollOK = true
		}
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].IP != nodes[j].IP {
			return nodes[i].IP < nodes[j].IP
		}
		return nodes[i].ShortName < nodes[j].ShortName
	})

	ok := targetArtPollOK || (pingRes != nil && pingRes.Reachable)

	return &PollResult{
		OK:              ok,
		TargetArtPollOK: targetArtPollOK,
		IsBroadcast:     isBroadcast,
		TargetIP:        validatedIP,
		SentTo:          sentTo,
		BoundPort:       boundPort,
		Nodes:           nodes,
		Ping:            pingRes,
	}, nil
}

var pingTimeRegex = regexp.MustCompile(`(?i)(?:time|時間)[=<]\s*([0-9.]+)\s*ms`)

func pingHost(ctx context.Context, ip string, timeout time.Duration) *PingResult {
	waitMs := int(timeout.Milliseconds())
	if waitMs < 500 {
		waitMs = 500
	}
	if waitMs > 2000 {
		waitMs = 2000
	}

	pCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMs+600)*time.Millisecond)
	defer cancel()

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(pCtx, "ping", "-n", "1", "-w", strconv.Itoa(waitMs), ip)
		hidePingWindow(cmd)
	case "darwin":
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", strconv.Itoa(waitMs), ip)
	default:
		sec := (waitMs + 999) / 1000
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", strconv.Itoa(sec), ip)
	}

	start := time.Now()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start).Milliseconds()

	if err != nil {
		return &PingResult{
			Attempted: true,
			Reachable: false,
			Message:   "No ICMP ping reply",
		}
	}

	rtt := elapsed
	if m := pingTimeRegex.FindSubmatch(out); m != nil {
		if f, perr := strconv.ParseFloat(string(m[1]), 64); perr == nil {
			rtt = int64(f + 0.5)
		}
	}
	return &PingResult{
		Attempted: true,
		Reachable: true,
		RTTMs:     &rtt,
		Message:   "Reachable",
	}
}
