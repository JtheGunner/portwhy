//go:build darwin

package socket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/JtheGunner/portwhy/internal/execx"
)

// lsofNothingFoundExitCode is the exit status lsof uses when nothing matched.
const lsofNothingFoundExitCode = 1

type darwinCollector struct {
	runner execx.Runner
	// sysctl returns the raw value of a kernel variable.
	sysctl func(name string) ([]byte, error)
}

// NewDarwinCollector returns a Collector for macOS. It combines two sources:
// lsof names the owning PID but, without root, only for the current user's
// processes; the kernel socket list (sysctl) holds every listener and TIME_WAIT
// socket. A socket seen only in the kernel list keeps PID 0, so a port held by
// another user's process is never reported as free.
//
// macOS 27 shows the whole list only to some callers: started from node or
// from another Go program, portwhy sees its own sockets only. Sockets then
// returns what it has together with ErrRestricted.
//
// netstat is not used: it prints nothing when such a program starts it.
func NewDarwinCollector(r execx.Runner) Collector {
	return darwinCollector{runner: r, sysctl: readSysctl}
}

// Sockets implements Collector.
func (c darwinCollector) Sockets(ctx context.Context) ([]Socket, error) {
	owned, visible, complete, err := c.snapshot(ctx)
	if err == nil && !complete {
		// A listener may just have closed between the two sources.
		owned, visible, complete, err = c.snapshot(ctx)
	}
	if err != nil {
		return nil, err
	}
	if !complete {
		return mergeSockets(owned, visible), ErrRestricted
	}
	return mergeSockets(owned, visible), nil
}

// snapshot reads both sources. complete is false unless the kernel lists hold a
// listener of another user, which a restricted view never does (system services
// always have some), and every listener that lsof reports.
func (c darwinCollector) snapshot(ctx context.Context) (owned, visible []Socket, complete bool, err error) {
	owned, err = c.lsofSockets(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	for _, protocol := range []Protocol{TCP, UDP} {
		data, err := c.sysctl("net.inet." + string(protocol) + ".pcblist_n")
		if err != nil {
			return nil, nil, false, fmt.Errorf("read %s socket list: %w", protocol, err)
		}
		parsed, otherUser, err := parsePcblist(data, protocol, uint32(os.Getuid()))
		if err != nil {
			return nil, nil, false, fmt.Errorf("parse %s socket list: %w", protocol, err)
		}
		visible = append(visible, parsed...)
		complete = complete || otherUser
	}

	type key struct {
		protocol Protocol
		port     uint16
	}
	listening := make(map[key]bool)
	for _, s := range visible {
		if s.State == Listen {
			listening[key{s.Protocol, s.Port}] = true
		}
	}
	for _, s := range owned {
		if !listening[key{s.Protocol, s.Port}] {
			return owned, visible, false, nil
		}
	}
	return owned, visible, complete, nil
}

// readSysctl retries while the list grows between the size query and the read.
func readSysctl(name string) (data []byte, err error) {
	for range 5 {
		var value string
		value, err = syscall.Sysctl(name)
		if !errors.Is(err, syscall.ENOMEM) {
			return []byte(value), err
		}
	}
	return nil, err
}

// ProbeFree implements PortProber. A bind without address reuse that succeeds
// proves the port free, but it also fails on mere TIME_WAIT leftovers. Then
// every local address is bound with address reuse, which only a live socket on
// that same address blocks. This second step is for TCP only. Without root, ports below 1024 can only be bound on
// the wildcard addresses, so it then tries to connect to the other addresses.
func (c darwinCollector) ProbeFree(port uint16) (bool, error) {
	for _, kind := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM} {
		free, err := bindAll(kind, wildcards(port), false)
		if err != nil {
			return false, fmt.Errorf("probe port %d: %w", port, err)
		}
		if free {
			continue
		}
		// UDP leaves no TIME_WAIT behind, so there is nothing to look past: a
		// failed bind means a socket, maybe on an address that is not listed.
		if kind == syscall.SOCK_DGRAM {
			return false, nil
		}
		addresses, err := localAddresses(port)
		if err != nil {
			return false, fmt.Errorf("probe port %d: %w", port, err)
		}
		free, err = bindAll(kind, append(wildcards(port), addresses...), true)
		if err != nil {
			return false, fmt.Errorf("probe port %d: %w", port, err)
		}
		if !free {
			return false, nil
		}
	}
	return true, nil
}

func wildcards(port uint16) []syscall.Sockaddr {
	return []syscall.Sockaddr{
		&syscall.SockaddrInet4{Port: int(port)},
		&syscall.SockaddrInet6{Port: int(port)},
	}
}

// localAddresses lists every address of every network interface with port.
func localAddresses(port uint16) ([]syscall.Sockaddr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []syscall.Sockaddr
	for _, i := range interfaces {
		addresses, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, address := range addresses {
			network, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := network.IP.To4(); v4 != nil {
				out = append(out, &syscall.SockaddrInet4{Port: int(port), Addr: [4]byte(v4)})
				continue
			}
			v6 := &syscall.SockaddrInet6{Port: int(port), Addr: [16]byte(network.IP.To16())}
			if network.IP.IsLinkLocalUnicast() {
				v6.ZoneId = uint32(i.Index)
			}
			out = append(out, v6)
		}
	}
	return out, nil
}

// bindAll reports whether every address can be bound.
func bindAll(kind int, addresses []syscall.Sockaddr, reuse bool) (bool, error) {
	for _, address := range addresses {
		err := bindOnce(kind, address, reuse)
		if reuse && kind == syscall.SOCK_STREAM && errors.Is(err, syscall.EACCES) {
			if !refused(address) {
				return false, nil
			}
			continue
		}
		if errors.Is(err, syscall.EADDRINUSE) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func bindOnce(kind int, address syscall.Sockaddr, reuse bool) error {
	family := syscall.AF_INET
	if _, ok := address.(*syscall.SockaddrInet6); ok {
		family = syscall.AF_INET6
	}
	fd, err := syscall.Socket(family, kind, 0)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Close(fd) }()
	if family == syscall.AF_INET6 {
		if err := syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, 1); err != nil {
			return err
		}
	}
	if reuse {
		if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
			return err
		}
	}
	return syscall.Bind(fd, address)
}

// lsofSockets lists the listeners lsof can attribute to a PID. -b keeps lsof
// from calling stat, lstat or readlink where they could block: with an
// unreachable network mount (SMB, NFS) it otherwise hangs until the command
// timeout and portwhy fails for the whole machine. -w silences the warnings
// that -b would not remove. What lsof then leaves out is still in the kernel
// list, so such a port keeps PID 0 and is never reported as free.
func (c darwinCollector) lsofSockets(ctx context.Context) ([]Socket, error) {
	out, err := c.runner.Run(ctx, "lsof", "-b", "-w", "-nP", "-iTCP", "-sTCP:LISTEN", "-iUDP", "-F", "pPn")
	if err != nil && !isLsofNothingFound(err) {
		return nil, fmt.Errorf("list sockets with lsof: %w", err)
	}
	sockets, err := parseLsof(out)
	if err != nil {
		return nil, fmt.Errorf("parse lsof output: %w", err)
	}
	return sockets, nil
}

// isLsofNothingFound reports whether err is lsof's regular "no match" exit.
// A missing binary, a timeout or any other failure is a real error.
func isLsofNothingFound(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == lsofNothingFoundExitCode
}

// mergeSockets prefers lsof entries: a kernel listener is dropped when lsof
// already reported a listener on the same protocol, port and address (all
// wildcards count as one address). Remaining kernel entries keep PID 0.
func mergeSockets(owned, visible []Socket) []Socket {
	type listenerKey struct {
		protocol Protocol
		port     uint16
		addr     netip.Addr
	}
	keyOf := func(s Socket) listenerKey {
		addr := s.Addr
		if addr.IsUnspecified() {
			addr = netip.IPv4Unspecified()
		}
		return listenerKey{s.Protocol, s.Port, addr}
	}

	seen := make(map[listenerKey]bool, len(owned))
	for _, s := range owned {
		seen[keyOf(s)] = true
	}

	merged := slices.Clone(owned)
	for _, s := range visible {
		if s.State == Listen && seen[keyOf(s)] {
			continue
		}
		merged = append(merged, s)
	}
	return slices.Compact(Dedupe(merged))
}

// refused reports whether a TCP connection to address is actively rejected,
// which means that nothing listens there.
func refused(address syscall.Sockaddr) bool {
	var (
		ip   net.IP
		zone string
		port int
	)
	switch a := address.(type) {
	case *syscall.SockaddrInet4:
		ip, port = a.Addr[:], a.Port
	case *syscall.SockaddrInet6:
		ip, port = a.Addr[:], a.Port
		if a.ZoneId != 0 {
			zone = strconv.Itoa(int(a.ZoneId))
		}
	default:
		return false
	}
	target := net.TCPAddr{IP: ip, Port: port, Zone: zone}
	conn, err := net.DialTimeout("tcp", target.String(), time.Second)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}
