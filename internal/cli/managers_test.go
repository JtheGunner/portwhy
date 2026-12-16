package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

const (
	userManagerPID = 900
	activatedPID   = 901
)

// activatedProcs is a socket activated service below the systemd user manager.
type activatedProcs struct{}

func (activatedProcs) Read(_ context.Context, pid int) (proc.Process, error) {
	if pid == userManagerPID {
		return proc.Process{PID: pid, PPID: 1, Name: "systemd", Ancestors: []proc.Ancestor{{PID: 1}}}, nil
	}
	return proc.Process{PID: pid, PPID: userManagerPID, Name: "server", Ancestors: []proc.Ancestor{{PID: userManagerPID}, {PID: 1}}}, nil
}

// activatedDetector explains the service as a systemd unit, so --source can
// hide the manager.
type activatedDetector struct{ terminators pidDetector }

func (a activatedDetector) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	e, ok := a.terminators.Detect(ctx, s, p)
	if s.PID == activatedPID {
		e.Source, e.Title = detect.SourceSystemd, "server.service"
	}
	return e, ok
}

func runActivated(pids []int, flags Flags) (code int, stopped []int, stderr string) {
	var sockets []socket.Socket
	terminators := pidDetector{}
	for _, pid := range pids {
		sockets = append(sockets, listener(3000, pid))
		terminators[pid] = &fakeTerminator{describe: "stop", onTerm: func() { stopped = append(stopped, pid) }}
	}
	d, out := killDeps(nil, fakeSockets{sockets: sockets})
	d.Procs, d.Detector = activatedProcs{}, activatedDetector{terminators}
	flags.Kill = true
	code = Run(context.Background(), d, []string{"3000"}, flags)
	return code, stopped, out.String()
}

func TestRun_KillNeverSignalsTheManagerOfASocketActivatedService(t *testing.T) {
	both := []int{userManagerPID, activatedPID}
	tests := map[string]struct {
		pids  []int
		flags Flags
	}{
		"shared socket":            {pids: both, flags: Flags{Yes: true}},
		"manager alone":            {pids: []int{userManagerPID}, flags: Flags{Yes: true}},
		"manager hidden by source": {pids: both, flags: Flags{Yes: true, Source: []string{"systemd"}}},
		"forced":                   {pids: both, flags: Flags{Yes: true, Force: true}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			code, stopped, stderr := runActivated(tt.pids, tt.flags)

			if code != exitKillFailure || len(stopped) != 0 {
				t.Errorf("exit = %d, stopped %v, want 3 and nothing\nstderr: %s", code, stopped, stderr)
			}
			if strings.Count(stderr, "Failed") != 1 || !strings.Contains(stderr, ".socket") || strings.Contains(stderr, "sudo") {
				t.Errorf("stderr = %q, want one failure that points at the .socket unit", stderr)
			}
		})
	}
}

func TestRun_KillDryRunOffersNoStopOnASocketActivatedPort(t *testing.T) {
	_, stopped, stderr := runActivated([]int{userManagerPID, activatedPID}, Flags{Yes: true, DryRun: true})

	if len(stopped) != 0 || strings.Contains(stderr, "would execute") || strings.Count(stderr, ".socket") != 1 {
		t.Errorf("stopped %v, stderr = %q, want only the .socket hint, once", stopped, stderr)
	}
}
