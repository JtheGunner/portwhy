package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

type helperProcs struct{}

func (helperProcs) Read(_ context.Context, pid int) (proc.Process, error) {
	return proc.Process{PID: pid, Name: "com.docker.backend"}, nil
}

// A forwarding helper must not reach a platform detector, which would offer to
// stop its service, or the signal-based fallback, also without a daemon.
func TestChainDetectors_NoStopForForwardingHelper(t *testing.T) {
	platform := fixedDetector{t: &fakeTerminator{describe: "launchctl bootout"}}
	chain := chainDetectors(nil, "", detect.Generic(), platform)

	got, ok := chain.Detect(context.Background(), socket.Socket{}, &proc.Process{PID: 700, Name: "com.docker.backend"})

	if !ok || got.Terminator != nil {
		t.Errorf("Detect() = %+v, %v, want an explanation without a Terminator", got, ok)
	}
}

func TestRun_KillRefusesForwardingHelper(t *testing.T) {
	d, stderr := killDeps(nil, &freeingSockets{})
	d.Procs = helperProcs{}

	got := Run(context.Background(), d, []string{"3000"}, Flags{Kill: true, Yes: true})

	if got != 3 {
		t.Errorf("exit = %d, want 3", got)
	}
	if out := stderr.String(); !strings.Contains(out, "forwarding helper") || strings.Contains(out, "sudo") {
		t.Errorf("stderr = %q, want the helper refusal and no sudo hint", out)
	}
}
