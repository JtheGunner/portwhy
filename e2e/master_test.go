//go:build e2e

package e2e

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// masterEnv makes the test binary a master that shares its listener with a
// worker process; workerEnv makes it that worker.
const (
	masterEnv = "PORTWHY_E2E_MASTER"
	workerEnv = "PORTWHY_E2E_WORKER"
)

// runMaster listens on a loopback port, hands the listener to a worker, prints
// the port and the worker's PID and blocks until it is killed. Like nginx, both
// hold the same socket; unlike nginx, the worker outlives its master.
func runMaster() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	f, err := l.(*net.TCPListener).File()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	worker := exec.Command(os.Args[0])
	worker.Env = append(os.Environ(), workerEnv+"=1")
	worker.Stdin = os.Stdin
	worker.ExtraFiles = []*os.File{f}
	if err := worker.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println(l.Addr().(*net.TCPAddr).Port, worker.Process.Pid)
	_ = worker.Wait()
}

// runWorker keeps the inherited listener open until it is killed or the test
// closes its stdin, so that it never outlives the test.
func runWorker() {
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startMaster re-executes the test binary as a master with one worker.
func startMaster(t *testing.T) (port, masterPID, workerPID int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), masterEnv+"=1")
	// The read end goes to the master and on to the worker. The worker ends
	// when the write end is closed, at cleanup or with the test process.
	stdin, stop, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = stdin
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	line, readErr := bufio.NewReader(out).ReadString('\n')
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		_ = stop.Close()
		_ = cmd.Process.Kill()
		<-reaped
	})
	if readErr != nil {
		t.Fatalf("read master output: %v", readErr)
	}
	if _, err := fmt.Sscan(line, &port, &workerPID); err != nil {
		t.Fatalf("parse master output %q: %v", line, err)
	}
	return port, cmd.Process.Pid, workerPID
}

// A master and its worker share one socket: both are reported, the master is
// stopped first and the port ends up free.
func TestE2E_KillMasterAndWorkerOnOneSocket(t *testing.T) {
	for range 5 {
		port, masterPID, workerPID := startMaster(t)
		if !udpUnused(port) || !stopsOnly(t, port, masterPID, workerPID) {
			continue
		}

		_, plan, _ := portwhy(t, strconv.Itoa(port), "-k", "--dry-run")
		master := strings.Index(plan, fmt.Sprintf("kill -TERM %d ", masterPID))
		worker := strings.Index(plan, fmt.Sprintf("kill -TERM %d ", workerPID))
		if master < 0 || worker < master {
			t.Errorf("want the master %d listed before the worker %d:\n%s", masterPID, workerPID, plan)
		}

		stdout, stderr, code := portwhy(t, strconv.Itoa(port), "-k", "-y")
		if code != 0 {
			t.Logf("stdout: %s", stdout)
			logHolders(t, port)
			t.Errorf("exit code = %d, want 0\nstderr: %s", code, stderr)
		}
		if !canListen(port) {
			t.Errorf("port %d is still busy after kill", port)
		}
		return
	}
	t.Fatal("no port that only the two test processes hold")
}
