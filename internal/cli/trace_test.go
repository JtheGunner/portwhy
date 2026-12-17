package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/socket"
)

func TestPortFree_TraceNamesTheWayAndTheResult(t *testing.T) {
	tests := map[string]struct {
		c    socket.Collector
		want []string
	}{
		"listener seen": {
			c:    fakeSockets{sockets: []socket.Socket{listener(3000, 42)}},
			want: []string{"port 3000", "free=false", "via=sockets"},
		},
		"nothing seen": {
			c:    fakeSockets{},
			want: []string{"port 3000", "free=true", "via=sockets"},
		},
		"restricted, system says free": {
			c:    probingSockets{restrictedSockets(), true},
			want: []string{"port 3000", "free=true", "via=probe"},
		},
		"restricted, system says busy": {
			c:    probingSockets{restrictedSockets(), false},
			want: []string{"port 3000", "free=false", "via=probe"},
		},
		"collector error": {
			c:    fakeSockets{err: errors.New("lsof broke")},
			want: []string{"port 3000", "free=false", "via=sockets", "err=lsof broke"},
		},
	}
	for name, tt := range tests {
		var trace bytes.Buffer

		_, _ = portFree(tt.c, &trace)(context.Background(), 3000)

		got := trace.String()
		for _, want := range append(tt.want, "took=") {
			if !strings.Contains(got, want) {
				t.Errorf("%s: trace %q lacks %q", name, got, want)
			}
		}
		if strings.Count(got, "\n") != 1 {
			t.Errorf("%s: want one line per check, got %q", name, got)
		}
	}
}

func TestPortFree_NoTraceWritesNothingAndKeepsTheResult(t *testing.T) {
	got, err := portFree(fakeSockets{}, nil)(context.Background(), 3000)

	if err != nil || !got {
		t.Errorf("portFree = %v, %v, want true, nil", got, err)
	}
}

func TestOpenTrace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.log")
	var errOut bytes.Buffer

	if w := openTrace(func(string) string { return "" }, &errOut); w != nil {
		t.Errorf("unset variable: writer %v, want nil", w)
	}

	w := openTrace(func(string) string { return path }, &errOut)
	if w == nil {
		t.Fatalf("writer is nil, stderr %q", errOut.String())
	}
	tracef(w, "first %d", 1)
	// A second portwhy run appends instead of truncating.
	w2 := openTrace(func(string) string { return path }, &errOut)
	tracef(w2, "second %d", 2)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "first 1\nsecond 2\n" {
		t.Errorf("trace file = %q", data)
	}

	bad := filepath.Join(t.TempDir(), "missing", "trace.log")
	if w := openTrace(func(string) string { return bad }, &errOut); w != nil {
		t.Errorf("unopenable file: writer %v, want nil", w)
	}
	if !strings.Contains(errOut.String(), "PORTWHY_TRACE") {
		t.Errorf("stderr %q does not name PORTWHY_TRACE", errOut.String())
	}
}

func TestRun_KillTracesTheStopAndEveryCheck(t *testing.T) {
	c := &freeingSockets{}
	ft := &fakeTerminator{describe: "kill -TERM 42", onTerm: func() { c.freed = true }}
	d, _ := killDeps(ft, c)
	var trace bytes.Buffer
	d.Trace = &trace

	got := Run(context.Background(), d, []string{"3000"}, Flags{Kill: true, Yes: true})

	if got != 0 {
		t.Fatalf("exit = %d, want 0", got)
	}
	out := trace.String()
	if !strings.Contains(out, "stop ") || !strings.Contains(out, "port 3000 free=true") {
		t.Errorf("trace lacks the stop or the free check: %q", out)
	}
}
