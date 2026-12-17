//go:build darwin

package report

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/execx"
	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// firstFakePID is above the highest PID macOS hands out.
const firstFakePID = 500000

// psFake answers the bulk queries for n processes started by launchd.
func psFake(n int) (*execx.Fake, []socket.Socket) {
	var all, comm strings.Builder
	pids := make([]string, n)
	sockets := make([]socket.Socket, n)
	all.WriteString("1 0 root Thu Nov 12 02:36:39 2026 /sbin/launchd\n")
	comm.WriteString("1 /sbin/launchd\n")
	for i := range n {
		pid := firstFakePID + i
		fmt.Fprintf(&all, "%d 1 dev Thu Nov 12 02:36:39 2026 /bin/server\n", pid)
		fmt.Fprintf(&comm, "%d /bin/server\n", pid)
		pids[i] = fmt.Sprint(pid)
		sockets[i] = sock(uint16(3000+i), socket.Listen, "127.0.0.1", pid)
	}
	return &execx.Fake{Responses: map[string][]byte{
		"ps -axww -o pid=,ppid=,user=,lstart=,command=":                []byte(all.String()),
		"ps -axww -o pid=,comm=":                                       []byte(comm.String()),
		"lsof -b -w -a -d cwd -p " + strings.Join(pids, ",") + " -Fpn": nil,
	}}, sockets
}

func TestExplain_ExternalCallsDoNotDependOnSocketCount(t *testing.T) {
	calls := func(n int) []string {
		t.Helper()
		fake, sockets := psFake(n)
		reports, err := Service{Sockets: fakeCollector{sockets: sockets}, Procs: proc.NewDarwinReader(fake)}.
			Explain(context.Background(), nil)
		if err != nil {
			t.Fatalf("Explain: %v", err)
		}
		if len(reports) != n || reports[n-1].Findings[0].Process == nil {
			t.Fatalf("reports = %d, want %d with processes", len(reports), n)
		}
		return fake.Calls()
	}

	one, many := calls(1), calls(180)

	if len(one) != 3 || len(many) != len(one) {
		t.Errorf("calls for 1 socket = %d, for 180 = %d, want 3 each", len(one), len(many))
	}
}

func TestExplain_TerminatorRereadsTheProcessBeforeSignalling(t *testing.T) {
	fake, sockets := psFake(1)
	procs := proc.NewDarwinReader(fake)
	// The PID now belongs to a process that started later.
	single := fmt.Sprintf("ps -o pid=,ppid=,user=,lstart=,command= -p %d", firstFakePID)
	fake.Responses[single] = []byte(fmt.Sprintf("%d 1 dev Fri Nov 13 02:36:39 2026 /bin/other\n", firstFakePID))
	fake.Responses[fmt.Sprintf("lsof -b -w -a -p %d -d cwd -Fn", firstFakePID)] = nil
	fake.Responses["ps -o pid=,ppid=,user=,lstart=,command= -p 1"] = []byte("1 0 root Thu Nov 12 02:36:39 2026 /sbin/launchd\n")

	reports, err := Service{
		Sockets:  fakeCollector{sockets: sockets},
		Procs:    procs,
		Detector: detect.NewGeneric(procs, 1),
	}.Explain(context.Background(), nil)
	if err != nil {
		t.Fatalf("Explain: %v", err)
	}
	before := len(fake.Calls())

	// Without Yes and a terminal nothing can be signalled, even if the check
	// passed.
	err = kill.Run(context.Background(), reports[0].Findings[0].Explanation.Terminator, 3000, kill.Options{}, nil)

	if !errors.Is(err, kill.ErrStale) {
		t.Errorf("error = %v, want ErrStale", err)
	}
	if !slices.Contains(fake.Calls()[before:], single) {
		t.Errorf("calls = %q, want a fresh %q", fake.Calls()[before:], single)
	}
}
