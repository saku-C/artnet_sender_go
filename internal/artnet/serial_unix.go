//go:build !windows

package artnet

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
)

type unixSerialPort struct {
	file *os.File
}

func (p *unixSerialPort) Write(data []byte) (int, error) {
	return p.file.Write(data)
}

func (p *unixSerialPort) Close() error {
	if p.file == nil {
		return nil
	}
	f := p.file
	p.file = nil
	return f.Close()
}

// openSerialPort opens a POSIX serial device for Enttec DMX USB Pro output.
// Enttec DMX USB Pro uses an FTDI USB virtual serial interface that accepts raw framing over USB bulk I/O.
func openSerialPort(portName string) (serialWriter, error) {
	if portName == "" {
		return nil, fmt.Errorf("serial port name is empty")
	}
	f, err := os.OpenFile(portName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", portName, err)
	}
	return &unixSerialPort{file: f}, nil
}

// ListSerialPorts scans common Linux and macOS USB serial device paths.
func ListSerialPorts() []string {
	patterns := []string{
		"/dev/cu.usbserial*",
		"/dev/cu.usbmodem*",
		"/dev/ttyUSB*",
		"/dev/ttyACM*",
	}
	seen := make(map[string]struct{})
	var ports []string
	for _, pat := range patterns {
		matches, err := filepath.Glob(pat)
		if err != nil {
			continue
		}
		for _, m := range matches {
			if _, ok := seen[m]; !ok {
				seen[m] = struct{}{}
				ports = append(ports, m)
			}
		}
	}
	sort.Strings(ports)
	return ports
}
