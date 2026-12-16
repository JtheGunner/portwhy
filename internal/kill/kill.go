package kill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Sentinel errors returned by Run and by the terminators.
var (
	// ErrDeclined means the user answered no at a prompt.
	ErrDeclined = errors.New("declined")
	// ErrProtected means the target is PID 1 or portwhy itself and is never signalled.
	ErrProtected = errors.New("refusing to stop a protected process")
	// ErrStale means the process behind the PID is not the one that was
	// explained (the PID was reused, or its start time could not be verified).
	ErrStale = errors.New("process changed since it was inspected")
	// ErrStillBusy means the port is still taken after the cause was stopped.
	ErrStillBusy = errors.New("port is still busy")
	// ErrNotInteractive means confirmation is needed but there is no terminal
	// and --yes was not given.
	ErrNotInteractive = errors.New("confirmation required but not running on a terminal (use --yes)")
)

// Default timings.
const (
	DefaultGrace         = 5 * time.Second
	DefaultVerifyTimeout = time.Second

	verifyInterval = 50 * time.Millisecond
)

// Options control how Run stops the cause of a busy port.
type Options struct {
	// Yes skips every confirmation prompt.
	Yes bool
	// Force sends SIGKILL immediately instead of SIGTERM plus a grace period.
	Force bool
	// DryRun prints what would happen and never signals.
	DryRun bool
	// Grace is how long to wait after SIGTERM before offering SIGKILL.
	// Zero means DefaultGrace.
	Grace time.Duration
	// VerifyTimeout is how long to wait for the port to become free after a
	// successful stop. Zero means DefaultVerifyTimeout.
	VerifyTimeout time.Duration
	// Interactive reports that In and Out are connected to a terminal.
	Interactive bool
	In          io.Reader
	Out         io.Writer
	// Ports are all ports whose cause the terminator stops. When there are
	// several, the prompt and the dry run name them.
	Ports []uint16
}

// portList renders Ports as "3000, 3001", or "" when there are not several.
func (o Options) portList() string {
	if len(o.Ports) < 2 {
		return ""
	}
	names := make([]string, len(o.Ports))
	for i, p := range o.Ports {
		names[i] = strconv.Itoa(int(p))
	}
	return strings.Join(names, ", ")
}

func (o Options) grace() time.Duration {
	if o.Grace <= 0 {
		return DefaultGrace
	}
	return o.Grace
}

func (o Options) verifyTimeout() time.Duration {
	if o.VerifyTimeout <= 0 {
		return DefaultVerifyTimeout
	}
	return o.VerifyTimeout
}

// PortChecker reports whether nothing is listening on port any more.
type PortChecker func(ctx context.Context, port uint16) (free bool, err error)

// optionAware is implemented by terminators that need the run options, for
// example to ask before escalating to SIGKILL.
type optionAware interface {
	withOptions(o Options) Terminator
}

// preflighter is implemented by terminators that can refuse a target before
// anything is asked or signalled.
type preflighter interface {
	preflight(ctx context.Context) error
}

// Configure applies the run options to t, so that Describe names the command
// Terminate performs under them.
func Configure(t Terminator, o Options) Terminator {
	if a, ok := t.(optionAware); ok {
		return a.withOptions(o)
	}
	return t
}

// Run stops the cause of a busy port with t after confirmation and verifies
// afterwards that check reports the port as free. A nil check skips the
// verification; use Verify to check several ports. Its errors do not name the
// port; the caller reports it.
func Run(ctx context.Context, t Terminator, port uint16, o Options, check PortChecker) error {
	t = Configure(t, o)

	if o.DryRun {
		return dryRun(ctx, t, o)
	}
	if p, ok := t.(preflighter); ok {
		if err := p.preflight(ctx); err != nil {
			return err
		}
	}
	if !o.Yes {
		if !o.Interactive {
			return ErrNotInteractive
		}
		scope := ""
		if ports := o.portList(); ports != "" {
			scope = " for ports " + ports
		}
		ok, err := confirm(ctx, o.In, o.Out, fmt.Sprintf("Run '%s'%s? [y/N] ", t.Describe(), scope))
		if err != nil {
			return err
		}
		if !ok {
			return ErrDeclined
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.Terminate(ctx); err != nil {
		return err
	}
	return Verify(ctx, port, o, check)
}

// dryRun reports what a real run would do without signalling. A protected
// target is named as such instead of "would execute", and is not an error:
// nothing is executed either way.
func dryRun(ctx context.Context, t Terminator, o Options) error {
	if p, ok := t.(preflighter); ok {
		if err := p.preflight(ctx); errors.Is(err, ErrProtected) {
			_, werr := fmt.Fprintf(o.Out, "Dry run, would not execute: %v\n", err)
			return werr
		}
	}
	scope := ""
	if ports := o.portList(); ports != "" {
		scope = " (ports " + ports + ")"
	}
	_, err := fmt.Fprintf(o.Out, "Dry run, would execute: %s%s\n", t.Describe(), scope)
	return err
}

// Verify polls check until the port is free or the verify timeout passes. A nil
// check skips the verification.
func Verify(ctx context.Context, port uint16, o Options, check PortChecker) error {
	if check == nil {
		return nil
	}
	deadline := time.Now().Add(o.verifyTimeout())
	for {
		free, err := check(ctx, port)
		if err != nil {
			return fmt.Errorf("checking the port afterwards: %w", err)
		}
		if free {
			return nil
		}
		if !time.Now().Before(deadline) {
			return ErrStillBusy
		}
		if err := sleep(ctx, verifyInterval); err != nil {
			return err
		}
	}
}

// sleep waits for d or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
