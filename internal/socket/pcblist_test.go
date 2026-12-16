package socket

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"testing"
)

// The fixtures were captured on macOS 27 from a helper process that saw only its
// own sockets: listeners on 127.0.0.1:47101, [::1]:47102, *:47103 (dual stack),
// a UDP socket on 127.0.0.1:47104 and one established connection to 47101.
func TestParsePcblist_RealFixtures(t *testing.T) {
	tests := []struct {
		file     string
		protocol Protocol
		want     []Socket
	}{
		{"pcblist_tcp.bin", TCP, []Socket{
			sock(47101, TCP, "127.0.0.1", Listen, 0),
			sock(47102, TCP, "::1", Listen, 0),
			sock(47103, TCP, "0.0.0.0", Listen, 0),
		}},
		{"pcblist_udp.bin", UDP, []Socket{sock(47104, UDP, "127.0.0.1", Listen, 0)}},
	}
	for _, tt := range tests {
		got, otherUser, err := parsePcblist(readFixture(t, tt.file), tt.protocol, 501)
		if err != nil {
			t.Fatalf("%s: %v", tt.file, err)
		}
		got = Dedupe(got)
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: sockets = %v, want %v", tt.file, got, tt.want)
		}
		// The restricted view of the helper held no socket of another user.
		if otherUser {
			t.Errorf("%s: otherUser = true, want false", tt.file)
		}
	}
}

// pcblist builds a list with the given records between header and trailer, the
// way syscall.Sysctl returns it: without the final NUL byte.
func pcblist(records ...[]byte) []byte {
	edge := make([]byte, 24)
	binary.LittleEndian.PutUint32(edge, 24)
	out := slices.Clone(edge)
	for _, r := range records {
		out = append(out, r...)
		out = append(out, make([]byte, (8-len(r)%8)%8)...)
	}
	return append(out, edge[:23]...)
}

func record(kind uint32, length int) []byte {
	r := make([]byte, length)
	binary.LittleEndian.PutUint32(r, uint32(length))
	binary.LittleEndian.PutUint32(r[4:], kind)
	return r
}

func pcb(lport, fport uint16, vflag byte, addr ...byte) []byte {
	r := record(0x10, 104)
	binary.BigEndian.PutUint16(r[16:], fport)
	binary.BigEndian.PutUint16(r[18:], lport)
	r[44] = vflag
	copy(r[80-len(addr):80], addr)
	return r
}

func tcpcb(state uint32) []byte {
	r := record(0x20, 204)
	binary.LittleEndian.PutUint32(r[36:], state)
	return r
}

func TestParsePcblist_StatesAndAddresses(t *testing.T) {
	linkLocal := []byte{0xfe, 0x80, 0, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}
	data := pcblist(
		pcb(3000, 0, 1, 0, 0, 0, 0), owner(501), tcpcb(1),
		pcb(3001, 5000, 1, 127, 0, 0, 1), tcpcb(10),
		pcb(3002, 5000, 1, 127, 0, 0, 1), tcpcb(4),
		pcb(3003, 0, 2, linkLocal...), tcpcb(1),
		pcb(3004, 0, 2, netip.MustParseAddr("2001:db8:1234:5678:9abc:def0:1234:5678").AsSlice()...), tcpcb(1),
		pcb(0, 0, 1), tcpcb(0),
	)

	got, _, err := parsePcblist(data, TCP, 501)
	if err != nil {
		t.Fatalf("parsePcblist: %v", err)
	}
	want := []Socket{
		sock(3000, TCP, "0.0.0.0", Listen, 0),
		sock(3001, TCP, "127.0.0.1", TimeWait, 0),
		sock(3003, TCP, "fe80::1", Listen, 0),
		sock(3004, TCP, "2001:db8:1234:5678:9abc:def0:1234:5678", Listen, 0),
	}
	if !slices.Equal(got, want) {
		t.Errorf("parsePcblist = %v, want %v", got, want)
	}
}

func TestParsePcblist_ConnectedUDPIsSkipped(t *testing.T) {
	got, _, err := parsePcblist(pcblist(pcb(53, 0, 1), pcb(5353, 80, 1), pcb(0, 0, 1)), UDP, 501)
	if err != nil {
		t.Fatalf("parsePcblist: %v", err)
	}
	if want := []Socket{sock(53, UDP, "0.0.0.0", Listen, 0)}; !slices.Equal(got, want) {
		t.Errorf("parsePcblist = %v, want %v", got, want)
	}
}

func TestParsePcblist_EmptyList(t *testing.T) {
	got, otherUser, err := parsePcblist(pcblist(), TCP, 501)
	if err != nil || len(got) != 0 || otherUser {
		t.Errorf("parsePcblist = %v, %v, %v, want nothing and no error", got, otherUser, err)
	}
}

func TestParsePcblist_UnusableDataIsAnError(t *testing.T) {
	valid := pcblist(pcb(3000, 0, 1), tcpcb(1))
	wrongHeader := slices.Clone(valid)
	wrongHeader[0] = 32
	short := record(0x10, 104)
	binary.LittleEndian.PutUint32(short, 4)

	tests := map[string][]byte{
		"empty":                nil,
		"header only":          valid[:24],
		"unknown header":       wrongHeader,
		"cut in a record":      valid[:60],
		"trailer missing":      valid[:len(valid)-23],
		"bytes after trailer":  append(slices.Clone(valid), 0, 0, 0),
		"impossible length":    pcblist(short),
		"short pcb record":     pcblist(record(0x10, 64)),
		"unknown ip version":   pcblist(pcb(3000, 0, 0), tcpcb(1)),
		"tcp without state":    pcblist(pcb(3000, 0, 1)),
		"state without pcb":    pcblist(tcpcb(1)),
		"records but no pcb":   pcblist(record(0x1, 104)),
		"unknown tcp state":    pcblist(pcb(3000, 0, 1), tcpcb(11)),
		"short socket record":  pcblist(pcb(3000, 0, 1), record(0x1, 32), tcpcb(1)),
		"second without state": pcblist(pcb(1, 0, 1), pcb(2, 0, 1), tcpcb(1)),
	}
	for name, data := range tests {
		if got, _, err := parsePcblist(data, TCP, 501); err == nil {
			t.Errorf("%s: parsePcblist = %v, want an error", name, got)
		}
	}
}

func owner(uid uint32) []byte {
	r := record(0x1, 104)
	binary.LittleEndian.PutUint32(r[64:], uid)
	return r
}

func TestParsePcblist_ReportsSocketsOfOtherUsers(t *testing.T) {
	for uid, want := range map[uint32]bool{501: false, 0: true, 65: true} {
		_, got, err := parsePcblist(pcblist(pcb(53, 0, 1), owner(uid)), UDP, 501)
		if err != nil || got != want {
			t.Errorf("uid %d: otherUser = %v, %v, want %v", uid, got, err, want)
		}
	}
}

func TestParsePcblist_GoneSocketDoesNotProveAFullView(t *testing.T) {
	gone := pcblist(pcb(3000, 5000, 1, 127, 0, 0, 1), owner(0), tcpcb(10))

	if _, got, err := parsePcblist(gone, TCP, 501); err != nil || got {
		t.Errorf("otherUser = %v, %v, want false", got, err)
	}
}

func TestParseLsofName_LinkLocalIndexIsDropped(t *testing.T) {
	for _, name := range []string{"[fe80:4::1]:3000", "[fe80::1%en0]:3000"} {
		addr, _, err := parseLsofName(name)
		if err != nil || addr.WithZone("").String() != "fe80::1" {
			t.Errorf("%s: addr = %v, %v, want fe80::1", name, addr, err)
		}
	}
}

// Under sudo the own user is root, and every other user's listener counts.
func TestParsePcblist_OtherUsersAsSeenByRoot(t *testing.T) {
	for uid, want := range map[uint32]bool{0: false, 501: true} {
		_, got, err := parsePcblist(pcblist(pcb(53, 0, 1), owner(uid)), UDP, 0)
		if err != nil || got != want {
			t.Errorf("uid %d: otherUser = %v, %v, want %v", uid, got, err, want)
		}
	}
}
