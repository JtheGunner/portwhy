package report

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

type managedProcs map[int]proc.Process

func (m managedProcs) Read(_ context.Context, pid int) (proc.Process, error) { return m[pid], nil }

type managedSockets []socket.Socket

func (m managedSockets) Sockets(context.Context) ([]socket.Socket, error) { return m, nil }

type stubTerminator struct{ kill.Terminator }

// sourceDetector gives every process a terminator and the source listed for
// its name; the default is the generic process source.
type sourceDetector map[string]detect.Source

func (d sourceDetector) Detect(_ context.Context, _ socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	source, ok := d[p.Name]
	if !ok {
		source = detect.SourceProcess
	}
	return &detect.Explanation{Source: source, Title: p.Name, Terminator: stubTerminator{}}, true
}

func explainShared(t *testing.T, d detect.Detector, procs ...proc.Process) []Finding {
	t.Helper()
	byPID := managedProcs{}
	var sockets managedSockets
	for _, p := range procs {
		byPID[p.PID] = p
		sockets = append(sockets, socket.Socket{Port: 22, Protocol: socket.TCP, Addr: netip.MustParseAddr("0.0.0.0"), State: socket.Listen, PID: p.PID})
	}
	reports, err := Service{Sockets: sockets, Procs: byPID, Detector: d}.Explain(context.Background(), []uint16{22})
	if err != nil {
		t.Fatal(err)
	}
	return reports[0].Findings
}

func child(pid int, name string, parent int) proc.Process {
	return proc.Process{PID: pid, PPID: parent, Name: name, Ancestors: []proc.Ancestor{{PID: parent}}}
}

func TestExplain_ManagersOnASharedSocket(t *testing.T) {
	tests := map[string]struct {
		detector sourceDetector
		procs    []proc.Process
		// keeps lists the PIDs that keep a terminator, blocked those that
		// cannot be stopped.
		keeps, blocked []int
		hint           string
	}{
		"user manager with its socket activated service": {
			procs:   []proc.Process{child(900, "systemd", 1), child(901, "server", 900)},
			keeps:   []int{901},
			blocked: []int{900, 901},
			hint:    ".socket",
		},
		"system manager with a systemd service": {
			detector: sourceDetector{"sshd": detect.SourceSystemd},
			procs:    []proc.Process{child(1, "systemd", 0), child(700, "sshd", 1)},
			keeps:    []int{700},
			blocked:  []int{1, 700},
			hint:     ".socket",
		},
		// Booting out the job removes the socket from launchd as well.
		"launchd does not block its job": {
			detector: sourceDetector{"server": detect.SourceLaunchd},
			procs:    []proc.Process{child(1, "launchd", 0), child(700, "server", 1)},
			keeps:    []int{700},
			blocked:  []int{1},
			hint:     "service manager",
		},
		"application running as PID 1 with a worker": {
			procs:   []proc.Process{child(1, "nginx", 0), child(7, "nginx", 1)},
			keeps:   []int{7},
			blocked: []int{1, 7},
			hint:    "first process",
		},
		"supervisor with its child": {
			procs:   []proc.Process{child(50, "supervisord", 1), child(51, "worker", 50)},
			keeps:   []int{51},
			blocked: []int{50, 51},
			hint:    "service manager",
		},
		"user manager alone": {
			procs:   []proc.Process{child(900, "systemd", 1)},
			blocked: []int{900},
			hint:    ".socket",
		},
		"supervisor alone can be stopped": {
			procs: []proc.Process{child(50, "supervisord", 1)},
			keeps: []int{50},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			findings := explainShared(t, tt.detector, tt.procs...)

			var keeps, blocked []int
			for _, f := range findings {
				if f.Explanation.Terminator != nil {
					keeps = append(keeps, f.Socket.PID)
				}
				if f.Blocked != "" {
					blocked = append(blocked, f.Socket.PID)
					if !strings.Contains(f.Blocked, tt.hint) || !slices.Contains(f.Explanation.Hints, f.Blocked) {
						t.Errorf("PID %d: Blocked = %q, hints %q, want %q in both", f.Socket.PID, f.Blocked, f.Explanation.Hints, tt.hint)
					}
				}
			}
			if !slices.Equal(keeps, tt.keeps) || !slices.Equal(blocked, tt.blocked) {
				t.Errorf("terminators %v, blocked %v, want %v and %v", keeps, blocked, tt.keeps, tt.blocked)
			}
		})
	}
}

func TestParentsFirst_ManagersAreNobodysMasterAndComeLast(t *testing.T) {
	manager := holder(900, 1)
	manager.Process.Name = "systemd"
	all := []Finding{manager, holder(100, 500, 900, 1), holder(500, 900, 1)}

	if got := pidsOf(ParentsFirst(all)); !slices.Equal(got, []int{500, 100, 900}) {
		t.Errorf("ParentsFirst() = %v, want [500 100 900]", got)
	}
	if StartedByHolder(all[2], all) {
		t.Error("StartedByHolder() = true for a service of the user manager, want false")
	}
}
