//go:build unix

package execx

import (
	"os"
	"syscall"
	"time"
)

// NewRunnerAs returns a Runner that runs every command as the user with the
// given uid and gid, with no supplementary groups, and otherwise behaves like
// NewRunner. It is for dropping the privileges of a root process (sudo) before
// calling a tool that must not run as root. The kernel refuses the switch when
// the caller lacks the right to it, so the Runner can never gain privileges:
// as an ordinary user, only the caller's own uid and gid work.
func NewRunnerAs(timeout time.Duration, uid, gid int) Runner {
	return commandRunner{timeout: timeout, attr: &syscall.SysProcAttr{Credential: &syscall.Credential{
		Uid:         uint32(uid),
		Gid:         uint32(gid),
		NoSetGroups: os.Geteuid() != 0,
	}}}
}
