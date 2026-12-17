package proc

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/execx"
)

const (
	allPSKey   = "ps -axww -o pid=,ppid=,user=,lstart=,command="
	allCommKey = "ps -axww -o pid=,comm="
)

func cwdsKey(pids string) string { return "lsof -b -w -a -d cwd -p " + pids + " -Fpn" }

func bulkFake(pids string) *execx.Fake {
	all := slices.Concat(
		psLine(1, 0, "/sbin/launchd"),
		psLine(100, 1, "-zsh"),
		psLine(200, 100, "npm run dev"),
		psLine(300, 200, "/Applications/My App.app/Contents/MacOS/My App --port 3000"),
		psLine(301, 200, "/usr/local/bin/node app.js"),
	)
	return &execx.Fake{Responses: map[string][]byte{
		allPSKey: all,
		allCommKey: []byte("    1 /sbin/launchd\n  100 -zsh\n  200 npm\n" +
			"  300 /Applications/My App.app/Contents/MacOS/My App\n  301 /usr/local/bin/node\n"),
		cwdsKey(pids): []byte("p300\nfcwd\nn/Users/dev/app\np301\nfcwd\nn/Users/dev/other\n"),
	}}
}

func TestSnapshot_ReadsSameFactsAsSingleReads(t *testing.T) {
	f := bulkFake("300,301,999")
	r := newPSReader(f).Snapshot(context.Background(), []int{301, 300, 999, 300})

	p, err := r.Read(context.Background(), 300)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := Process{
		PID:       300,
		PPID:      200,
		Name:      "My App",
		Cmdline:   []string{"/Applications/My App.app/Contents/MacOS/My App", "--port", "3000"},
		User:      "devuser",
		Started:   time.Date(2026, time.November, 12, 2, 36, 39, 0, time.Local),
		Cwd:       "/Users/dev/app",
		Ancestors: []Ancestor{{200, "npm"}, {100, "-zsh"}, {1, "launchd"}},
	}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("Read = %+v, want %+v", p, want)
	}
	other, err := r.Read(context.Background(), 301)
	if err != nil || other.Cwd != "/Users/dev/other" || other.Name != "node" {
		t.Errorf("Read(301) = %+v, %v", other, err)
	}
	if _, err := r.Read(context.Background(), 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("Read(999) error = %v, want ErrNotFound", err)
	}
	if calls := f.Calls(); len(calls) != 3 {
		t.Errorf("calls = %q, want three", calls)
	}
}

func TestSnapshot_KeepsPartialLsofOutput(t *testing.T) {
	f := bulkFake("300,301")
	f.Errors = map[string]error{cwdsKey("300,301"): exitError(t, 1)}

	p, err := newPSReader(f).Snapshot(context.Background(), []int{300, 301}).Read(context.Background(), 300)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if p.Cwd != "/Users/dev/app" {
		t.Errorf("Cwd = %q, want /Users/dev/app", p.Cwd)
	}
}

func TestSnapshot_FailingPSIsNotNotFound(t *testing.T) {
	cause := exitError(t, 1)
	f := &execx.Fake{Errors: map[string]error{allPSKey: cause}}

	_, err := newPSReader(f).Snapshot(context.Background(), []int{300}).Read(context.Background(), 300)

	if errors.Is(err, ErrNotFound) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want the ps failure", err)
	}
}

func TestSnapshot_MalformedLineOnlyAffectsItsProcess(t *testing.T) {
	f := bulkFake("5,300")
	f.Responses[allPSKey] = append(f.Responses[allPSKey], "5 1 devuser Thu Foo 12 02:36:39 2026 /bin/sh\n"...)
	r := newPSReader(f).Snapshot(context.Background(), []int{5, 300})

	if _, err := r.Read(context.Background(), 5); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Read(5) error = %v, want a parse error", err)
	}
	if _, err := r.Read(context.Background(), 300); err != nil {
		t.Errorf("Read(300): %v", err)
	}
}

func TestSnapshot_AncestorWalkIsBounded(t *testing.T) {
	var all strings.Builder
	for pid := 1000; pid < 1100; pid++ {
		all.Write(psLine(pid, pid+1, "p"))
	}
	all.Write(psLine(10, 20, "a"))
	all.Write(psLine(20, 10, "b"))
	f := &execx.Fake{Responses: map[string][]byte{allPSKey: []byte(all.String())}}
	r := newPSReader(f).Snapshot(context.Background(), []int{10, 1000})

	for pid, want := range map[int]int{10: 1, 1000: maxPSAncestorDepth} {
		p, err := r.Read(context.Background(), pid)
		if err != nil || len(p.Ancestors) != want {
			t.Errorf("Read(%d) = %d ancestors, %v, want %d", pid, len(p.Ancestors), err, want)
		}
	}
}

func TestSnapshot_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newPSReader(bulkFake("300")).Snapshot(ctx, []int{300})
	cancel()

	if _, err := r.Read(ctx, 300); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestSnapshot_ReaderItselfStaysUncached(t *testing.T) {
	f := bulkFake("300")
	f.Responses[psKey(300)] = []byte(fmt.Sprintf("300 1 devuser Fri Nov 13 02:36:39 2026 %s\n", "new"))
	r := newPSReader(f)
	r.Snapshot(context.Background(), []int{300})

	p, err := r.Read(context.Background(), 300)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if p.Name != "new" {
		t.Errorf("Name = %q, want the freshly read process", p.Name)
	}
}
