//go:build darwin

package cli

import (
	"os"
	"time"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/detect/launchd"
	"github.com/JtheGunner/portwhy/internal/execx"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/render"
	"github.com/JtheGunner/portwhy/internal/socket"
)

const (
	// commandTimeout bounds every external query (lsof, ps, launchctl).
	commandTimeout = 10 * time.Second
	// stopTimeout leaves room for "launchctl bootout" and "brew services
	// stop", which wait until the service has ended.
	stopTimeout = 2 * time.Minute
)

// launchctlPath is the system launchctl, also named as an argument of
// "launchctl asuser".
const launchctlPath = "/bin/launchctl"

// systemTools pins the tools portwhy runs to their fixed locations, so that a
// changed PATH, as sudo leaves behind, cannot swap them. brew has no fixed
// place: Apple silicon and Intel installs differ.
var systemTools = map[string][]string{
	"ps":        {"/bin/ps"},
	"lsof":      {"/usr/sbin/lsof"},
	"launchctl": {launchctlPath},
	"brew":      {"/opt/homebrew/bin/brew", "/usr/local/bin/brew"},
}

// newLaunchdDetector returns the launchd detector for the user portwhy acts
// for: the current user, or under sudo the user who ran it. A root login
// without sudo has no user domain and gets a detector that matches nothing.
func newLaunchdDetector(query, stop execx.Runner) *launchd.Detector {
	if uid, gid, ok := sudoOwner(os.Geteuid(), os.Getenv); ok {
		// brew refuses to run as root and its services belong to the user, so
		// it runs with the user's rights; every other stop stays with root.
		brew := execx.Pinned(execx.NewRunnerAs(stopTimeout, uid, gid), systemTools)
		return launchd.NewSudoDetector(query, stop, brew, launchctlPath, uid)
	}
	return launchd.NewDetector(query, stop, os.Getuid())
}

// DefaultDeps wires the real macOS collectors and readers.
func DefaultDeps() Deps {
	runner := execx.Pinned(execx.NewRunner(commandTimeout), systemTools)
	procs := proc.NewDarwinReader(runner)
	launchdDetector := newLaunchdDetector(runner, execx.Pinned(execx.NewRunner(stopTimeout), systemTools))
	return Deps{
		Sockets:     socket.NewDarwinCollector(runner),
		Procs:       procs,
		Names:       procs,
		Detector:    launchd.WarnRestart(newDetector(detect.NewGeneric(procs, os.Getpid()), launchdDetector)),
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		IsTTY:       isTerminal(os.Stdout),
		Width:       terminalWidth(os.Stdout),
		ASCII:       render.UseASCII(os.Getenv),
		Stdin:       os.Stdin,
		StdinIsTTY:  isTerminal(os.Stdin),
		StderrIsTTY: isTerminal(os.Stderr),
		Pid:         os.Getpid(),
		Trace:       openTrace(os.Getenv, os.Stderr),
	}
}
