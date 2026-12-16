//go:build darwin

package socket

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"slices"
	"syscall"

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

// snapshot reads both sources. complete is false if the kernel list holds no
// socket at all or misses a TCP listener that lsof reports.
func (c darwinCollector) snapshot(ctx context.Context) (owned, visible []Socket, complete bool, err error) {
	owned, err = c.lsofSockets(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	var total int
	for _, protocol := range []Protocol{TCP, UDP} {
		data, err := c.sysctl("net.inet." + string(protocol) + ".pcblist_n")
		if err != nil {
			return nil, nil, false, fmt.Errorf("read %s socket list: %w", protocol, err)
		}
		parsed, records, err := parsePcblist(data, protocol)
		if err != nil {
			return nil, nil, false, fmt.Errorf("parse %s socket list: %w", protocol, err)
		}
		visible = append(visible, parsed...)
		total += records
	}

	listening := make(map[uint16]bool)
	for _, s := range visible {
		if s.Protocol == TCP && s.State == Listen {
			listening[s.Port] = true
		}
	}
	for _, s := range owned {
		if s.Protocol == TCP && !listening[s.Port] {
			return owned, visible, false, nil
		}
	}
	return owned, visible, total > 0, nil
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

// ProbeFree implements PortProber by binding the wildcard addresses without
// address reuse, which fails if any socket holds the port.
func (c darwinCollector) ProbeFree(port uint16) (bool, error) {
	for _, kind := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM} {
		for _, address := range []syscall.Sockaddr{
			&syscall.SockaddrInet4{Port: int(port)},
			&syscall.SockaddrInet6{Port: int(port)},
		} {
			err := bindOnce(kind, address)
			if errors.Is(err, syscall.EADDRINUSE) {
				return false, nil
			}
			if err != nil {
				return false, fmt.Errorf("probe port %d: %w", port, err)
			}
		}
	}
	return true, nil
}

func bindOnce(kind int, address syscall.Sockaddr) error {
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
	return syscall.Bind(fd, address)
}

func (c darwinCollector) lsofSockets(ctx context.Context) ([]Socket, error) {
	out, err := c.runner.Run(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-iUDP", "-F", "pPn")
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
