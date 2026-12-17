package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// portDetector explains each socket by its port: the source and optional
// terminator are looked up per port, so one test can mix several sources.
type portDetector struct {
	sources     map[uint16]detect.Source
	terminators map[uint16]kill.Terminator
}

func (p portDetector) Detect(_ context.Context, s socket.Socket, _ *proc.Process) (*detect.Explanation, bool) {
	return &detect.Explanation{
		Source:     p.sources[s.Port],
		Title:      string(p.sources[s.Port]) + " owner",
		Terminator: p.terminators[s.Port],
	}, true
}

// mixedDeps listens on 3000 (process), 5432 (docker) and 8080 (docker).
func mixedDeps() (Deps, *bytes.Buffer, *bytes.Buffer) {
	d, stdout, stderr := testDeps(fakeSockets{sockets: []socket.Socket{
		listener(3000, 42), listener(5432, 43), listener(8080, 44),
	}})
	d.Detector = portDetector{sources: map[uint16]detect.Source{
		3000: detect.SourceProcess,
		5432: detect.SourceDocker,
		8080: detect.SourceDocker,
	}}
	return d, stdout, stderr
}

func TestRun_SourceFilterKeepsOnlyMatchingPorts(t *testing.T) {
	d, stdout, _ := mixedDeps()

	got := Run(context.Background(), d, nil, Flags{Source: []string{"docker"}})

	if got != 0 {
		t.Errorf("exit = %d, want 0", got)
	}
	out := stdout.String()
	if !strings.Contains(out, "5432") || !strings.Contains(out, "8080") {
		t.Errorf("stdout = %q, want both docker ports", out)
	}
	if strings.Contains(out, "3000") {
		t.Errorf("stdout = %q, want the process port filtered out", out)
	}
}

func TestRun_SourceFilterIsCaseInsensitive(t *testing.T) {
	d, stdout, _ := mixedDeps()

	got := Run(context.Background(), d, nil, Flags{Source: []string{"Docker"}})

	if got != 0 || !strings.Contains(stdout.String(), "5432") {
		t.Errorf("exit = %d, stdout = %q, want docker ports", got, stdout.String())
	}
}

func TestRun_SourceFilterAppliesToJSON(t *testing.T) {
	d, stdout, _ := mixedDeps()

	got := Run(context.Background(), d, nil, Flags{JSON: true, Source: []string{"process"}})

	if got != 0 {
		t.Errorf("exit = %d, want 0", got)
	}
	out := stdout.String()
	if !strings.Contains(out, `"port": 3000`) || strings.Contains(out, `"port": 5432`) {
		t.Errorf("stdout = %q, want only port 3000", out)
	}
	if !strings.Contains(out, `"version": 1`) {
		t.Errorf("stdout = %q, want schema version 1 unchanged", out)
	}
}

func TestRun_KnownSourceWithoutMatchExit1(t *testing.T) {
	d, stdout, _ := mixedDeps()

	got := Run(context.Background(), d, nil, Flags{Source: []string{"launchd"}})

	if got != 1 {
		t.Errorf("exit = %d, want 1", got)
	}
	if want := "No busy ports from launchd.\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRun_MultipleMissingSourcesAreNamed(t *testing.T) {
	d, stdout, _ := mixedDeps()

	got := Run(context.Background(), d, nil, Flags{Source: []string{"launchd", "systemd"}})

	if got != 1 {
		t.Errorf("exit = %d, want 1", got)
	}
	if want := "No busy ports from launchd, systemd.\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRun_UnknownSourceExit2ListsAvailable(t *testing.T) {
	d, stdout, stderr := mixedDeps()

	got := Run(context.Background(), d, nil, Flags{Source: []string{"foo"}})

	if got != 2 {
		t.Errorf("exit = %d, want 2", got)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
	for _, want := range []string{`unknown source "foo"`, "available now: docker, process"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
		}
	}
}

func TestRun_UnknownSourceWithNothingListeningSaysNone(t *testing.T) {
	d, _, stderr := testDeps(fakeSockets{})

	got := Run(context.Background(), d, nil, Flags{Source: []string{"foo"}})

	if got != 2 {
		t.Errorf("exit = %d, want 2", got)
	}
	if !strings.Contains(stderr.String(), "available now: none") {
		t.Errorf("stderr = %q, want %q", stderr.String(), "available now: none")
	}
}

func TestRun_ExplicitPortNotMatchingFilterIsNotReportedFree(t *testing.T) {
	// Port 3000 is busy, just not by docker. Showing ":3000 free" would be a lie,
	// and so would exit 1, which means that the requested ports are free.
	d, stdout, stderr := mixedDeps()

	got := Run(context.Background(), d, []string{"3000"}, Flags{Source: []string{"docker"}})

	if got != 0 {
		t.Errorf("exit = %d, want 0", got)
	}
	if want := ":3000 is busy, but not held by docker.\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

func TestRun_SourceFilterExitAndMessageFollowOccupancy(t *testing.T) {
	const hiddenRange = "No busy ports from launchd; busy ports held by other sources are hidden.\n"
	tests := []struct {
		name    string
		args    []string
		sources []string
		exit    int
		stdout  string
	}{
		{
			name: "free named port stays exit 1 and is not shown as free",
			args: []string{"9999"}, sources: []string{"docker"},
			exit: 1, stdout: "No busy ports from docker.\n",
		},
		{
			name: "every given source is named",
			args: []string{"3000"}, sources: []string{"launchd", "systemd"},
			exit: 0, stdout: ":3000 is busy, but not held by launchd, systemd.\n",
		},
		{
			name: "one line per hidden named port",
			args: []string{"5432", "3000", "9999"}, sources: []string{"launchd"},
			exit: 0, stdout: ":3000 is busy, but not held by launchd.\n:5432 is busy, but not held by launchd.\n",
		},
		{
			name: "range with only hidden busy ports",
			args: []string{"3000-9000"}, sources: []string{"launchd"},
			exit: 0, stdout: hiddenRange,
		},
		{
			name: "range next to a free named port",
			args: []string{"9999", "3000-3010"}, sources: []string{"launchd"},
			exit: 0, stdout: hiddenRange,
		},
		{
			name: "range summary follows the named port note",
			args: []string{"3000", "5000-9000"}, sources: []string{"launchd"},
			exit: 0, stdout: ":3000 is busy, but not held by launchd.\n" + hiddenRange,
		},
		{
			name: "no range summary when every hidden port has its own note",
			args: []string{"3000", "2999-3001"}, sources: []string{"launchd"},
			exit: 0, stdout: ":3000 is busy, but not held by launchd.\n",
		},
		{
			name: "free range",
			args: []string{"9000-9010"}, sources: []string{"launchd"},
			exit: 1, stdout: "No busy ports from launchd.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, stdout, stderr := mixedDeps()

			got := Run(context.Background(), d, tt.args, Flags{Source: tt.sources})

			if got != tt.exit {
				t.Errorf("exit = %d, want %d", got, tt.exit)
			}
			if stdout.String() != tt.stdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.stdout)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestRun_HiddenNamedPortIsNotedAfterTheShownPorts(t *testing.T) {
	d, stdout, _ := mixedDeps()

	got := Run(context.Background(), d, []string{"3000", "5432"}, Flags{Source: []string{"docker"}})

	if got != 0 {
		t.Errorf("exit = %d, want 0", got)
	}
	out := stdout.String()
	if !strings.Contains(out, "5432") || !strings.HasSuffix(out, ":3000 is busy, but not held by docker.\n") {
		t.Errorf("stdout = %q, want port 5432 followed by the note for 3000", out)
	}
}

func TestRun_RangeWithFindingsDoesNotNoteHiddenPorts(t *testing.T) {
	d, stdout, stderr := mixedDeps()

	got := Run(context.Background(), d, []string{"3000-9000"}, Flags{Source: []string{"docker"}})

	if got != 0 {
		t.Errorf("exit = %d, want 0", got)
	}
	for _, out := range []string{stdout.String(), stderr.String()} {
		if strings.Contains(out, "hidden") || strings.Contains(out, "not held by") {
			t.Errorf("output = %q, want no note next to findings", out)
		}
	}
}

func TestRun_HiddenPortNoteGoesToStderrForMachineOutput(t *testing.T) {
	const note = ":3000 is busy, but not held by docker.\n"
	tests := []struct {
		name   string
		flags  Flags
		stdout string
	}{
		{name: "json", flags: Flags{JSON: true}, stdout: "{\n  \"version\": 1,\n  \"ports\": []\n}\n"},
		{name: "plain", flags: Flags{Plain: true}, stdout: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, stdout, stderr := mixedDeps()
			tt.flags.Source = []string{"docker"}

			got := Run(context.Background(), d, []string{"3000"}, tt.flags)

			if got != 0 {
				t.Errorf("exit = %d, want 0", got)
			}
			if stdout.String() != tt.stdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.stdout)
			}
			if stderr.String() != note {
				t.Errorf("stderr = %q, want %q", stderr.String(), note)
			}
		})
	}
}

func TestRun_KillLeavesPortsOfOtherSourcesAlone(t *testing.T) {
	term := &fakeTerminator{describe: "kill -TERM 42"}
	d, stdout, _ := mixedDeps()
	d.Detector = portDetector{
		sources:     map[uint16]detect.Source{3000: detect.SourceProcess},
		terminators: map[uint16]kill.Terminator{3000: term},
	}

	got := Run(context.Background(), d, []string{"3000"}, Flags{Kill: true, Yes: true, Source: []string{"docker"}})

	if got != 0 {
		t.Errorf("exit = %d, want 0", got)
	}
	if term.calls != 0 {
		t.Errorf("terminator calls = %d, want 0", term.calls)
	}
	if want := ":3000 is busy, but not held by docker.\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRun_KillFailureWinsOverHiddenPort(t *testing.T) {
	// 5432 has no terminator, so stopping it fails; 3000 is hidden by the filter.
	d, _, _ := mixedDeps()

	got := Run(context.Background(), d, []string{"3000", "5432"}, Flags{Kill: true, Yes: true, Source: []string{"docker"}})

	if got != 3 {
		t.Errorf("exit = %d, want 3", got)
	}
}

func TestRun_ListModeHintNamesTheSources(t *testing.T) {
	d, stdout, _ := mixedDeps()

	Run(context.Background(), d, nil, Flags{})

	want := "Filter: --source docker|process\n"
	if !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout.String(), want)
	}
}

func TestRun_HintListsAllSourcesEvenWhenFiltered(t *testing.T) {
	d, stdout, _ := mixedDeps()

	Run(context.Background(), d, nil, Flags{Source: []string{"docker"}})

	want := "Filter: --source docker|process\n"
	if !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("stdout = %q, want the unfiltered hint %q", stdout.String(), want)
	}
}

func TestRun_NoFilterHintWithPortArguments(t *testing.T) {
	d, stdout, _ := mixedDeps()

	Run(context.Background(), d, []string{"3000-9000"}, Flags{})

	if strings.Contains(stdout.String(), "--source") {
		t.Errorf("stdout = %q, want no filter hint outside the all-ports list", stdout.String())
	}
}

func TestRun_NoFilterHintInJSON(t *testing.T) {
	d, stdout, _ := mixedDeps()

	Run(context.Background(), d, nil, Flags{JSON: true})

	if strings.Contains(stdout.String(), "--source") {
		t.Errorf("stdout = %q, want JSON without the text hint", stdout.String())
	}
}

func TestRun_NoHintWhenNothingIsBusy(t *testing.T) {
	d, stdout, _ := testDeps(fakeSockets{})

	Run(context.Background(), d, nil, Flags{})

	if want := "No busy ports.\n"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRun_KillOnlyStopsFilteredPorts(t *testing.T) {
	dockerTerm := &fakeTerminator{describe: "docker stop db"}
	processTerm := &fakeTerminator{describe: "kill -TERM 42"}
	d, _, _ := mixedDeps()
	d.Detector = portDetector{
		sources: map[uint16]detect.Source{
			3000: detect.SourceProcess, 5432: detect.SourceDocker, 8080: detect.SourceDocker,
		},
		terminators: map[uint16]kill.Terminator{3000: processTerm, 5432: dockerTerm, 8080: dockerTerm},
	}

	Run(context.Background(), d, nil, Flags{Kill: true, Yes: true, Source: []string{"docker"}})

	if processTerm.calls != 0 {
		t.Errorf("process terminator calls = %d, want 0: --source must limit --kill", processTerm.calls)
	}
	if dockerTerm.calls == 0 {
		t.Errorf("docker terminator calls = 0, want the docker ports stopped")
	}
}

func TestRun_SourcePodmanIsSeparateFromDocker(t *testing.T) {
	tests := []struct {
		source string
		want   string
		absent string
	}{
		{"podman", "8080", "5432"},
		{"docker", "5432", "8080"},
	}
	for _, tt := range tests {
		t.Run(tt.source, func(t *testing.T) {
			d, stdout, _ := mixedDeps()
			d.Detector = portDetector{sources: map[uint16]detect.Source{
				3000: detect.SourceProcess,
				5432: detect.SourceDocker,
				8080: detect.SourcePodman,
			}}

			got := Run(context.Background(), d, nil, Flags{Source: []string{tt.source}, Plain: true})

			out := stdout.String()
			if got != exitBusy || !strings.HasPrefix(out, tt.want) || strings.Contains(out, tt.absent) {
				t.Errorf("exit = %d, stdout = %q, want %s without %s", got, out, tt.want, tt.absent)
			}
		})
	}
}

func TestRootCmd_SourceFlagAcceptsCommaSeparatedAndRepeated(t *testing.T) {
	for _, args := range [][]string{
		{"--source", "docker,process"},
		{"--source", "docker", "--source", "process"},
	} {
		d, stdout, _ := mixedDeps()
		cmd, exit := newRootCmd(d)
		cmd.SetArgs(args)

		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatal(err)
		}

		out := stdout.String()
		if *exit != 0 || !strings.Contains(out, "3000") || !strings.Contains(out, "5432") {
			t.Errorf("args %v: exit = %d, stdout = %q, want docker and process ports", args, *exit, out)
		}
	}
}
