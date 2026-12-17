package launchd

import (
	"context"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// restartHint warns that a stopped process may come back.
const restartHint = "launchd started this process; if a job with KeepAlive owns it, launchd starts it again shortly after a stop and the port is busy again"

type warnRestart struct{ next detect.Detector }

// WarnRestart returns a Detector that asks next and adds a restart hint to an
// explanation that is stopped with a signal although launchd is the parent of
// the process. A job that this package recognises is unloaded instead and
// stays down, but a job of the system domain, or one it leaves out on
// purpose, is only signalled and may be started again. The hint says "may":
// an orphaned process has launchd as its parent too.
func WarnRestart(next detect.Detector) detect.Detector {
	return warnRestart{next: next}
}

func (w warnRestart) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	e, ok := w.next.Detect(ctx, s, p)
	if !ok || e == nil || p == nil {
		return e, ok
	}
	if p.PPID == launchdPID && e.Source == detect.SourceProcess && e.Terminator != nil {
		e.Hints = append(e.Hints, restartHint)
	}
	return e, ok
}
