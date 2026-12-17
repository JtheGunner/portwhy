//go:build e2e

// Package e2e runs the built portwhy binary against real listeners.
package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const listenEnv = "PORTWHY_E2E_LISTEN"

// hostEnv overrides the loopback address the listener helper binds.
const hostEnv = "PORTWHY_E2E_HOST"

// udpEnv makes the test binary hold the given port over UDP.
const udpEnv = "PORTWHY_E2E_UDP"

var binary string

// TestMain doubles as the listener helper: when listenEnv is set, the test
// binary acts as a TCP listener instead of running tests.
func TestMain(m *testing.M) {
	if port := os.Getenv(unitEnv); port != "" {
		runUnit(port)
		return
	}
	// The worker inherits the master's environment, so it is checked first.
	if os.Getenv(workerEnv) != "" {
		runWorker()
		return
	}
	if os.Getenv(masterEnv) != "" {
		runMaster()
		return
	}
	if port := os.Getenv(udpEnv); port != "" {
		runUDPHolder(port)
		return
	}
	if port := os.Getenv(listenEnv); port != "" {
		runListener(port)
		return
	}
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "portwhy-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer func() { _ = os.RemoveAll(dir) }()

	binary = filepath.Join(dir, "portwhy")
	build := exec.Command("go", "build", "-o", binary, "../cmd/portwhy")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build portwhy:", err)
		return 2
	}
	return m.Run()
}

// runListener listens on the given loopback port (0: chosen by the OS), prints
// the port and blocks until it is killed.
func runListener(port string) {
	host := os.Getenv(hostEnv)
	if host == "" {
		host = "127.0.0.1"
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	for {
		c, err := l.Accept()
		if err != nil {
			os.Exit(2)
		}
		_ = c.Close()
	}
}

func runUDPHolder(port string) {
	c, err := net.ListenPacket("udp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(2)
	}
	fmt.Println(port)
	buf := make([]byte, 1)
	for {
		if _, _, err := c.ReadFrom(buf); err != nil {
			os.Exit(2)
		}
	}
}

// startUDPHolder re-executes the test binary as a UDP holder of port; ok is
// false if the port is already taken over UDP.
func startUDPHolder(t *testing.T, port int) (pid int, ok bool) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), udpEnv+"="+strconv.Itoa(port))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-reaped
	})
	_, err = bufio.NewReader(out).ReadString('\n')
	return cmd.Process.Pid, err == nil
}

// startListener re-executes the test binary as a TCP listener and returns its
// port and PID. The child is always killed on cleanup.
func startListener(t *testing.T) (port int, pid int) {
	t.Helper()
	return startListenerOn(t, 0)
}

// startListenerOn is startListener for a fixed port.
func startListenerOn(t *testing.T, want int) (port int, pid int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), listenEnv+"="+strconv.Itoa(want))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Reap the child as soon as it exits: an unreaped zombie would still
	// look alive to portwhy's post-kill check.
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-reaped
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read listener port: %v", err)
	}
	port, err = strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parse listener port %q: %v", line, err)
	}
	return port, cmd.Process.Pid
}

// freePort returns a port nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// portwhy runs the binary and returns stdout, stderr and the exit code.
func portwhy(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), "PORTWHY_TRACE="+traceFile(t))
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		t.Fatalf("run portwhy: %v", err)
	}
	return o.String(), e.String(), code
}

// traceFiles maps a test name to the file its portwhy runs write their check
// trace to.
var traceFiles sync.Map

// traceFile returns the PORTWHY_TRACE file of t. When t fails, the trace is
// added to the test output: it shows when each port check after a stop ran,
// which way it decided and how it ended, which a flaky --kill run otherwise
// leaves no trace of.
func traceFile(t *testing.T) string {
	t.Helper()
	if path, ok := traceFiles.Load(t.Name()); ok {
		return path.(string)
	}
	path := filepath.Join(t.TempDir(), "portwhy-trace.log")
	traceFiles.Store(t.Name(), path)
	t.Cleanup(func() {
		traceFiles.Delete(t.Name())
		if !t.Failed() {
			return
		}
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			t.Logf("portwhy trace (PORTWHY_TRACE):\n%s", data)
		}
	})
	return path
}

type jsonOutput struct {
	Version int `json:"version"`
	Ports   []struct {
		Port     int `json:"port"`
		Findings []struct {
			PID int `json:"pid"`
		} `json:"findings"`
	} `json:"ports"`
}

func explainJSON(t *testing.T, port int) (jsonOutput, int) {
	t.Helper()
	stdout, stderr, code := portwhy(t, strconv.Itoa(port), "--json")
	var out jsonOutput
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode JSON: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	return out, code
}

func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func canListen(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func TestE2E_ExplainsRealListener(t *testing.T) {
	port, pid := startListener(t)
	out, code := explainJSON(t, port)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if len(out.Ports) != 1 || len(out.Ports[0].Findings) == 0 {
		t.Fatalf("no findings for port %d: %+v", port, out)
	}
	if got := out.Ports[0].Findings[0].PID; got != pid {
		t.Errorf("findings[0].pid = %d, want %d", got, pid)
	}
}

// udpUnused reports whether no socket at all, visible or not, holds port over
// UDP. A bind on a wildcard address conflicts with every other one, but only
// within its address family, so both are tried.
func udpUnused(port int) bool {
	for network, host := range map[string]string{"udp4": "0.0.0.0", "udp6": "::"} {
		c, err := net.ListenPacket(network, net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		_ = c.Close()
	}
	return true
}

func TestE2E_UDPUnusedSeesEveryAddressFamily(t *testing.T) {
	for network, address := range map[string]string{"udp4": "0.0.0.0:0", "udp6": "[::]:0"} {
		c, err := net.ListenPacket(network, address)
		if err != nil {
			t.Fatal(err)
		}
		port := c.LocalAddr().(*net.UDPAddr).Port

		if udpUnused(port) {
			t.Errorf("%s: port %d counts as unused while it is held", network, port)
		}
		_ = c.Close()
	}
}

// logHolders records what holds port, so that a failed kill can be explained.
func logHolders(t *testing.T, port int) {
	t.Helper()
	stdout, stderr, code := portwhy(t, strconv.Itoa(port), "--json")
	lsof, err := exec.Command("lsof", "-nP", "-i", ":"+strconv.Itoa(port)).CombinedOutput()
	t.Logf("port %d, udp unused: %v\nportwhy (exit %d): %s%s\nlsof (%v): %s",
		port, udpUnused(port), code, stdout, stderr, err, lsof)
}

// startSoleListener is startListener for the tests that stop whatever holds the
// port. The system can hand out a number that another program uses, for example
// over UDP, and --kill --yes would stop that program too.
func startSoleListener(t *testing.T) (port int, pid int) {
	t.Helper()
	for range 5 {
		port, pid = startListener(t)
		if udpUnused(port) && stopsOnly(t, port, pid) {
			return port, pid
		}
	}
	t.Fatal("no port that only the test listener holds")
	return 0, 0
}

// stopsOnly reports whether a kill on port would signal pid and nothing else.
func stopsOnly(t *testing.T, port int, pids ...int) bool {
	t.Helper()
	stdout, stderr, _ := portwhy(t, strconv.Itoa(port), "--json")
	var result struct {
		Ports []struct {
			Findings []struct {
				Terminate struct {
					Command string `json:"command"`
				} `json:"terminate"`
			} `json:"findings"`
		} `json:"ports"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse JSON: %v\nstderr: %s", err, stderr)
	}
	found := 0
	for _, p := range result.Ports {
		for _, f := range p.Findings {
			own := slices.ContainsFunc(pids, func(pid int) bool {
				return strings.HasPrefix(f.Terminate.Command, fmt.Sprintf("kill -TERM %d ", pid))
			})
			if !own {
				return false
			}
			found++
		}
	}
	return found == len(pids)
}

// A second holder of the same port number, here over UDP, keeps the port busy
// until it is stopped as well; that is not a failure.
func TestE2E_KillPortHeldByTwoProcesses(t *testing.T) {
	for range 5 {
		port, tcpPID := startListener(t)
		if !udpUnused(port) {
			continue
		}
		udpPID, ok := startUDPHolder(t, port)
		if !ok || !stopsOnly(t, port, tcpPID, udpPID) {
			continue
		}

		stdout, stderr, code := portwhy(t, strconv.Itoa(port), "-k", "-y")
		if code != 0 {
			t.Logf("stdout: %s", stdout)
			logHolders(t, port)
		}

		if code != 0 || strings.Contains(stderr, "still busy") {
			t.Errorf("exit code = %d, want 0 and no failure\nstderr: %s", code, stderr)
		}
		if alive(tcpPID) || alive(udpPID) {
			t.Errorf("a holder survived: tcp %v, udp %v", alive(tcpPID), alive(udpPID))
		}
		return
	}
	t.Fatal("no port that only the two test processes hold")
}

func TestE2E_KillRealListener(t *testing.T) {
	port, _ := startSoleListener(t)
	stdout, stderr, code := portwhy(t, strconv.Itoa(port), "-k", "-y")
	if code != 0 {
		t.Logf("stdout: %s", stdout)
		logHolders(t, port)
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if canListen(port) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("port %d is still busy after kill", port)
}

func TestE2E_FreePortExit1(t *testing.T) {
	_, stderr, code := portwhy(t, strconv.Itoa(freePort(t)))
	// macOS shows a binary started by a Go program only its own sockets, and
	// portwhy then must not call a port free.
	if runtime.GOOS == "darwin" && code == 2 && strings.Contains(stderr, "cannot tell whether") {
		return
	}
	if code != 1 {
		t.Errorf("exit code = %d, want 1\nstderr: %s", code, stderr)
	}
}

func TestE2E_DryRunLeavesProcessAlive(t *testing.T) {
	port, pid := startListener(t)
	_, stderr, code := portwhy(t, strconv.Itoa(port), "-k", "-y", "--dry-run")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}
	if !alive(pid) {
		t.Fatalf("process %d was stopped by --dry-run", pid)
	}
	if canListen(port) {
		t.Errorf("port %d became free during --dry-run", port)
	}
}

var uptimeDetail = regexp.MustCompile("(\"key\": \"Uptime\",\\s*\"value\": )\"[^\"]*\"")

func TestE2E_SameFactsInEveryLocale(t *testing.T) {
	port, _ := startListener(t)
	run := func(t *testing.T, locale string, args ...string) string {
		t.Helper()
		t.Setenv("LC_ALL", locale)
		stdout, stderr, code := portwhy(t, append([]string{strconv.Itoa(port)}, args...)...)
		if code != 0 {
			t.Fatalf("exit code = %d with LC_ALL=%s, want 0\nstderr: %s", code, locale, stderr)
		}
		// The uptime grows between two runs.
		return uptimeDetail.ReplaceAllString(stdout, "${1}")
	}

	for name, args := range map[string][]string{
		"explain": {"--json"},
		"dry run": {"-k", "-y", "--dry-run", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			want := run(t, "en_US.UTF-8", args...)
			for _, locale := range []string{"de_CH.UTF-8", "fr_CH.UTF-8"} {
				if got := run(t, locale, args...); got != want {
					t.Errorf("output with LC_ALL=%s:\n%s\nwant:\n%s", locale, got, want)
				}
			}
		})
	}
}

func TestE2E_JSONHasVersion1(t *testing.T) {
	port, _ := startListener(t)
	out, _ := explainJSON(t, port)
	if out.Version != 1 {
		t.Errorf("version = %d, want 1", out.Version)
	}
}

func TestE2E_CompletionSuggestsBusyPort(t *testing.T) {
	port, _ := startListener(t)
	typed := strconv.Itoa(port)

	stdout, stderr, code := portwhy(t, "__complete", typed)

	if code != 0 || !strings.Contains(stdout, typed+"\t") {
		t.Errorf("exit code = %d, want %s with a process name in %q\nstderr: %s", code, typed, stdout, stderr)
	}
}

func TestE2E_CompletionOffersNoFlagsAfterDoubleDash(t *testing.T) {
	before, _, _ := portwhy(t, "__complete", "")
	after, stderr, code := portwhy(t, "__complete", "--", "")

	if code != 0 || !strings.Contains(before, "--expanded") || strings.Contains(after, "--expanded") {
		t.Errorf("exit code = %d, want flags before \"--\" only\nbefore: %s\nafter: %s\nstderr: %s", code, before, after, stderr)
	}
}

func TestE2E_CompletionScripts(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			stdout, stderr, code := portwhy(t, "completion", shell)
			if code != 0 || stdout == "" {
				t.Fatalf("exit code = %d, stdout empty = %v\nstderr: %s", code, stdout == "", stderr)
			}
		})
	}
}

// PORTWHY_TRACE records the stop and the checks that follow it, so a flaky
// --kill run can be explained afterwards.
func TestE2E_TraceRecordsTheStopAndTheChecks(t *testing.T) {
	port, _ := startSoleListener(t)
	_, stderr, code := portwhy(t, strconv.Itoa(port), "-k", "-y")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}

	data, err := os.ReadFile(traceFile(t))
	if err != nil {
		t.Fatal(err)
	}
	trace := string(data)
	for _, want := range []string{" stop ", fmt.Sprintf("port %d free=true via=", port), "took="} {
		if !strings.Contains(trace, want) {
			t.Errorf("trace lacks %q:\n%s", want, trace)
		}
	}
}
