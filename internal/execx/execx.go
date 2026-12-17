// Package execx runs external commands behind an interface so that code which
// shells out stays testable. All command execution in portwhy goes through it.
package execx

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// waitDelay bounds how long Run waits for output pipes to close after a
// command was killed.
const waitDelay = time.Second

// localeOverrides is appended to the environment of every command, where it
// wins over the user's settings. Parsers rely on untranslated dates (LC_TIME)
// and on tools printing non-ASCII text as is (LC_CTYPE). LC_ALL has to be
// emptied because it would override both; setting it to "C" instead would make
// ps and lsof escape non-ASCII bytes. "UTF-8" is a macOS locale name; where it
// is unknown, as on most Linux systems, the tools fall back to "C".
var localeOverrides = []string{"LC_ALL=", "LC_TIME=C", "LC_CTYPE=UTF-8"}

// Runner executes an external command and returns its standard output.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type commandRunner struct {
	timeout time.Duration
	// attr, when set, is the process attributes of every command; the unix
	// NewRunnerAs uses it to run commands as another user.
	attr *syscall.SysProcAttr
}

// NewRunner returns a Runner that stops every command after timeout. A
// non-positive timeout means no limit beyond the caller's context.
func NewRunner(timeout time.Duration) Runner {
	return commandRunner{timeout: timeout}
}

// Run executes name with args in the caller's environment, except for the
// locale settings that decide how output is formatted. A failing command yields an error that includes
// the command line and its standard error output, and any standard output the
// command produced before failing is returned alongside it (tools such as
// lsof exit 1 when nothing matches yet may still print partial results). A
// command stopped by the timeout or by ctx yields an error wrapping the
// context's error and no output.
func (r commandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if r.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(cmd.Environ(), localeOverrides...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = waitDelay
	cmd.SysProcAttr = r.attr

	if err := cmd.Run(); err != nil {
		commandLine := Key(name, args...)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%s: %w", commandLine, ctxErr)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return stdout.Bytes(), fmt.Errorf("%s: %w: %s", commandLine, err, msg)
		}
		return stdout.Bytes(), fmt.Errorf("%s: %w", commandLine, err)
	}
	return stdout.Bytes(), nil
}

// Key renders a command line the way Fake looks it up: the name and the
// arguments joined by single spaces.
func Key(name string, args ...string) string {
	return strings.Join(append([]string{name}, args...), " ")
}
