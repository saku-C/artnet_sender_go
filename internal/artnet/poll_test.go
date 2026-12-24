package artnet

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestMakeArtPollPacket(t *testing.T) {
	pkt := MakeArtPollPacket()
	if len(pkt) != 14 {
		t.Fatalf("expected 14-byte ArtPoll packet, got %d", len(pkt))
	}
	if !bytes.Equal(pkt[0:8], []byte("Art-Net\x00")) {
		t.Fatalf("invalid header: %x", pkt[0:8])
	}
	if op := binary.LittleEndian.Uint16(pkt[8:10]); op != opPoll {
		t.Fatalf("expected OpPoll 0x2000, got 0x%04x", op)
	}
	if ver := binary.BigEndian.Uint16(pkt[10:12]); ver != 14 {
		t.Fatalf("expected ProtVer 14, got %d", ver)
	}
}

func TestParseArtPollReply(t *testing.T) {
	pkt := make([]byte, 239)
	copy(pkt[0:8], "Art-Net\x00")
	binary.LittleEndian.PutUint16(pkt[8:10], opPollReply)
	pkt[10], pkt[11], pkt[12], pkt[13] = 192, 168, 1, 50
	binary.LittleEndian.PutUint16(pkt[14:16], 6454)
	pkt[16], pkt[17] = 2, 5 // firmware 2.5
	pkt[18] = 1             // NetSwitch = 1
	pkt[19] = 2             // SubSwitch = 2
	copy(pkt[26:44], "DMXKing eDMX1\x00")
	copy(pkt[44:108], "DMXKing eDMX1 PRO Art-Net Node\x00")
	copy(pkt[108:172], "#0001 [0001] OK\x00")
	binary.BigEndian.PutUint16(pkt[172:174], 2)
	pkt[174] = 0x80 // port 0: output
	pkt[175] = 0xC0 // port 1: output + input
	pkt[187] = 0x03 // SwIn[1] = 3
	pkt[190] = 0x00 // SwOut[0] = 0 -> (1<<8)|(2<<4)|0 = 288
	pkt[191] = 0x01 // SwOut[1] = 1 -> 289
	pkt[201], pkt[202], pkt[203], pkt[204], pkt[205], pkt[206] = 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF

	node, err := ParseArtPollReply(pkt, "192.168.1.50")
	if err != nil {
		t.Fatalf("ParseArtPollReply failed: %v", err)
	}
	if node.IP != "192.168.1.50" || node.Port != 6454 {
		t.Fatalf("unexpected IP/port: %+v", node)
	}
	if node.ShortName != "DMXKing eDMX1" || node.LongName != "DMXKing eDMX1 PRO Art-Net Node" {
		t.Fatalf("unexpected names: %+v", node)
	}
	if node.FirmwareVersion != "2.5" || node.MAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("unexpected fw/mac: %+v", node)
	}
	if len(node.OutputUniverses) != 2 || node.OutputUniverses[0] != 288 || node.OutputUniverses[1] != 289 {
		t.Fatalf("unexpected output universes: %v", node.OutputUniverses)
	}
	if len(node.InputUniverses) != 1 || node.InputUniverses[0] != 291 {
		t.Fatalf("unexpected input universes: %v", node.InputUniverses)
	}

	// Reject non-ArtPollReply opcodes
	binary.LittleEndian.PutUint16(pkt[8:10], 0x5000)
	if _, err := ParseArtPollReply(pkt, "192.168.1.50"); err == nil {
		t.Fatal("expected error for non-ArtPollReply opcode")
	}
}

func TestIsBroadcastAddress(t *testing.T) {
	if !IsBroadcastAddress("255.255.255.255") {
		t.Fatal("expected 255.255.255.255 to be broadcast")
	}
	if IsBroadcastAddress("127.0.0.1") {
		t.Fatal("expected 127.0.0.1 not to be broadcast")
	}
}
