package render

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/report"
	"github.com/JtheGunner/portwhy/internal/socket"
)

func familyFinding(pid, ppid int, name, title string) report.Finding {
	return report.Finding{
		Socket:  socket.Socket{Port: 8000, Protocol: socket.TCP, Addr: netip.MustParseAddr("127.0.0.1"), State: socket.Listen, PID: pid},
		Process: &proc.Process{PID: pid, PPID: ppid, Name: name, Ancestors: []proc.Ancestor{{PID: ppid}}},
		Explanation: detect.Explanation{
			Source: detect.SourceProcess, Title: title,
			Terminator: fakeTerminator("kill -TERM " + name),
		},
	}
}

// A master and a worker with another name get a block each; only the master's
// block offers a stop, and it comes first.
func TestDetail_MasterWithDifferentlyNamedWorker(t *testing.T) {
	var b strings.Builder

	writeDetail(&b, report.PortReport{Port: 8000, Findings: []report.Finding{
		familyFinding(100, 500, "python3", "python3"),
		familyFinding(500, 1, "uvicorn", "uvicorn"),
	}}, Options{})

	got := b.String()
	master, worker := strings.Index(got, "uvicorn (PID 500)"), strings.Index(got, "python3 (PID 100)")
	if master < 0 || worker < master {
		t.Errorf("want the master block first:\n%s", got)
	}
	if !strings.Contains(got, "kill -TERM uvicorn") || strings.Contains(got, "kill -TERM python3") {
		t.Errorf("want only the stop command of the master:\n%s", got)
	}
}

func TestDetail_BlockedFindingOffersNoStop(t *testing.T) {
	f := familyFinding(700, 1, "sshd", "sshd")
	f.Blocked = "held by a service manager"
	var b strings.Builder

	writeDetail(&b, report.PortReport{Port: 8000, Findings: []report.Finding{f}}, Options{})

	if got := b.String(); strings.Contains(got, "Stop") {
		t.Errorf("block offers a stop:\n%s", got)
	}
}

func TestText_ListViewsNameTheTopHolder(t *testing.T) {
	reports := reportOf(
		familyFinding(100, 500, "nginx-worker", "web"),
		familyFinding(500, 1, "nginx-master", "web"),
	)
	for name, opts := range map[string]Options{"overview": {Overview: true}, "expanded": {Overview: true, Expanded: true}} {
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			if err := Text(&b, reports, opts); err != nil {
				t.Fatal(err)
			}

			if got := b.String(); !strings.Contains(got, "PID 500 +1 more") {
				t.Errorf("want the master named:\n%s", got)
			}
		})
	}
}
