package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/socket"
)

// interruptedInput hands out answers and then, as Ctrl-C does, cancels the
// context while the read stays blocked. The timeout only ends a test whose
// prompt ignores the cancellation.
type interruptedInput struct {
	answers io.Reader
	cancel  context.CancelFunc
}

func (in interruptedInput) Read(p []byte) (int, error) {
	if n, err := in.answers.Read(p); err == nil {
		return n, nil
	}
	in.cancel()
	time.Sleep(time.Second)
	return 0, io.EOF
}

// portsSockets lists one listener per port until that port is marked freed.
type portsSockets struct {
	ports []uint16
	freed map[uint16]bool
}

func (s portsSockets) Sockets(context.Context) ([]socket.Socket, error) {
	var out []socket.Socket
	for i, p := range s.ports {
		if !s.freed[p] {
			out = append(out, listener(p, 42+i))
		}
	}
	return out, nil
}

// separateCauses gives port 3000 (PID 42) and port 3001 (PID 43) a cause of
// their own.
func separateCauses(d *Deps, first, second *fakeTerminator) {
	d.Detector = pidDetector{42: first, 43: second}
}

const wantInterrupted = "portwhy: interrupted; no further signals sent\n"

func assertInterrupted(t *testing.T, exit int, stderr string) {
	t.Helper()
	if exit != 130 {
		t.Errorf("exit = %d, want 130", exit)
	}
	if !strings.Contains(stderr, wantInterrupted) {
		t.Errorf("stderr = %q, want %q", stderr, wantInterrupted)
	}
	for _, unwanted := range []string{"context canceled", "⚠"} {
		if strings.Contains(stderr, unwanted) {
			t.Errorf("stderr = %q, must not contain %q", stderr, unwanted)
		}
	}
}

func TestRun_KillInterruptedAtPromptEndsThePortLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ft := &fakeTerminator{describe: "stop it"}
	d, stderr := killDeps(ft, portsSockets{ports: []uint16{3000, 3001}})
	separateCauses(&d, ft, &fakeTerminator{describe: "stop the other"})
	d.StdinIsTTY, d.StderrIsTTY = true, true
	d.Stdin = interruptedInput{answers: strings.NewReader(""), cancel: cancel}

	got := Run(ctx, d, []string{"3000", "3001"}, Flags{Kill: true})

	assertInterrupted(t, got, stderr.String())
	if ft.calls != 0 {
		t.Errorf("Terminate calls = %d, want 0", ft.calls)
	}
	if n := strings.Count(stderr.String(), "[y/N]"); n != 1 {
		t.Errorf("prompts = %d, want 1: %q", n, stderr.String())
	}
	if !strings.Contains(stderr.String(), "[y/N] \n"+wantInterrupted) {
		t.Errorf("stderr = %q, want the message on a new line after the prompt", stderr.String())
	}
	if strings.Contains(stderr.String(), "Result") {
		t.Errorf("stderr = %q, want no Result box without finished ports", stderr.String())
	}
}

func TestRun_KillInterruptedKeepsResultOfFinishedPorts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sockets := portsSockets{ports: []uint16{3000, 3001}, freed: map[uint16]bool{}}
	ft := &fakeTerminator{describe: "stop it", onTerm: func() { sockets.freed[3000] = true }}
	d, stderr := killDeps(ft, sockets)
	separateCauses(&d, ft, &fakeTerminator{describe: "stop the other"})
	d.StdinIsTTY, d.StderrIsTTY = true, true
	d.Stdin = interruptedInput{answers: strings.NewReader("y\n"), cancel: cancel}

	got := Run(ctx, d, []string{"3000", "3001"}, Flags{Kill: true})

	assertInterrupted(t, got, stderr.String())
	if ft.calls != 1 {
		t.Errorf("Terminate calls = %d, want 1", ft.calls)
	}
	if !strings.Contains(stderr.String(), "Result") {
		t.Errorf("stderr = %q, want the Result box for port 3000", stderr.String())
	}
}

// Ctrl-C while portwhy waits on a stop, or between two ports, has no open
// prompt but ends the loop the same way.
func TestRun_KillInterruptedWhileStopping(t *testing.T) {
	for name, termErr := range map[string]error{
		"stop fails":    errors.New("signal: killed"),
		"stop succeeds": nil,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sockets := portsSockets{ports: []uint16{3000, 3001}, freed: map[uint16]bool{}}
			ft := &fakeTerminator{describe: "stop it", err: termErr, onTerm: func() {
				sockets.freed[3000] = true
				cancel()
			}}
			d, stderr := killDeps(ft, sockets)
			separateCauses(&d, ft, &fakeTerminator{describe: "stop the other"})

			got := Run(ctx, d, []string{"3000", "3001"}, Flags{Kill: true, Yes: true})

			assertInterrupted(t, got, stderr.String())
			if ft.calls != 1 {
				t.Errorf("Terminate calls = %d, want 1", ft.calls)
			}
		})
	}
}

func TestRun_KillInterruptedTakesPrecedenceOverFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := &fakeTerminator{describe: "stop it", err: errors.New("boom")}
	second := &fakeTerminator{describe: "stop the other", err: errors.New("boom"), onTerm: cancel}
	d, stderr := killDeps(first, portsSockets{ports: []uint16{3000, 3001}})
	separateCauses(&d, first, second)

	got := Run(ctx, d, []string{"3000", "3001"}, Flags{Kill: true, Yes: true})

	if got != 130 {
		t.Errorf("exit = %d, want 130", got)
	}
	if !strings.Contains(stderr.String(), "boom") || !strings.Contains(stderr.String(), wantInterrupted) {
		t.Errorf("stderr = %q, want the earlier failure and the interrupt message", stderr.String())
	}
}

func TestRootCmd_HelpDocumentsInterrupt(t *testing.T) {
	cmd, _ := newRootCmd(Deps{})

	for _, want := range []string{"130", "interrupted; no further signals sent"} {
		if !strings.Contains(cmd.Long, want) {
			t.Errorf("help = %q, want %q", cmd.Long, want)
		}
	}
}
