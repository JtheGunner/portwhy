package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

const masterPID = 500

// sharedSocket is port 3000 shared by a master and two workers with lower
// PIDs. The port is free once every process in needed has been stopped.
type sharedSocket struct {
	needed  []int
	stopped map[int]bool
}

func (s *sharedSocket) Sockets(context.Context) ([]socket.Socket, error) {
	if !slices.ContainsFunc(s.needed, func(pid int) bool { return !s.stopped[pid] }) {
		return nil, nil
	}
	return []socket.Socket{listener(3000, 100), listener(3000, 101), listener(3000, masterPID)}, nil
}

type familyProcs struct{}

func (familyProcs) Read(_ context.Context, pid int) (proc.Process, error) {
	p := proc.Process{PID: pid, PPID: 1, Name: "nginx", Ancestors: []proc.Ancestor{{PID: 1}}}
	if pid != masterPID {
		p.PPID = masterPID
		p.Ancestors = []proc.Ancestor{{PID: masterPID}, {PID: 1}}
	}
	return p, nil
}

// runSharedSocket kills port 3000. It returns the PIDs in the order they were
// stopped; errs makes the stop of a PID fail.
func runSharedSocket(needed []int, errs map[int]error, flags Flags) (code int, order []int, stderr string) {
	s := &sharedSocket{needed: needed, stopped: map[int]bool{}}
	detector := pidDetector{}
	for _, pid := range []int{100, 101, masterPID} {
		detector[pid] = &fakeTerminator{describe: fmt.Sprintf("kill -TERM %d", pid), err: errs[pid], onTerm: func() {
			order = append(order, pid)
			s.stopped[pid] = errs[pid] == nil
		}}
	}
	d, out := killDeps(nil, s)
	d.Procs, d.Detector = familyProcs{}, detector
	flags.Kill = true
	code = Run(context.Background(), d, []string{"3000"}, flags)
	return code, order, out.String()
}

func TestRun_KillStopsTheMasterFirst(t *testing.T) {
	code, order, stderr := runSharedSocket([]int{masterPID}, nil, Flags{Yes: true})

	if code != 0 || !slices.Equal(order, []int{masterPID}) {
		t.Errorf("exit = %d, stopped %v, want 0 and only the master\nstderr: %s", code, order, stderr)
	}
}

func TestRun_KillStopsWorkersThatOutliveTheMaster(t *testing.T) {
	code, order, stderr := runSharedSocket([]int{100, 101, masterPID}, nil, Flags{Yes: true})

	if code != 0 || !slices.Equal(order, []int{masterPID, 100, 101}) {
		t.Errorf("exit = %d, stopped %v, want 0 and master, then workers\nstderr: %s", code, order, stderr)
	}
	if strings.Contains(stderr, "still busy") || strings.Count(stderr, "is free") != 1 {
		t.Errorf("stderr = %q, want the port reported free once", stderr)
	}
}

func TestRun_KillFreedPortIsNotAFailure(t *testing.T) {
	errs := map[int]error{100: errors.New("still running after SIGKILL")}

	code, _, stderr := runSharedSocket([]int{masterPID, 101}, errs, Flags{Yes: true})

	if code != 0 {
		t.Errorf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	if strings.Contains(stderr, "Failed") || strings.Count(stderr, "is free") < 1 {
		t.Errorf("stderr = %q, want the port reported free and no failure", stderr)
	}
	if !strings.Contains(stderr, "still running after SIGKILL") {
		t.Errorf("stderr = %q, want the error of the worker mentioned", stderr)
	}
}

// A port that turns out free counts as freed, even if every stop failed.
func TestRun_KillFailedStopOfAFreePortExit0(t *testing.T) {
	c := &freeingSockets{}
	ft := &fakeTerminator{describe: "x", err: errors.New("boom"), onTerm: func() { c.freed = true }}
	d, stderr := killDeps(ft, c)

	got := Run(context.Background(), d, []string{"3000"}, Flags{Kill: true, Yes: true})

	if got != 0 || !strings.Contains(stderr.String(), "Port 3000 is free.") {
		t.Errorf("exit = %d, want 0 and the port reported free\nstderr: %s", got, stderr)
	}
}

func TestRun_KillSharedSocketStillBusyExit3(t *testing.T) {
	errs := map[int]error{masterPID: fmt.Errorf("x: %w", kill.ErrStillBusy), 101: errors.New("boom")}

	code, _, stderr := runSharedSocket([]int{masterPID, 101}, errs, Flags{Yes: true})

	if code != 3 || !strings.Contains(stderr, "boom") || !strings.Contains(stderr, "still busy") {
		t.Errorf("exit = %d, want 3 and both errors\nstderr: %s", code, stderr)
	}
}

func TestRun_KillDryRunListsTheMasterFirst(t *testing.T) {
	_, order, stderr := runSharedSocket([]int{masterPID}, nil, Flags{Yes: true, DryRun: true})

	master, worker := strings.Index(stderr, "execute: kill -TERM 500"), strings.Index(stderr, "execute: kill -TERM 100")
	if len(order) != 0 || master < 0 || worker < master {
		t.Errorf("stopped %v, stderr = %q, want nothing stopped and the master listed first", order, stderr)
	}
}
