//go:build darwin

package socket

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/execx"
)

const lsofCommand = "lsof -nP -iTCP -sTCP:LISTEN -iUDP -F pPn"

// fakeCollector answers lsof with lsofOut and the two socket lists with tcp
// and udp.
func fakeCollector(lsofOut string, tcp, udp []byte) darwinCollector {
	return darwinCollector{
		runner: &execx.Fake{Responses: map[string][]byte{lsofCommand: []byte(lsofOut)}},
		sysctl: func(name string) ([]byte, error) {
			if name == "net.inet.tcp.pcblist_n" {
				return tcp, nil
			}
			return udp, nil
		},
	}
}

func listening(port uint16, addr ...byte) []byte {
	return append(pcb(port, 0, 1, addr...), tcpcb(1)...)
}

func TestDarwinCollector_KernelOnlyListenerKeepsPIDZero(t *testing.T) {
	got, err := fakeCollector("", pcblist(listening(3000)), pcblist()).Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	if want := []Socket{sock(3000, TCP, "0.0.0.0", Listen, 0)}; !slices.Equal(got, want) {
		t.Errorf("Sockets() = %v, want %v", got, want)
	}
}

func TestDarwinCollector_LsofEntryWinsOverKernelList(t *testing.T) {
	lsofOut := "p77\nPTCP\nn127.0.0.1:5000\n"
	tcp := pcblist(listening(5000, 127, 0, 0, 1), listening(5001))

	got, err := fakeCollector(lsofOut, tcp, pcblist()).Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	want := []Socket{
		sock(5000, TCP, "127.0.0.1", Listen, 77),
		sock(5001, TCP, "0.0.0.0", Listen, 0),
	}
	if !slices.Equal(got, want) {
		t.Errorf("Sockets() = %v, want %v", got, want)
	}
}

func TestDarwinCollector_EmptyKernelListIsRestricted(t *testing.T) {
	got, err := fakeCollector("", pcblist(), pcblist()).Sockets(context.Background())
	if !errors.Is(err, ErrRestricted) || len(got) != 0 {
		t.Fatalf("Sockets() = %v, %v, want nothing and ErrRestricted", got, err)
	}
}

func TestDarwinCollector_MissingLsofListenerIsRestricted(t *testing.T) {
	lsofOut := "p9\nPTCP\nn*:4000\n"

	got, err := fakeCollector(lsofOut, pcblist(listening(5001)), pcblist()).Sockets(context.Background())
	if !errors.Is(err, ErrRestricted) {
		t.Fatalf("error = %v, want ErrRestricted", err)
	}
	if !containsSocket(got, sock(4000, TCP, "0.0.0.0", Listen, 9)) {
		t.Errorf("Sockets() = %v, want the lsof listener", got)
	}
}

// exitError returns a real *exec.ExitError with the given status.
func exitError(t *testing.T, code string) error {
	t.Helper()
	_, err := execx.NewRunner(5*time.Second).Run(context.Background(), "sh", "-c", "exit "+code)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected an exit error, got %v", err)
	}
	return err
}

func TestDarwinCollector_LsofExitOneKeepsOutput(t *testing.T) {
	c := fakeCollector("p9\nPTCP\nn*:4000\n", pcblist(listening(4000)), pcblist())
	c.runner.(*execx.Fake).Errors = map[string]error{lsofCommand: exitError(t, "1")}

	got, err := c.Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	if want := []Socket{sock(4000, TCP, "0.0.0.0", Listen, 9)}; !slices.Equal(got, want) {
		t.Errorf("Sockets() = %v, want %v", got, want)
	}
}

func TestDarwinCollector_LsofFailureIsAnError(t *testing.T) {
	for name, failure := range map[string]error{"missing": exec.ErrNotFound, "exit status 2": exitError(t, "2")} {
		c := fakeCollector("", pcblist(), pcblist())
		c.runner.(*execx.Fake).Errors = map[string]error{lsofCommand: failure}

		if _, err := c.Sockets(context.Background()); !errors.Is(err, failure) {
			t.Errorf("%s: error = %v, want one wrapping %v", name, err, failure)
		}
	}
}

func TestDarwinCollector_UnreadableListIsAnError(t *testing.T) {
	boom := errors.New("boom")
	c := fakeCollector("", pcblist(), pcblist())
	c.sysctl = func(string) ([]byte, error) { return nil, boom }
	if _, err := c.Sockets(context.Background()); !errors.Is(err, boom) {
		t.Errorf("error = %v, want one wrapping boom", err)
	}

	_, err := fakeCollector("", []byte("junk"), pcblist()).Sockets(context.Background())
	if err == nil || errors.Is(err, ErrRestricted) {
		t.Errorf("error = %v, want a parse error", err)
	}
}

func TestDarwinCollector_MalformedLsofOutputIsAnError(t *testing.T) {
	if _, err := fakeCollector("n*:80\n", pcblist(), pcblist()).Sockets(context.Background()); err == nil {
		t.Fatal("Sockets returned nil error for malformed lsof output")
	}
}

func TestDarwinCollector_ProbeFreeSeesLoopbackListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(l.Addr().(*net.TCPAddr).Port)
	c := darwinCollector{}

	if free, err := c.ProbeFree(port); err != nil || free {
		t.Errorf("ProbeFree while listening = %v, %v, want false", free, err)
	}
	_ = l.Close()
	if free, err := c.ProbeFree(port); err != nil || !free {
		t.Errorf("ProbeFree after close = %v, %v, want true", free, err)
	}
}
