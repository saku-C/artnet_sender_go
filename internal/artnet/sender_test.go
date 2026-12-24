package artnet

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeConn struct {
	mu      sync.Mutex
	failErr error
	sent    [][]byte
	addrs   []string
	closed  bool
}

func (f *fakeConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil {
		return 0, f.failErr
	}
	cp := append([]byte(nil), p...)
	f.sent = append(f.sent, cp)
	f.addrs = append(f.addrs, addr.String())
	return len(p), nil
}

func (f *fakeConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeConn) setFail(err error) {
	f.mu.Lock()
	f.failErr = err
	f.mu.Unlock()
}

func TestMakePacketFormat(t *testing.T) {
	dmx := make([]byte, 512)
	dmx[0] = 255
	dmx[511] = 42

	pkt := MakePacket(0x0123, dmx)
	if len(pkt) != 18+512 {
		t.Fatalf("expected packet length %d, got %d", 18+512, len(pkt))
	}
	if !bytes.Equal(pkt[:8], []byte("Art-Net\x00")) {
		t.Fatalf("invalid header: %x", pkt[:8])
	}
	if !bytes.Equal(pkt[8:10], []byte{0x00, 0x50}) {
		t.Fatalf("invalid opcode: %x", pkt[8:10])
	}
	if !bytes.Equal(pkt[10:12], []byte{0x00, 0x0E}) {
		t.Fatalf("invalid protocol version: %x", pkt[10:12])
	}
	if !bytes.Equal(pkt[14:16], []byte{0x23, 0x01}) {
		t.Fatalf("invalid universe little-endian: %x", pkt[14:16])
	}
	if !bytes.Equal(pkt[16:18], []byte{0x02, 0x00}) {
		t.Fatalf("invalid length: %x", pkt[16:18])
	}
	if pkt[18] != 255 || pkt[len(pkt)-1] != 42 {
		t.Fatalf("invalid dmx payload boundaries: first=%d last=%d", pkt[18], pkt[len(pkt)-1])
	}
}

func TestSetValueBounds(t *testing.T) {
	fc := &fakeConn{}
	s := newSenderWithConn(fc, 50*time.Millisecond)
	defer s.Stop()

	s.SetValue(-1, 1, 100)
	s.SetValue(0, 0, 100)
	s.SetValue(0, 513, 100)
	if len(s.SnapshotUniverses()) != 0 {
		t.Fatalf("expected no universes for invalid bounds, got %d", len(s.SnapshotUniverses()))
	}

	s.SetValue(MaxUniverse, MaxChannel, 999)
	snap := s.SnapshotUniverses()
	if snap[MaxUniverse][511] != MaxDMXValue {
		t.Fatalf("expected clamped max value %d, got %d", MaxDMXValue, snap[MaxUniverse][511])
	}

	s.SetValue(MaxUniverse, MinChannel, -10)
	snap = s.SnapshotUniverses()
	if snap[MaxUniverse][0] != 0 {
		t.Fatalf("expected clamped min value 0, got %d", snap[MaxUniverse][0])
	}
}

func TestSetIPValidationAndErrorRecovery(t *testing.T) {
	fc := &fakeConn{}
	s := newSenderWithConn(fc, 15*time.Millisecond)
	defer s.Stop()

	ip, lastErr := s.Status()
	if ip != "127.0.0.1" || lastErr != "" {
		t.Fatalf("unexpected initial status: ip=%q err=%q", ip, lastErr)
	}

	applied, err := s.SetIP(" 192.168.1.50 ")
	if err != nil || applied != "192.168.1.50" {
		t.Fatalf("SetIP failed: applied=%q err=%v", applied, err)
	}

	for _, bad := range []string{"", "   ", "invalid-ip", "999.1.1.1", "::1", "::ffff:127.0.0.1"} {
		if _, err := s.SetIP(bad); err == nil {
			t.Fatalf("expected error for invalid IP %q", bad)
		}
	}
	if ip, _ := s.Status(); ip != "192.168.1.50" {
		t.Fatalf("expected IP preserved after invalid inputs, got %q", ip)
	}

	fc.setFail(errors.New("mock network unreachable"))
	s.SetValue(0, 1, 128)
	time.Sleep(60 * time.Millisecond)

	ip, lastErr = s.Status()
	if ip != "192.168.1.50" || !strings.Contains(lastErr, "mock network unreachable") {
		t.Fatalf("expected send error recorded, got ip=%q err=%q", ip, lastErr)
	}

	fc.setFail(nil)
	if _, err := s.SetIP("127.0.0.1"); err != nil {
		t.Fatalf("SetIP recovery failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	ip, lastErr = s.Status()
	if ip != "127.0.0.1" || lastErr != "" {
		t.Fatalf("expected clean status after recovery, got ip=%q err=%q", ip, lastErr)
	}
}

func TestStopIdempotent(t *testing.T) {
	fc := &fakeConn{}
	s := newSenderWithConn(fc, 20*time.Millisecond)
	s.Stop()
	s.Stop()
	fc.mu.Lock()
	closed := fc.closed
	fc.mu.Unlock()
	if !closed {
		t.Fatal("expected underlying conn to be closed on Stop")
	}
}
