package launchd

import (
	"context"
	"strings"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

type stubTerminator struct{}

func (stubTerminator) Describe() string                { return "kill -TERM 1" }
func (stubTerminator) Terminate(context.Context) error { return nil }

var _ kill.Terminator = stubTerminator{}

type stubDetector struct{ e *detect.Explanation }

func (s stubDetector) Detect(context.Context, socket.Socket, *proc.Process) (*detect.Explanation, bool) {
	if s.e == nil {
		return nil, false
	}
	e := *s.e
	e.Hints = append([]string(nil), s.e.Hints...)
	return &e, true
}

func TestWarnRestart(t *testing.T) {
	signal := &detect.Explanation{Source: detect.SourceProcess, Terminator: stubTerminator{}}
	tests := []struct {
		name string
		e    *detect.Explanation
		p    *proc.Process
		want bool
	}{
		{"signalled child of launchd", signal, process(10, 1, "x"), true},
		{"child of a shell", signal, process(10, 4242, "x"), false},
		{"owner not visible", signal, nil, false},
		{"nothing to stop", &detect.Explanation{Source: detect.SourceProcess}, process(10, 1, "x"), false},
		{"launchd job is unloaded, not signalled", &detect.Explanation{Source: detect.SourceLaunchd, Terminator: stubTerminator{}}, process(10, 1, "x"), false},
		{"container forwarder", &detect.Explanation{Source: detect.SourceDocker, Terminator: stubTerminator{}}, process(10, 1, "x"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := WarnRestart(stubDetector{tt.e}).Detect(context.Background(), testSocket, tt.p)

			if !ok {
				t.Fatal("Detect() did not match")
			}
			has := false
			for _, h := range got.Hints {
				has = has || strings.Contains(h, "KeepAlive")
			}
			if has != tt.want {
				t.Errorf("Hints = %v, restart hint present = %v, want %v", got.Hints, has, tt.want)
			}
		})
	}
}

func TestWarnRestart_KeepsOtherHintsAndNoMatch(t *testing.T) {
	e := &detect.Explanation{Source: detect.SourceProcess, Terminator: stubTerminator{}, Hints: []string{"other"}}

	got, _ := WarnRestart(stubDetector{e}).Detect(context.Background(), testSocket, process(10, 1, "x"))
	if len(got.Hints) != 2 || got.Hints[0] != "other" {
		t.Errorf("Hints = %v, want the existing hint first, then the restart hint", got.Hints)
	}

	if got, ok := WarnRestart(stubDetector{}).Detect(context.Background(), testSocket, process(10, 1, "x")); ok || got != nil {
		t.Errorf("Detect() = %v, %v, want no match passed through", got, ok)
	}
}
