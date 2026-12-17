package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/socket"
)

func restrictedSockets(sockets ...socket.Socket) fakeSockets {
	return fakeSockets{sockets: sockets, err: socket.ErrRestricted}
}

func TestRun_RestrictedViewNeverReportsAPortAsFree(t *testing.T) {
	tests := map[string]struct {
		args      []string
		flags     Flags
		wantCode  int
		wantOut   string
		wantErr   string
		forbidOut string
	}{
		"named visible port":   {args: []string{"3000"}, wantCode: exitBusy, wantOut: "3000"},
		"named unseen port":    {args: []string{"22"}, wantCode: exitError, wantErr: "cannot tell whether :22 is free", forbidOut: "22"},
		"visible and unseen":   {args: []string{"3000", "22"}, wantCode: exitError, wantOut: "3000", wantErr: ":22 is free", forbidOut: ":22"},
		"all ports":            {wantCode: exitError, wantOut: "3000", wantErr: "this list is incomplete"},
		"range":                {args: []string{"4000-4010"}, wantCode: exitError, wantErr: "this list is incomplete", forbidOut: "No busy"},
		"empty source listing": {flags: Flags{Source: []string{"docker"}}, wantCode: exitError, wantErr: "incomplete", forbidOut: "No busy"},
		"json":                 {args: []string{"22"}, flags: Flags{JSON: true}, wantCode: exitError, wantErr: ":22", forbidOut: `"port": 22`},
	}
	for name, tt := range tests {
		d, stdout, stderr := testDeps(restrictedSockets(listener(3000, 42)))

		code := Run(context.Background(), d, tt.args, tt.flags)

		if code != tt.wantCode {
			t.Errorf("%s: code = %d, want %d; stderr %q", name, code, tt.wantCode, stderr)
		}
		if !strings.Contains(stdout.String(), tt.wantOut) || !strings.Contains(stderr.String(), tt.wantErr) {
			t.Errorf("%s: stdout %q, stderr %q", name, stdout, stderr)
		}
		if tt.forbidOut != "" && strings.Contains(stdout.String(), tt.forbidOut) {
			t.Errorf("%s: stdout must not contain %q: %q", name, tt.forbidOut, stdout)
		}
	}
}

type probingSockets struct {
	fakeSockets
	free bool
}

func (p probingSockets) ProbeFree(uint16) (bool, error) { return p.free, nil }

func TestPortFree_RestrictedViewAsksTheSystem(t *testing.T) {
	hidden := restrictedSockets()
	for _, free := range []bool{true, false} {
		got, err := portFree(probingSockets{hidden, free}, nil)(context.Background(), 3000)
		if err != nil || got != free {
			t.Errorf("probe %v: portFree = %v, %v", free, got, err)
		}
	}
	if free, err := portFree(hidden, nil)(context.Background(), 3000); free || err == nil {
		t.Errorf("without a probe: portFree = %v, %v, want an error", free, err)
	}
}
