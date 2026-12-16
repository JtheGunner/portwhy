package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/report"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// sharedCause is one process listening on ports 3000 and 3001. kept is the port
// it still holds after being stopped, or 0 if the stop frees both.
type sharedCause struct {
	stopped bool
	kept    uint16
}

func (s *sharedCause) Sockets(context.Context) ([]socket.Socket, error) {
	var sockets []socket.Socket
	for _, port := range []uint16{3000, 3001} {
		if !s.stopped || port == s.kept {
			sockets = append(sockets, listener(port, 42))
		}
	}
	return sockets, nil
}

// runSharedCause runs a kill on both ports of one process. A non-empty input is
// typed at a terminal.
func runSharedCause(c *sharedCause, ft *fakeTerminator, flags Flags, input string) (code int, stderr string) {
	// A stop that fails frees nothing.
	if ft.err == nil {
		ft.onTerm = func() { c.stopped = true }
	}
	d, out := killDeps(ft, c)
	if input != "" {
		d.StdinIsTTY, d.StderrIsTTY = true, true
		d.Stdin = strings.NewReader(input)
	}
	code = Run(context.Background(), d, []string{"3000", "3001"}, flags)
	return code, out.String()
}

func TestRun_KillSharedCauseAsksOnceNamingBothPorts(t *testing.T) {
	ft := &fakeTerminator{describe: "kill -TERM 42"}

	code, stderr := runSharedCause(&sharedCause{}, ft, Flags{Kill: true}, "y\n")

	if code != 0 {
		t.Errorf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	if ft.calls != 1 {
		t.Errorf("Terminate calls = %d, want 1", ft.calls)
	}
	const prompt = "Run 'kill -TERM 42' for ports 3000, 3001? [y/N] "
	if strings.Count(stderr, "[y/N]") != 1 || !strings.Contains(stderr, prompt) {
		t.Errorf("stderr = %q, want exactly the prompt %q", stderr, prompt)
	}
	for _, want := range []string{"Port 3000 is free.", "Port 3001 is free."} {
		if strings.Count(stderr, want) != 1 {
			t.Errorf("stderr = %q, want %q once", stderr, want)
		}
	}
}

func TestRun_KillSharedCauseDeclinedLeavesBothPorts(t *testing.T) {
	ft := &fakeTerminator{describe: "kill -TERM 42"}

	code, stderr := runSharedCause(&sharedCause{}, ft, Flags{Kill: true}, "n\ny\n")

	if code != 0 {
		t.Errorf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	if ft.calls != 0 {
		t.Errorf("Terminate calls = %d, want 0", ft.calls)
	}
	if strings.Count(stderr, "[y/N]") != 1 {
		t.Errorf("stderr = %q, want one prompt", stderr)
	}
	for _, want := range []string{"Port 3000 left untouched.", "Port 3001 left untouched."} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestRun_KillSharedCauseJudgesEveryPortOnItsOwn(t *testing.T) {
	for _, kept := range []uint16{3000, 3001} {
		ft := &fakeTerminator{describe: "docker stop web"}

		code, stderr := runSharedCause(&sharedCause{kept: kept}, ft, Flags{Kill: true, Yes: true}, "")

		busy, free := "Port 3000: port is still busy", "Port 3001 is free."
		if kept == 3001 {
			busy, free = "Port 3001: port is still busy", "Port 3000 is free."
		}
		if code != 3 || ft.calls != 1 || !strings.Contains(stderr, busy) || !strings.Contains(stderr, free) {
			t.Errorf("kept %d: exit = %d, calls = %d, want 3, 1, %q and %q\nstderr: %s",
				kept, code, ft.calls, busy, free, stderr)
		}
	}
}

func TestRun_KillSharedCauseFailedStopFailsBothPorts(t *testing.T) {
	ft := &fakeTerminator{describe: "docker stop web", err: errors.New("boom")}

	code, stderr := runSharedCause(&sharedCause{}, ft, Flags{Kill: true, Yes: true}, "")

	if code != 3 || ft.calls != 1 {
		t.Errorf("exit = %d, calls = %d, want 3 and 1", code, ft.calls)
	}
	for _, want := range []string{"Port 3000: boom", "Port 3001: boom"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestRun_KillSharedCauseDryRunAnnouncesOnce(t *testing.T) {
	ft := &fakeTerminator{describe: "kill -TERM 42"}

	_, stderr := runSharedCause(&sharedCause{}, ft, Flags{Kill: true, DryRun: true}, "")

	const want = "Dry run, would execute: kill -TERM 42 (ports 3000, 3001)\n"
	if ft.calls != 0 || stderr != want {
		t.Errorf("calls = %d, stderr = %q, want 0 and %q", ft.calls, stderr, want)
	}
}

func TestRun_KillSeparateCausesAreConfirmedSeparately(t *testing.T) {
	d, stderr := killDeps(nil, portsSockets{ports: []uint16{3000, 3001}})
	separateCauses(&d, &fakeTerminator{describe: "kill -TERM 42"}, &fakeTerminator{describe: "kill -TERM 43"})
	d.StdinIsTTY, d.StderrIsTTY = true, true
	d.Stdin = strings.NewReader("n\nn\n")

	Run(context.Background(), d, []string{"3000", "3001"}, Flags{Kill: true})

	for _, want := range []string{"Run 'kill -TERM 42'? [y/N] ", "Run 'kill -TERM 43'? [y/N] "} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr = %q, want %q", stderr.String(), want)
		}
	}
}

// A blocked finding is never stopped, so the prompt must not name its port.
func TestPortsStoppedBy_LeavesOutBlockedPorts(t *testing.T) {
	ft := &fakeTerminator{describe: "kill -TERM 42"}
	finding := func(blocked string) report.Finding {
		return report.Finding{Blocked: blocked, Explanation: detect.Explanation{Terminator: ft}}
	}
	reports := []report.PortReport{
		{Port: 3000, Findings: []report.Finding{finding("")}},
		{Port: 3001, Findings: []report.Finding{finding("a service manager holds the socket too")}},
		{Port: 3002, Findings: []report.Finding{finding("")}},
	}

	got := portsStoppedBy(reports, "kill -TERM 42")

	if want := []uint16{3000, 3002}; !slices.Equal(got, want) {
		t.Errorf("ports = %v, want %v", got, want)
	}
}
