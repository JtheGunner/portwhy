package kill

import (
	"context"
	"errors"
	"io"
	"strings"
	"syscall"
	"testing"
	"time"
)

// interruptedInput hands out answers and then, as Ctrl-C does, cancels the
// context while the read stays blocked. The timeout only ends a test whose
// prompt ignores the cancellation.
type interruptedInput struct {
	answers io.Reader
	cancel  context.CancelFunc
	release chan struct{}
}

func newInterruptedInput(t *testing.T, answers string, cancel context.CancelFunc) *interruptedInput {
	t.Helper()
	in := &interruptedInput{answers: strings.NewReader(answers), cancel: cancel, release: make(chan struct{})}
	t.Cleanup(func() { close(in.release) })
	return in
}

func (in *interruptedInput) Read(p []byte) (int, error) {
	if n, err := in.answers.Read(p); err == nil {
		return n, nil
	}
	in.cancel()
	select {
	case <-in.release:
	case <-time.After(2 * time.Second):
	}
	return 0, io.EOF
}

func TestRun_CancelAtStopPromptDoesNotTerminate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ft := &fakeTerminator{describe: "x"}
	o, out := options("", true)
	o.In = newInterruptedInput(t, "", cancel)

	err := Run(ctx, ft, 3000, o, freePort)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if ft.calls != 0 {
		t.Errorf("Terminate called %d times, want 0", ft.calls)
	}
	if !strings.HasSuffix(out.String(), "[y/N] \n") {
		t.Errorf("output %q does not end the open prompt line", out.String())
	}
}

func TestRun_CancelAtKillPromptSendsNoFurtherSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := &fakeSignaler{diesOn: map[syscall.Signal]bool{syscall.SIGKILL: true}}
	o, out := options("", true)
	o.In = newInterruptedInput(t, "y\n", cancel)

	err := Run(ctx, newTerminator(sig), 3000, o, freePort)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got := sig.signals(); len(got) != 1 || got[0] != syscall.SIGTERM {
		t.Errorf("signals = %v, want only [SIGTERM]", got)
	}
	if !strings.HasSuffix(out.String(), "send SIGKILL? [y/N] \n") {
		t.Errorf("output %q does not end the open prompt line", out.String())
	}
}

// cancellingInput answers and cancels in the same read.
type cancellingInput struct {
	answer io.Reader
	cancel context.CancelFunc
}

func (in cancellingInput) Read(p []byte) (int, error) {
	in.cancel()
	return in.answer.Read(p)
}

func TestRun_CancelWinsOverYes(t *testing.T) {
	// Repeated, because a select between answer and cancellation is random.
	for range 50 {
		ctx, cancel := context.WithCancel(context.Background())
		ft := &fakeTerminator{describe: "x"}
		o, _ := options("", true)
		o.In = cancellingInput{answer: strings.NewReader("y\n"), cancel: cancel}

		err := Run(ctx, ft, 3000, o, freePort)

		if !errors.Is(err, context.Canceled) || ft.calls != 0 {
			t.Fatalf("err = %v, Terminate calls = %d, want context.Canceled and 0", err, ft.calls)
		}
	}
}

func TestRun_CancelledContextAsksAndTerminatesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, yes := range map[string]bool{"prompt": false, "yes": true} {
		t.Run(name, func(t *testing.T) {
			ft := &fakeTerminator{describe: "x"}
			o, out := options("y\n", true)
			o.Yes = yes

			err := Run(ctx, ft, 3000, o, freePort)

			if !errors.Is(err, context.Canceled) || ft.calls != 0 {
				t.Errorf("err = %v, Terminate calls = %d, want context.Canceled and 0", err, ft.calls)
			}
			if out.Len() != 0 {
				t.Errorf("output = %q, want none", out.String())
			}
		})
	}
}

func TestProcessTerminator_CancelledContextSendsNoSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sig := &fakeSignaler{}
	term := newTerminator(sig)

	err := term.Terminate(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(sig.sent) != 0 {
		t.Errorf("signals sent: %v", sig.sent)
	}
}
