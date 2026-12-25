//go:build windows

package artnet

import (
	"fmt"
	"sort"
	"syscall"
	"unsafe"
)

var (
	modKernel32        = syscall.NewLazyDLL("kernel32.dll")
	procGetCommState   = modKernel32.NewProc("GetCommState")
	procSetCommState   = modKernel32.NewProc("SetCommState")
	procSetCommTimeouts = modKernel32.NewProc("SetCommTimeouts")
	procPurgeComm      = modKernel32.NewProc("PurgeComm")

	modAdvapi32       = syscall.NewLazyDLL("advapi32.dll")
	procRegEnumValueW = modAdvapi32.NewProc("RegEnumValueW")
)

// Win32 DCB structure (28 bytes)
type winDCB struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

// Win32 COMMTIMEOUTS structure (20 bytes)
type winCommTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

type winSerialPort struct {
	handle syscall.Handle
}

func (p *winSerialPort) Write(data []byte) (int, error) {
	var written uint32
	err := syscall.WriteFile(p.handle, data, &written, nil)
	return int(written), err
}

func (p *winSerialPort) Close() error {
	if p.handle == syscall.InvalidHandle {
		return nil
	}
	h := p.handle
	p.handle = syscall.InvalidHandle
	return syscall.CloseHandle(h)
}

// openSerialPort opens a Windows COM port configured for Enttec DMX USB Pro (57600 8N2).
func openSerialPort(portName string) (serialWriter, error) {
	if portName == "" {
		return nil, fmt.Errorf("serial port name is empty")
	}
	path := `\\.\` + portName
	utf16Path, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(
		utf16Path,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", portName, err)
	}

	var dcb winDCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if r1, _, e1 := procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r1 == 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("GetCommState(%s) failed: %v", portName, e1)
	}
	dcb.BaudRate = 57600
	dcb.Flags = 0x0001 // fBinary=1, no parity/flow control
	dcb.ByteSize = 8
	dcb.Parity = 0   // NOPARITY
	dcb.StopBits = 2 // TWOSTOPBITS
	if r1, _, e1 := procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r1 == 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("SetCommState(%s) failed: %v", portName, e1)
	}

	timeouts := winCommTimeouts{
		ReadIntervalTimeout:         50,
		ReadTotalTimeoutConstant:    50,
		WriteTotalTimeoutMultiplier: 0,
		WriteTotalTimeoutConstant:   200,
	}
	if r1, _, e1 := procSetCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&timeouts))); r1 == 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("SetCommTimeouts(%s) failed: %v", portName, e1)
	}
	// Purge RX/TX buffers
	_, _, _ = procPurgeComm.Call(uintptr(h), 0x000F)

	return &winSerialPort{handle: h}, nil
}

// ListSerialPorts enumerates active Windows COM ports from HKLM\HARDWARE\DEVICEMAP\SERIALCOMM.
func ListSerialPorts() []string {
	subkey, err := syscall.UTF16PtrFromString(`HARDWARE\DEVICEMAP\SERIALCOMM`)
	if err != nil {
		return nil
	}
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, subkey, 0, syscall.KEY_READ, &hKey); err != nil {
		return nil
	}
	defer syscall.RegCloseKey(hKey)

	seen := make(map[string]struct{})
	var ports []string

	for index := uint32(0); ; index++ {
		nameBuf := make([]uint16, 256)
		nameLen := uint32(len(nameBuf))
		dataBuf := make([]uint16, 256)
		dataBytes := uint32(len(dataBuf) * 2)
		var valType uint32

		r0, _, _ := procRegEnumValueW.Call(
			uintptr(hKey),
			uintptr(index),
			uintptr(unsafe.Pointer(&nameBuf[0])),
			uintptr(unsafe.Pointer(&nameLen)),
			0,
			uintptr(unsafe.Pointer(&valType)),
			uintptr(unsafe.Pointer(&dataBuf[0])),
			uintptr(unsafe.Pointer(&dataBytes)),
		)
		if r0 != 0 {
			break
		}
		if valType == syscall.REG_SZ {
			port := syscall.UTF16ToString(dataBuf)
			if port != "" {
				if _, ok := seen[port]; !ok {
					seen[port] = struct{}{}
					ports = append(ports, port)
				}
			}
		}
	}

	sort.Slice(ports, func(i, j int) bool {
		if len(ports[i]) != len(ports[j]) {
			return len(ports[i]) < len(ports[j])
		}
		return ports[i] < ports[j]
	})
	return ports
}
