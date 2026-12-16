//go:build e2e

package e2e

import (
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"testing"
)

// loopbacks are the two addresses the multi-address tests bind one port on.
var loopbacks = []string{"127.0.0.1", "::1"}

type finding struct {
	Address string `json:"address"`
	PID     int    `json:"pid"`
	Source  string `json:"source"`
	Title   string `json:"title"`
	Details []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"details"`
	Terminate struct {
		Command string `json:"command"`
	} `json:"terminate"`
}

func (f finding) detail(key string) string {
	for _, d := range f.Details {
		if d.Key == key {
			return d.Value
		}
	}
	return ""
}

// parseFindings reads the findings of the one port in portwhy's JSON output.
func parseFindings(t *testing.T, stdout, stderr string) []finding {
	t.Helper()
	var out struct {
		Ports []struct {
			Findings []finding `json:"findings"`
		} `json:"ports"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode JSON: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if len(out.Ports) != 1 {
		t.Fatalf("ports = %d, want 1\nstdout: %s\nstderr: %s", len(out.Ports), stdout, stderr)
	}
	return out.Ports[0].Findings
}

func addresses(findings []finding) []string {
	var out []string
	for _, f := range findings {
		out = append(out, f.Address)
	}
	slices.Sort(out)
	return out
}

func commands(findings []finding) []string {
	var out []string
	for _, f := range findings {
		out = append(out, f.Terminate.Command)
	}
	slices.Sort(out)
	return out
}

// freeLoopbackPort returns a port nothing listens on at either loopback address.
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	for range 20 {
		port := freePort(t)
		if canListenOn(loopbacks[1], port) && udpUnused(port) {
			return port
		}
	}
	t.Fatal("no port that is free on both loopback addresses")
	return 0
}

func canListenOn(host string, port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func TestE2E_KillTwoProcessesOnTwoAddresses(t *testing.T) {
	port := freeLoopbackPort(t)
	var pids []int
	for _, host := range loopbacks {
		t.Setenv(hostEnv, host)
		_, pid := startListenerOn(t, port)
		pids = append(pids, pid)
	}

	stdout, stderr, code := portwhy(t, strconv.Itoa(port), "--json")
	findings := parseFindings(t, stdout, stderr)
	if code != 0 || !slices.Equal(addresses(findings), loopbacks) {
		t.Fatalf("exit code = %d, want 0 and findings on %v\n%s", code, loopbacks, stdout)
	}
	for _, f := range findings {
		if want := pids[slices.Index(loopbacks, f.Address)]; f.PID != want {
			t.Errorf("pid on %s = %d, want %d", f.Address, f.PID, want)
		}
	}
	// Never signal anything but the two listeners of this test.
	if !stopsOnly(t, port, pids...) {
		t.Fatalf("unexpected holders of port %d:\n%s", port, stdout)
	}

	stdout, stderr, code = portwhy(t, strconv.Itoa(port), "-k", "-y")
	if code != 0 {
		t.Logf("stdout: %s", stdout)
		logHolders(t, port)
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}
	for i, pid := range pids {
		if alive(pid) {
			t.Errorf("listener %d on %s survived", pid, loopbacks[i])
		}
	}
}
