//go:build darwin

package socket

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/execx"
)

const lsofCommand = "lsof -b -w -nP -iTCP -sTCP:LISTEN -iUDP -F pPn"

// otherUser is the socket of a system service, as every full list holds one.
func otherUser() []byte {
	return append(pcb(5353, 0, 1), owner(uint32(os.Getuid())+1)...)
}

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
	got, err := fakeCollector("", pcblist(listening(3000)), pcblist(otherUser())).Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	if want := []Socket{sock(3000, TCP, "0.0.0.0", Listen, 0), sock(5353, UDP, "0.0.0.0", Listen, 0)}; !slices.Equal(got, want) {
		t.Errorf("Sockets() = %v, want %v", got, want)
	}
}

func TestDarwinCollector_LsofEntryWinsOverKernelList(t *testing.T) {
	lsofOut := "p77\nPTCP\nn127.0.0.1:5000\n"
	tcp := pcblist(listening(5000, 127, 0, 0, 1), listening(5001))

	got, err := fakeCollector(lsofOut, tcp, pcblist(otherUser())).Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	want := []Socket{
		sock(5000, TCP, "127.0.0.1", Listen, 77),
		sock(5001, TCP, "0.0.0.0", Listen, 0),
		sock(5353, UDP, "0.0.0.0", Listen, 0),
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
	c := fakeCollector("p9\nPTCP\nn*:4000\n", pcblist(listening(4000)), pcblist(otherUser()))
	c.runner.(*execx.Fake).Errors = map[string]error{lsofCommand: exitError(t, "1")}

	got, err := c.Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	if want := []Socket{sock(4000, TCP, "0.0.0.0", Listen, 9), sock(5353, UDP, "0.0.0.0", Listen, 0)}; !slices.Equal(got, want) {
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

func TestDarwinCollector_DualStackIsOneSocket(t *testing.T) {
	lsofOut := "p1642\nPTCP\nn*:8123\nPTCP\nn[::]:8123\n"
	tcp := pcblist(append(pcb(8123, 0, 3), tcpcb(1)...))

	got, err := fakeCollector(lsofOut, tcp, pcblist(otherUser())).Sockets(context.Background())
	if err != nil {
		t.Fatalf("Sockets: %v", err)
	}
	if !containsSocket(got, sock(8123, TCP, "0.0.0.0", Listen, 1642)) || len(got) != 2 {
		t.Errorf("Sockets() = %v, want one socket on 8123 with its PID", got)
	}
}

// A restricted view can hold sockets of the process itself, which must not
// make it look complete.
func TestDarwinCollector_OnlyOwnSocketsIsRestricted(t *testing.T) {
	own := pcblist(append(pcb(5353, 0, 1), owner(uint32(os.Getuid()))...))

	_, err := fakeCollector("", pcblist(), own).Sockets(context.Background())
	if !errors.Is(err, ErrRestricted) {
		t.Errorf("error = %v, want ErrRestricted", err)
	}
}

func TestDarwinCollector_MissingLsofUDPSocketIsRestricted(t *testing.T) {
	_, err := fakeCollector("p9\nPUDP\nn*:4000\n", pcblist(), pcblist(otherUser())).Sockets(context.Background())
	if !errors.Is(err, ErrRestricted) {
		t.Errorf("error = %v, want ErrRestricted", err)
	}
}

func TestDarwinCollector_ProbeFreeIgnoresTimeWait(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(l.Addr().(*net.TCPAddr).Port)
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	// The side that closes first keeps the TIME_WAIT entry.
	_ = server.Close()
	_, _ = client.Read(make([]byte, 1))
	_ = client.Close()
	_ = l.Close()
	time.Sleep(100 * time.Millisecond)

	if free, err := (darwinCollector{}).ProbeFree(port); err != nil || !free {
		t.Errorf("ProbeFree with a TIME_WAIT leftover = %v, %v, want true", free, err)
	}
}

func TestRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := &syscall.SockaddrInet4{Port: l.Addr().(*net.TCPAddr).Port, Addr: [4]byte{127, 0, 0, 1}}

	if refused(address) {
		t.Error("refused = true while listening")
	}
	_ = l.Close()
	if !refused(address) {
		t.Error("refused = false after close")
	}
}

// Binding a specific address below 1024 is denied without root, which must not
// turn into an error: a free port 1 is free, also with address reuse.
func TestBindAll_PrivilegedPortWithoutRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can bind every address")
	}
	address := &syscall.SockaddrInet4{Port: 1, Addr: [4]byte{127, 0, 0, 1}}
	if !refused(address) {
		t.Skip("something listens on 127.0.0.1:1")
	}

	free, err := bindAll(syscall.SOCK_STREAM, []syscall.Sockaddr{address}, true)
	if err != nil || !free {
		t.Errorf("bindAll = %v, %v, want true", free, err)
	}
}

// A UDP socket on a multicast address is not among the interface addresses.
func TestDarwinCollector_ProbeFreeSeesMulticastUDPSocket(t *testing.T) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Close(fd) }()
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{224, 0, 0, 251}}); err != nil {
		t.Skipf("cannot bind a multicast address: %v", err)
	}
	bound, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(bound.(*syscall.SockaddrInet4).Port)

	if free, err := (darwinCollector{}).ProbeFree(port); err != nil || free {
		t.Errorf("ProbeFree(%d) = %v, %v, want false", port, free, err)
	}
}
