package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/socket"
)

// noFileCompDirective is cobra's ShellCompDirectiveNoFileComp as printed by the
// hidden __complete command.
const noFileCompDirective = ":4"

// complete runs the hidden __complete command and returns the suggested
// candidates plus the trailing directive line.
func complete(t *testing.T, args ...string) (candidates []string, directive string) {
	t.Helper()
	d, _, _ := testDeps(fakeSockets{})
	return completeWith(t, d, args...)
}

// completeWith is complete with the given dependencies.
func completeWith(t *testing.T, d Deps, args ...string) (candidates []string, directive string) {
	t.Helper()
	var out bytes.Buffer
	d.CommandLine = append([]string{"__complete"}, args...)
	cmd, _ := newRootCmd(d)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(append([]string{"__complete"}, args...))

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() returned error: %v", err)
	}

	var lines []string
	for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
		// Skip cobra's "Completion ended with directive: ..." debug line.
		if strings.HasPrefix(line, "Completion ended") {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		t.Fatalf("no output from __complete %q", args)
	}
	return lines[:len(lines)-1], lines[len(lines)-1]
}

func TestCompletion_SourceSuggestsAllKnownSources(t *testing.T) {
	got, directive := complete(t, "--source", "")

	want := []string{"docker", "launchd", "podman", "process", "systemd"}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("candidates = %v, want %v", got, want)
	}
	if directive != noFileCompDirective {
		t.Errorf("directive = %q, want %q", directive, noFileCompDirective)
	}
}

func TestCompletion_SourceFiltersByPrefix(t *testing.T) {
	got, _ := complete(t, "--source", "d")

	if want := []string{"docker"}; !slices.Equal(got, want) {
		t.Errorf("candidates = %v, want %v", got, want)
	}
}

func TestCompletion_SourceCompletesAfterComma(t *testing.T) {
	got, _ := complete(t, "--source", "docker,s")

	if want := []string{"docker,systemd"}; !slices.Equal(got, want) {
		t.Errorf("candidates = %v, want %v", got, want)
	}
}

func TestCompletion_SourceSkipsAlreadyChosenValues(t *testing.T) {
	got, _ := complete(t, "--source", "docker,")

	if slices.Contains(got, "docker,docker") {
		t.Errorf("candidates %v repeat an already chosen source", got)
	}
	if want := 4; len(got) != want {
		t.Errorf("got %d candidates %v, want %d", len(got), got, want)
	}
}

func TestCompletion_SourceUnknownPrefixSuggestsNothing(t *testing.T) {
	got, directive := complete(t, "--source", "x")

	if len(got) != 0 {
		t.Errorf("candidates = %v, want none", got)
	}
	if directive != noFileCompDirective {
		t.Errorf("directive = %q, want %q", directive, noFileCompDirective)
	}
}

func TestCompletion_ScriptIsGeneratedForEachShell(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			var out bytes.Buffer
			cmd := NewRootCmd()
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"completion", shell})

			if err := cmd.Execute(); err != nil {
				t.Fatalf("Execute() returned error: %v", err)
			}
			if !strings.Contains(out.String(), "portwhy") {
				t.Errorf("%s script does not mention portwhy: %.80q", shell, out.String())
			}
		})
	}
}

// portDirective is NoFileComp plus KeepOrder.
const portDirective = ":36"

type fakeNames map[int]string

func (f fakeNames) Names(_ context.Context, pids []int) map[int]string { return f }

func completionDeps(c fakeSockets) Deps {
	d, _, _ := testDeps(c)
	d.Names = fakeNames{42: "node", 7: "nginx", 9: "mdns\tresponder"}
	return d
}

// ports returns the port candidates, leaving the flag candidates out.
func ports(candidates []string) []string {
	var out []string
	for _, c := range candidates {
		if !strings.HasPrefix(c, "-") {
			out = append(out, c)
		}
	}
	return out
}

// flagNames returns the flag candidates without their descriptions.
func flagNames(candidates []string) []string {
	var out []string
	for _, c := range candidates {
		if strings.HasPrefix(c, "-") {
			name, _, _ := strings.Cut(c, "\t")
			out = append(out, name)
		}
	}
	return out
}

func mixedSockets() fakeSockets {
	udp := listener(5353, 9)
	udp.Protocol = socket.UDP
	waiting := listener(4000, 0)
	waiting.State = socket.TimeWait
	return fakeSockets{sockets: []socket.Socket{
		listener(40000, 42), listener(8080, 7), udp, waiting,
		listener(3000, 42), listener(3000, 42), listener(22, 0),
		listener(32767, 7), listener(32768, 7),
	}}
}

// Descriptions carry the port so that they stay unique: zsh merges candidates
// with equal descriptions into one wide row, which pushes all other
// descriptions far to the right.
func TestCompletion_EmptyWordSuggestsLowTCPPortsThenFlags(t *testing.T) {
	got, directive := completeWith(t, completionDeps(mixedSockets()), "")

	want := []string{"22", "3000\tnode (:3000)", "8080\tnginx (:8080)", "32767\tnginx (:32767)"}
	if !slices.Equal(ports(got), want) {
		t.Errorf("ports = %q, want %q", ports(got), want)
	}
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("candidates = %q, want the ports first", got)
	}
	for _, name := range []string{"--expanded", "--kill", "--source", "--help"} {
		if !slices.Contains(flagNames(got), name) {
			t.Errorf("flags = %v, want %s", flagNames(got), name)
		}
	}
	if directive != portDirective {
		t.Errorf("directive = %q, want %q", directive, portDirective)
	}
}

func TestCompletion_TypedDigitsSuggestEveryMatchingPort(t *testing.T) {
	for prefix, want := range map[string][]string{
		"4":   {"40000\tnode (:40000)"},
		"5":   {"5353\tmdns?responder (:5353)"},
		"327": {"32767\tnginx (:32767)", "32768\tnginx (:32768)"},
		"9":   nil,
	} {
		got, _ := completeWith(t, completionDeps(mixedSockets()), prefix)

		if !slices.Equal(got, want) {
			t.Errorf("complete(%q) = %q, want %q", prefix, got, want)
		}
	}
}

func TestCompletion_SkipsPortsAndFlagsAlreadyGiven(t *testing.T) {
	got, _ := completeWith(t, completionDeps(mixedSockets()), "--kill", "--source", "docker", "3000", "8000-9000", "")

	if want := []string{"22", "32767\tnginx (:32767)"}; !slices.Equal(ports(got), want) {
		t.Errorf("ports = %q, want %q", ports(got), want)
	}
	flags := flagNames(got)
	if slices.Contains(flags, "--kill") {
		t.Errorf("flags = %v, want --kill left out", flags)
	}
	if !slices.Contains(flags, "--source") {
		t.Errorf("flags = %v, want the repeatable --source kept", flags)
	}
}

func TestCompletion_FailedPortQueryStillSuggestsFlags(t *testing.T) {
	d := completionDeps(fakeSockets{err: errors.New("lsof broke")})

	got, directive := completeWith(t, d, "")

	if len(ports(got)) != 0 || !slices.Contains(flagNames(got), "--expanded") {
		t.Errorf("candidates = %q, want flags only", got)
	}
	if directive != portDirective {
		t.Errorf("directive = %q, want %q", directive, portDirective)
	}
}

func TestCompletion_RestrictedViewSuggestsVisiblePorts(t *testing.T) {
	d := completionDeps(fakeSockets{sockets: []socket.Socket{listener(3000, 42)}, err: socket.ErrRestricted})

	got, _ := completeWith(t, d, "")

	if want := []string{"3000\tnode (:3000)"}; !slices.Equal(ports(got), want) {
		t.Errorf("ports = %q, want %q", ports(got), want)
	}
}

// After "--" every word is a port argument, so a flag would be rejected.
func TestCompletion_NoFlagsAfterDoubleDash(t *testing.T) {
	for _, args := range [][]string{{"--", ""}, {"--", "3000", ""}, {"--kill", "--", ""}} {
		got, _ := completeWith(t, completionDeps(mixedSockets()), args...)

		if len(flagNames(got)) != 0 {
			t.Errorf("complete(%q): flags = %v, want none", args, flagNames(got))
		}
		if !slices.Contains(got, "8080\tnginx (:8080)") {
			t.Errorf("complete(%q) = %q, want the ports", args, got)
		}
	}
}

func TestCompletion_DebugFileRecordsThePortQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "debug")
	t.Setenv("BASH_COMP_DEBUG_FILE", path)

	completeWith(t, completionDeps(fakeSockets{sockets: []socket.Socket{listener(3000, 42)}, err: errors.New("lsof broke")}), "")

	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"port query took", "1 sockets", "lsof broke"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("debug file = %q, want %q in it", log, want)
		}
	}
}
