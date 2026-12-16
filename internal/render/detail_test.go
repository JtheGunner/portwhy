package render

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/JtheGunner/portwhy/internal/advise"
	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/report"
	"github.com/JtheGunner/portwhy/internal/socket"
)

const longCommand = "php-fpm: master process (/opt/homebrew/etc/php/8.4/php-fpm.conf) --nodaemonize --fpm-config /opt/homebrew/etc/php/8.4/php-fpm.conf"

func serviceWorkersReport() report.PortReport {
	title := `Homebrew service "php@8.4"`
	mk := func(pid int, name string) report.Finding {
		return report.Finding{
			Socket:  socket.Socket{Port: 9000, Protocol: socket.TCP, Addr: netip.MustParseAddr("0.0.0.0"), State: socket.Listen, PID: pid},
			Process: &proc.Process{PID: pid, Name: name},
			Explanation: detect.Explanation{
				Source: detect.SourceLaunchd,
				Title:  title,
				Details: []detect.Detail{
					{Key: "Label", Value: "homebrew.mxcl.php@8.4"},
					{Key: "Process", Value: name + " (PID " + strconv.Itoa(pid) + ")"},
					{Key: "Uptime", Value: "3d 0h"},
					{Key: "Since", Value: "2026-11-09 08:30"},
					{Key: "Command", Value: name + ": pool www"},
					{Key: "User", Value: "jeffry"},
					{Key: "Cwd", Value: "/opt/homebrew/var"},
					{Key: "Started by", Value: name + " ← launchd"},
				},
				Terminator: fakeTerminator("brew services stop php@8.4"),
			},
			Advice: []advise.Advice{{Level: advise.Warn, Text: "Reachable from the network (bound to all interfaces)."}},
		}
	}
	return report.PortReport{Port: 9000, Findings: []report.Finding{mk(5312, "php-fpm"), mk(3884, "php-fpm"), mk(5313, "php-fpm")}}
}

func processReport() report.PortReport {
	return report.PortReport{Port: 3000, Findings: []report.Finding{{
		Socket:  socket.Socket{Port: 3000, Protocol: socket.TCP, Addr: netip.MustParseAddr("127.0.0.1"), State: socket.Listen, PID: 3983},
		Process: &proc.Process{PID: 3983, Name: "Antigravity", Started: time.Date(2026, 11, 9, 8, 30, 0, 0, time.UTC)},
		Explanation: detect.Explanation{
			Source: detect.SourceProcess,
			Title:  "Antigravity",
			Details: []detect.Detail{
				{Key: "Command", Value: longCommand},
				{Key: "User", Value: "jeffry"},
				{Key: "Uptime", Value: "6d 1h"},
				{Key: "Since", Value: "2026-11-09 08:30"},
				{Key: "Cwd", Value: "/Users/jeffry/Projects/some/deeply/nested/project/directory"},
				{Key: "Started by", Value: "Antigravity ← launchd"},
			},
			Terminator: fakeTerminator("kill 3983"),
		},
	}}}
}

func TestText_DetailServiceWithWorkersMergesIntoOneBlock(t *testing.T) {
	out := string(renderText(t, Colors{}, serviceWorkersReport()))

	if n := strings.Count(out, ":9000"); n != 1 {
		t.Errorf("header appears %d times, want 1:\n%s", n, out)
	}
	if n := strings.Count(out, "brew services stop php@8.4"); n != 1 {
		t.Errorf("stop line appears %d times, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "php-fpm (PID 3884) +2 more") {
		t.Errorf("want the lowest PID and the worker count:\n%s", out)
	}
	golden(t, "text_detail_service_workers.golden", []byte(out))
}

func TestText_DetailProcessLayout(t *testing.T) {
	golden(t, "text_detail_process.golden", renderText(t, Colors{}, processReport()))
}

func TestText_DetailCommandWrapsAtWidth(t *testing.T) {
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{processReport()}, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	for _, line := range strings.Split(buf.String(), "\n") {
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("line of %d runes exceeds width 80: %q", n, line)
		}
	}
	if flat := strings.Join(strings.Fields(buf.String()), " "); !strings.Contains(flat, longCommand) {
		t.Errorf("a command that fits in three lines must be shown whole:\n%s", buf.String())
	}
	golden(t, "text_detail_wrapped_command.golden", []byte(buf.String()))
}

func TestText_DetailVeryLongCommandEndsInAnEllipsisAfterThreeLines(t *testing.T) {
	r := processReport()
	r.Findings[0].Explanation.Details[0].Value = strings.Repeat("--flag=value ", 30)
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{r}, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if !strings.Contains(out, "…") {
		t.Errorf("an over-long command should end in an ellipsis:\n%s", out)
	}
	if n := strings.Count(out, "--flag=value"); n > 3*4 {
		t.Errorf("command takes more than %d lines:\n%s", maxCommandLines, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("line of %d runes exceeds width 80: %q", n, line)
		}
	}
}

func TestText_DetailWideKeepsFullCommand(t *testing.T) {
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{processReport()}, Options{Width: 80, Wide: true}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(buf.String(), longCommand) {
		t.Errorf("--wide must keep the full command:\n%s", buf.String())
	}
}

func TestText_DetailNoTruncationWithoutWidth(t *testing.T) {
	if out := renderText(t, Colors{}, processReport()); !strings.Contains(string(out), longCommand) {
		t.Errorf("no width means no truncation:\n%s", out)
	}
}

func TestText_DetailNoDuplicateName(t *testing.T) {
	out := string(renderText(t, Colors{}, processReport()))

	header := strings.SplitN(out, "\n", 2)[0]
	if n := strings.Count(header, "Antigravity"); n != 1 {
		t.Errorf("header %q names the process %d times, want 1", header, n)
	}
}

func TestText_DetailTinyWidthDoesNotPanic(t *testing.T) {
	for _, w := range []int{1, 2, 10} {
		var buf strings.Builder
		if err := Text(&buf, []report.PortReport{processReport(), serviceWorkersReport(), hiddenReport()}, Options{Width: w}); err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(buf.String()) {
			t.Errorf("width %d: invalid UTF-8", w)
		}
	}
}

func TestText_DetailDifferentPortsStaySeparate(t *testing.T) {
	a, b := processReport(), processReport()
	b.Port = 3100
	b.Findings[0].Socket.Port = 3100

	out := string(renderText(t, Colors{}, a, b))

	if strings.Count(out, ":3000") != 1 || strings.Count(out, ":3100") != 1 {
		t.Errorf("each requested port keeps its own block:\n%s", out)
	}
}

func launchdJobReport() report.PortReport {
	return report.PortReport{Port: 18789, Findings: []report.Finding{{
		Socket:  socket.Socket{Port: 18789, Protocol: socket.TCP, Addr: netip.MustParseAddr("0.0.0.0"), State: socket.Listen, PID: 3863},
		Process: &proc.Process{PID: 3863, Name: "node"},
		Explanation: detect.Explanation{
			Source:     detect.SourceLaunchd,
			Title:      `launchd job "ai.openclaw.gateway"`,
			Details:    []detect.Detail{{Key: "Domain", Value: "gui/501"}, {Key: "Uptime", Value: "6d 2h"}},
			Hints:      []string{"launchd restarts it after a plain kill if KeepAlive is set; unloading the job keeps it down until the next login"},
			Terminator: fakeTerminator("launchctl bootout gui/501/ai.openclaw.gateway"),
		},
		Advice: []advise.Advice{{Level: advise.Warn, Text: "Reachable from the network (bound to all interfaces)."}},
	}}}
}

func TestText_DetailEveryLineFitsTheWidth(t *testing.T) {
	var buf strings.Builder
	reports := []report.PortReport{launchdJobReport(), processReport(), timeWaitAdviceReport()}
	if err := Text(&buf, reports, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	for _, line := range strings.Split(buf.String(), "\n") {
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("line of %d runes exceeds width 80: %q", n, line)
		}
	}
	golden(t, "text_detail_wrapped.golden", []byte(buf.String()))
}

func TestText_DetailWrappingKeepsTheWholeHint(t *testing.T) {
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{launchdJobReport()}, Options{Width: 60}); err != nil {
		t.Fatal(err)
	}

	flat := strings.Join(strings.Fields(buf.String()), " ")
	if !strings.Contains(flat, "KeepAlive is set; unloading the job keeps it down until the next login") {
		t.Errorf("hint lost in wrapping:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "launchctl bootout gui/501/ai.openclaw.gateway\n") {
		t.Errorf("the stop command must stay on one line:\n%s", buf.String())
	}
}

func TestText_DetailLongHeadlineAndProcessNameFitTheWidth(t *testing.T) {
	long := strings.Repeat("very-long-name-", 8)
	r := serviceWorkersReport()
	for i := range r.Findings {
		r.Findings[i].Explanation.Title = `Docker container "` + long + `" (registry.example.com/team/image:latest)`
		r.Findings[i].Process.Name = long
	}
	var buf strings.Builder

	if err := Text(&buf, []report.PortReport{r, processReport()}, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	for _, line := range strings.Split(buf.String(), "\n") {
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("line of %d runes exceeds width 80: %q", n, line)
		}
	}
}

func overlongCommandReport(command string) report.PortReport {
	r := processReport()
	r.Findings[0].Explanation.Details[0].Value = command
	return r
}

func TestText_DetailOverlongCommandGolden(t *testing.T) {
	r := overlongCommandReport("java -cp " + strings.Repeat("/opt/app/lib/dependency-with-a-long-name.jar:", 12) + " com.example.Main")
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{r}, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	golden(t, "text_detail_overlong_command.golden", []byte(buf.String()))
}

func TestText_DetailTruncatedCommandKeepsMultibyteRunesWhole(t *testing.T) {
	r := overlongCommandReport(strings.Repeat("größe-日本語-", 40))
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{r}, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if !utf8.ValidString(out) {
		t.Errorf("truncation split a UTF-8 character:\n%q", out)
	}
	if !strings.Contains(out, "…") {
		t.Errorf("an over-long command should end in an ellipsis:\n%s", out)
	}
}

func TestJSON_DetailKeepsFullCommand(t *testing.T) {
	command := strings.Repeat("--flag=value ", 60)
	var buf strings.Builder
	if err := JSON(&buf, []report.PortReport{overlongCommandReport(command)}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(buf.String(), command) {
		t.Errorf("JSON must carry the full command:\n%s", buf.String())
	}
}

// hiddenOwnerReport builds a PID 0 report the way the real pipeline does: the
// title comes from the generic detector and the advice from the advise package.
func hiddenOwnerReport(t *testing.T) report.PortReport {
	t.Helper()
	sk := socket.Socket{Port: 8080, Protocol: socket.TCP, Addr: netip.MustParseAddr("::"), State: socket.Listen}
	e, ok := detect.Generic().Detect(context.Background(), sk, nil)
	if !ok || e == nil {
		t.Fatal("generic detector must explain a socket without a visible owner")
	}
	return report.PortReport{
		Port: 8080,
		Findings: []report.Finding{{
			Socket:      sk,
			Explanation: *e,
			Advice:      advise.Advise(advise.Input{GOOS: "linux", Socket: sk, Source: e.Source}),
		}},
	}
}

// The hint must appear once in the headline or rule line of every text mode.
// The advice note under it carries the different sudo hint and stays.
func TestText_HiddenOwnerHintOnceInHeadlineAdviceNoteRemains(t *testing.T) {
	r := hiddenOwnerReport(t)
	modes := []struct {
		name     string
		opts     Options
		ruleWant string
	}{
		{"detail", Options{}, ":8080 · owner not visible"},
		{"overview", Options{Overview: true}, "Owner not visible"},
		{"expanded", Options{Overview: true, Expanded: true}, "Owner not visible · 1 port"},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			var buf strings.Builder
			if err := Text(&buf, []report.PortReport{r}, m.opts); err != nil {
				t.Fatal(err)
			}
			out := buf.String()
			var heads []string
			for _, line := range strings.Split(out, "\n") {
				lower := strings.ToLower(line)
				if strings.Contains(lower, "owner not visible") && !strings.Contains(lower, "for details") {
					heads = append(heads, line)
				}
			}
			if len(heads) != 1 || strings.Count(strings.ToLower(heads[0]), "owner not visible") != 1 {
				t.Fatalf("want exactly one headline with exactly one hint, got %q in:\n%s", heads, out)
			}
			if !strings.Contains(heads[0], m.ruleWant) {
				t.Errorf("headline %q lacks %q", heads[0], m.ruleWant)
			}
			if !strings.Contains(out, "sudo") {
				t.Errorf("advice note about sudo is missing:\n%s", out)
			}
		})
	}
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{r}, Options{}); err != nil {
		t.Fatal(err)
	}
	golden(t, "text_owner_not_visible.golden", []byte(buf.String()))
}

func TestText_DetailShowsTheStartTimeNextToTheUptime(t *testing.T) {
	out := string(renderText(t, Colors{}, processReport()))

	if !strings.Contains(out, "6d 1h (since 2026-11-09 08:30)") || strings.Contains(out, "Since") {
		t.Errorf("want the start time on the uptime line:\n%s", out)
	}
}

func TestText_DetailDockerSeparatesContainerAndHostFacts(t *testing.T) {
	out := string(renderText(t, Colors{}, dockerReport()))

	last := -1
	for _, label := range []string{"Uptime", "Mapping", "Host process", "Host user", "Host started by", "Host command", "Host directory"} {
		i := strings.Index(out, "     "+label+"  ")
		if i <= last {
			t.Fatalf("label %q missing or out of order:\n%s", label, out)
		}
		last = i
	}
}

func TestText_DetailDockerHostCommandWraps(t *testing.T) {
	r := dockerReport()
	r.Findings[0].Explanation.Details = []detect.Detail{{Key: "Host command", Value: longCommand}}
	var buf strings.Builder
	if err := Text(&buf, []report.PortReport{r}, Options{Width: 80}); err != nil {
		t.Fatal(err)
	}

	if flat := strings.Join(strings.Fields(buf.String()), " "); !strings.Contains(flat, longCommand) {
		t.Errorf("the host command must wrap like any command:\n%s", buf.String())
	}
}

// A master and its workers on one socket: the block names the master and
// offers to stop it, whatever the PID order.
func TestDetail_StopTargetsTheTopHolder(t *testing.T) {
	finding := func(pid, ppid int) report.Finding {
		return report.Finding{
			Socket:  socket.Socket{Port: 80, Protocol: socket.TCP, Addr: netip.MustParseAddr("127.0.0.1"), State: socket.Listen, PID: pid},
			Process: &proc.Process{PID: pid, PPID: ppid, Name: "nginx", Ancestors: []proc.Ancestor{{PID: ppid}}},
			Explanation: detect.Explanation{
				Source: detect.SourceProcess, Title: "nginx",
				Terminator: fakeTerminator(fmt.Sprintf("kill -TERM %d (nginx)", pid)),
			},
		}
	}
	var b strings.Builder

	writeDetail(&b, report.PortReport{Port: 80, Findings: []report.Finding{finding(100, 500), finding(500, 1)}}, Options{})

	got := b.String()
	for _, want := range []string{"nginx (PID 500)", "+1 more", "kill -TERM 500"} {
		if !strings.Contains(got, want) {
			t.Errorf("block lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "kill -TERM 100") {
		t.Errorf("block offers to stop a worker:\n%s", got)
	}
}
