package report

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/JtheGunner/portwhy/internal/detect"
)

// initPID is the system's first process. Every orphan and service descends
// from it.
const initPID = 1

const (
	systemdName = "systemd"
	launchdName = "launchd"
)

// managerNames are the process names of init and service managers. They hold
// sockets on behalf of their services (socket activation) and stopping one
// ends every service it runs. "systemd" covers `systemd --user` as well.
var managerNames = []string{systemdName, launchdName, "init", "supervisord", "runsv", "runsvdir", "s6-supervise", "s6-svscan", "inetd", "xinetd"}

// ParentsFirst returns the findings of one port ordered so that a holder comes
// before every holder it started, directly or indirectly: a master precedes its
// workers whatever their PIDs are. Init and service managers are nobody's
// master and come last. Otherwise unrelated holders keep their order. The input
// is not modified.
func ParentsFirst(findings []Finding) []Finding {
	holders := holderPIDs(findings)
	out := slices.Clone(findings)
	slices.SortStableFunc(out, func(a, b Finding) int {
		return cmp.Or(
			compareBool(isManager(a), isManager(b)),
			cmp.Compare(holderDepth(a, holders), holderDepth(b, holders)),
		)
	})
	return out
}

// StartedByHolder reports whether the owner of f descends from the owner of
// another of the findings that is not an init or service manager.
func StartedByHolder(f Finding, findings []Finding) bool {
	return holderDepth(f, holderPIDs(findings)) > 0
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

func isManager(f Finding) bool {
	if f.Process == nil {
		return f.Socket.PID == initPID
	}
	return f.Process.PID == initPID || slices.Contains(managerNames, f.Process.Name)
}

func holderPIDs(findings []Finding) map[int]bool {
	pids := make(map[int]bool, len(findings))
	for _, f := range findings {
		if f.Process != nil && !isManager(f) {
			pids[f.Process.PID] = true
		}
	}
	return pids
}

// holderDepth counts the holders among the ancestors of f's process.
func holderDepth(f Finding, holders map[int]bool) int {
	p := f.Process
	if p == nil {
		return 0
	}
	found := make(map[int]bool)
	if holders[p.PPID] {
		found[p.PPID] = true
	}
	for _, a := range p.Ancestors {
		if holders[a.PID] {
			found[a.PID] = true
		}
	}
	delete(found, p.PID)
	return len(found)
}

// guardManagers protects the init and service managers among the findings of
// one port. A manager that would be signalled directly loses its Terminator
// when it shares the socket, and the systemd user manager loses it even alone.
// Unless that manager is launchd, whose jobs take the socket with them when
// booted out, no other holder of the socket can free it either, so all of them
// are marked as blocked.
func guardManagers(findings []Finding) {
	for i := range findings {
		m := findings[i]
		if !isManager(m) || m.Explanation.Source != detect.SourceProcess {
			continue
		}
		userManager := m.Process != nil && m.Process.PID != initPID && m.Process.Name == systemdName
		if !userManager && !slices.ContainsFunc(findings, func(f Finding) bool { return sharesSocket(f, m) }) {
			continue
		}
		reason := managerReason(m)
		findings[i].Explanation.Terminator = nil
		block(&findings[i], reason)
		if m.Process != nil && m.Process.Name == launchdName {
			continue
		}
		for j := range findings {
			if sharesSocket(findings[j], m) {
				block(&findings[j], reason)
			}
		}
	}
}

// sharesSocket reports whether f is another process on the socket of m.
func sharesSocket(f, m Finding) bool {
	return f.Socket.PID != m.Socket.PID && f.Socket.Protocol == m.Socket.Protocol && f.Socket.Addr == m.Socket.Addr
}

func block(f *Finding, reason string) {
	if f.Blocked != "" {
		return
	}
	f.Blocked = reason
	f.Explanation.Hints = append(slices.Clip(f.Explanation.Hints), reason)
}

// managerReason says why portwhy cannot free a socket that m holds.
func managerReason(m Finding) string {
	// In a container PID 1 may be the application itself.
	if m.Process == nil || !slices.Contains(managerNames, m.Process.Name) {
		return "The system's first process (PID 1) holds this socket; portwhy never signals it, so the port cannot be freed here."
	}
	if m.Process.Name != systemdName {
		return fmt.Sprintf("%s (PID %d) is a service manager that holds this socket; portwhy does not signal it. Release the port through the service manager.", m.Process.Name, m.Process.PID)
	}
	command := "systemctl"
	if m.Process.PID != initPID {
		command = "systemctl --user"
	}
	return fmt.Sprintf("systemd (PID %d) holds this socket (socket activation); stopping the service does not free the port. Stop the matching .socket unit: see '%s list-sockets'.", m.Process.PID, command)
}
