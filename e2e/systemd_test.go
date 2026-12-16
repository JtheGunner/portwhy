//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// systemdEnv enables the systemd test, which starts a transient system unit
// with root rights. Only set it on a disposable machine such as a CI runner.
const systemdEnv = "PORTWHY_E2E_SYSTEMD"

// unitEnv makes the test binary act as the main process of the test unit.
const unitEnv = "PORTWHY_E2E_UNIT"

const rootCommandTimeout = time.Minute

// runUnit holds port on the first loopback address itself and starts a child
// that holds it on the second, so the unit has two holders.
func runUnit(port string) {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	child := exec.Command(self)
	child.Env = append(os.Environ(), unitEnv+"=", listenEnv+"="+port, hostEnv+"="+loopbacks[1])
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	runListener(port)
}

// asRoot runs a command as root, without ever asking for a password.
func asRoot(args ...string) (stdout, stderr string, err error) {
	if os.Getuid() != 0 {
		args = append([]string{"sudo", "-n"}, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), rootCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return o.String(), e.String(), err
}

// requireSystemd skips the test unless it is enabled. Once enabled, a missing
// prerequisite is a failure, so that CI notices when the test cannot run.
func requireSystemd(t *testing.T) {
	t.Helper()
	if os.Getenv(systemdEnv) != "1" {
		t.Skipf("set %s=1 on a disposable Linux machine to run this test", systemdEnv)
	}
	if runtime.GOOS != "linux" {
		t.Fatalf("%s is set, but this is %s", systemdEnv, runtime.GOOS)
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		t.Fatalf("systemd is not running: %v", err)
	}
	if _, stderr, err := asRoot("true"); err != nil {
		t.Fatalf("no passwordless root: %v: %s", err, stderr)
	}
}

// startUnit runs the test binary as a transient service holding port. The unit
// is stopped and forgotten on cleanup.
func startUnit(t *testing.T, port int) (unit string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	unit = fmt.Sprintf("portwhy-e2e-%d.service", os.Getpid())
	t.Cleanup(func() {
		if t.Failed() {
			log, _, err := asRoot("journalctl", "--no-pager", "-u", unit)
			t.Logf("journal of %s (read error: %v):\n%s", unit, err, log)
		}
		// Both fail when the unit is already gone, which is the normal case.
		_, _, _ = asRoot("systemctl", "stop", unit)
		_, _, _ = asRoot("systemctl", "reset-failed", unit)
	})
	_, stderr, err := asRoot("systemd-run", "--unit="+unit, "--collect", "--property=Restart=always",
		"--setenv="+unitEnv+"="+strconv.Itoa(port), self)
	if err != nil {
		t.Fatalf("start unit: %v: %s", err, stderr)
	}
	return unit
}

// portwhyAsRoot is portwhy run as root, which a system unit needs: only then
// are its processes visible and may it be stopped.
func portwhyAsRoot(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	stdout, stderr, err := asRoot(append([]string{binary}, args...)...)
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		code = exit.ExitCode()
	default:
		t.Fatalf("run portwhy as root: %v", err)
	}
	return stdout, stderr, code
}

// explainUnit waits until portwhy sees both holders of the unit.
func explainUnit(t *testing.T, port int) []finding {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		stdout, stderr, code := portwhyAsRoot(t, strconv.Itoa(port), "--json")
		findings := parseFindings(t, stdout, stderr)
		if code == 0 && slices.Equal(addresses(findings), loopbacks) {
			return findings
		}
		if time.Now().After(deadline) {
			t.Fatalf("exit code = %d, want 0 and findings on %v\nstdout: %s\nstderr: %s", code, loopbacks, stdout, stderr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// The main process and its child hold the port on different addresses; both are
// attributed to the unit, which one "systemctl stop" ends.
func TestE2E_SystemdUnit(t *testing.T) {
	requireSystemd(t)
	port := freeLoopbackPort(t)
	unit := startUnit(t, port)

	byAddress := make(map[string]finding)
	for _, f := range explainUnit(t, port) {
		byAddress[f.Address] = f
		if f.Source != "systemd" || f.Title != fmt.Sprintf("systemd service %q", unit) {
			t.Errorf("on %s: source %q, title %q, want unit %s", f.Address, f.Source, f.Title, unit)
		}
		if got := f.detail("Restart"); got != "always" {
			t.Errorf("on %s: Restart = %q, want always", f.Address, got)
		}
		// Never stop anything but the unit of this test.
		if f.Terminate.Command != "systemctl stop "+unit {
			t.Fatalf("command = %q, want systemctl stop %s", f.Terminate.Command, unit)
		}
	}
	main, child := byAddress[loopbacks[0]], byAddress[loopbacks[1]]
	if got, want := main.detail("Role"), "main process of the unit"; got != want {
		t.Errorf("role of the main process = %q, want %q", got, want)
	}
	if got, want := child.detail("Role"), fmt.Sprintf("child process of the unit (main PID %d)", main.PID); got != want {
		t.Errorf("role of the child = %q, want %q", got, want)
	}

	stdout, stderr, code := portwhyAsRoot(t, strconv.Itoa(port), "-k", "-y")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if _, _, err := asRoot("systemctl", "is-active", "--quiet", unit); err == nil {
		t.Errorf("unit %s is still active", unit)
	}
	for _, host := range loopbacks {
		if !canListenOn(host, port) {
			t.Errorf("port %d is still busy on %s", port, host)
		}
	}
}
