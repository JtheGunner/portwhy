package socket

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
)

// Layout of the macOS "net.inet.{tcp,udp}.pcblist_n" data, as far as portwhy
// reads it. Apple does not document it as stable, so anything unexpected is an
// error: a list that cannot be read must never look like free ports.
const (
	// pcblistEdgeLength is the size of the header and of the trailer, which
	// both start with their own length.
	pcblistEdgeLength = 24

	recordSocket = 0x1  // owning user
	recordPCB    = 0x10 // addresses and ports; starts the records of a socket
	recordTCPCB  = 0x20 // TCP state

	minSocketLength = 68
	minPCBLength    = 80
	minTCPCBLength  = 40

	offsetForeignPort = 16 // network byte order
	offsetLocalPort   = 18 // network byte order
	offsetVersionFlag = 44
	offsetLocalAddr   = 64 // IPv6; an IPv4 address sits in the last 4 bytes
	offsetTCPState    = 36
	offsetSocketUID   = 64

	flagIPv4 = 0x1
	flagIPv6 = 0x2

	tcpStateListen   = 1
	tcpStateTimeWait = 10 // the highest state there is
)

var errPcblistLayout = errors.New("unknown socket list layout")

type pcbEntry struct {
	localPort, foreignPort uint16
	addr                   netip.Addr
	tcpState               uint32
	hasTCPState            bool
	uid                    uint32
	hasUID                 bool
}

// parsePcblist parses the socket list of one protocol. Like the other parsers
// it returns TCP listeners and TIME_WAIT sockets plus unconnected UDP sockets
// (reported as listeners), all with PID 0. otherUser reports whether the list
// holds a listener of a user other than self.
func parsePcblist(data []byte, protocol Protocol, self uint32) (sockets []Socket, otherUser bool, err error) {
	if len(data) < pcblistEdgeLength || binary.LittleEndian.Uint32(data) != pcblistEdgeLength {
		return nil, false, fmt.Errorf("%w: bad header", errPcblistLayout)
	}
	entries, err := pcbEntries(data[pcblistEdgeLength:])
	if err != nil {
		return nil, false, err
	}

	for _, e := range entries {
		if protocol == TCP && !e.hasTCPState {
			return nil, false, fmt.Errorf("%w: TCP socket without state", errPcblistLayout)
		}
		if e.tcpState > tcpStateTimeWait {
			return nil, false, fmt.Errorf("%w: TCP state %d", errPcblistLayout, e.tcpState)
		}
		if e.localPort == 0 {
			continue
		}
		state := Listen
		switch {
		case protocol == TCP && e.tcpState == tcpStateListen:
		case protocol == TCP && e.tcpState == tcpStateTimeWait:
			state = TimeWait
		case protocol == UDP && e.foreignPort == 0:
		default:
			continue
		}
		// Only listeners count: a socket that is gone has no owner to report.
		otherUser = otherUser || state == Listen && e.hasUID && e.uid != self
		sockets = append(sockets, Socket{Port: e.localPort, Protocol: protocol, Addr: e.addr, State: state})
	}
	return sockets, otherUser, nil
}

// pcbEntries walks the records between header and trailer. Record types that
// portwhy does not need are skipped.
func pcbEntries(data []byte) ([]pcbEntry, error) {
	var entries []pcbEntry
	for {
		if len(data) < 8 {
			return nil, fmt.Errorf("%w: truncated", errPcblistLayout)
		}
		length := int(binary.LittleEndian.Uint32(data))
		// The trailer ends the list. syscall.Sysctl drops its last byte if
		// that is NUL.
		if length == pcblistEdgeLength && len(data) <= pcblistEdgeLength {
			if len(data) < pcblistEdgeLength-1 {
				return nil, fmt.Errorf("%w: truncated trailer", errPcblistLayout)
			}
			return entries, nil
		}
		padded := (length + 7) &^ 7
		if length < 8 || padded > len(data) {
			return nil, fmt.Errorf("%w: record length %d", errPcblistLayout, length)
		}
		record := data[:length]

		switch binary.LittleEndian.Uint32(record[4:]) {
		case recordPCB:
			entry, err := parsePCB(record)
			if err != nil {
				return nil, err
			}
			entries = append(entries, entry)
		case recordTCPCB:
			if length < minTCPCBLength || len(entries) == 0 {
				return nil, fmt.Errorf("%w: unexpected TCP record", errPcblistLayout)
			}
			last := &entries[len(entries)-1]
			last.tcpState = binary.LittleEndian.Uint32(record[offsetTCPState:])
			last.hasTCPState = true
		case recordSocket:
			if length < minSocketLength || len(entries) == 0 {
				return nil, fmt.Errorf("%w: unexpected socket record", errPcblistLayout)
			}
			last := &entries[len(entries)-1]
			last.uid = binary.LittleEndian.Uint32(record[offsetSocketUID:])
			last.hasUID = true
		default:
			if len(entries) == 0 {
				return nil, fmt.Errorf("%w: record before the first socket", errPcblistLayout)
			}
		}
		data = data[padded:]
	}
}

func parsePCB(record []byte) (pcbEntry, error) {
	if len(record) < minPCBLength {
		return pcbEntry{}, fmt.Errorf("%w: socket record of %d bytes", errPcblistLayout, len(record))
	}
	e := pcbEntry{
		foreignPort: binary.BigEndian.Uint16(record[offsetForeignPort:]),
		localPort:   binary.BigEndian.Uint16(record[offsetLocalPort:]),
	}
	raw := [16]byte(record[offsetLocalAddr : offsetLocalAddr+16])

	// A dual-stack socket carries both flags and counts as IPv4, like in lsof.
	switch flags := record[offsetVersionFlag]; {
	case flags&flagIPv4 != 0:
		e.addr = netip.AddrFrom4([4]byte(raw[12:]))
	case flags&flagIPv6 != 0:
		e.addr = unscoped(netip.AddrFrom16(raw))
	default:
		return pcbEntry{}, fmt.Errorf("%w: IP version flags %#x", errPcblistLayout, flags)
	}
	return e, nil
}

// unscoped drops the interface of a link-local IPv6 address, which the kernel
// keeps inside the address and lsof may print there or as a zone.
func unscoped(addr netip.Addr) netip.Addr {
	addr = addr.WithZone("")
	if !addr.Is6() || (!addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast()) {
		return addr
	}
	raw := addr.As16()
	raw[2], raw[3] = 0, 0
	return netip.AddrFrom16(raw)
}
