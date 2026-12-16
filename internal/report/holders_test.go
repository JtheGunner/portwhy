package report

import (
	"slices"
	"testing"

	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

func holder(pid int, ancestors ...int) Finding {
	p := &proc.Process{PID: pid}
	if len(ancestors) > 0 {
		p.PPID = ancestors[0]
	}
	for _, a := range ancestors {
		p.Ancestors = append(p.Ancestors, proc.Ancestor{PID: a})
	}
	return Finding{Socket: socket.Socket{PID: pid}, Process: p}
}

func pidsOf(findings []Finding) []int {
	var pids []int
	for _, f := range findings {
		pids = append(pids, f.Socket.PID)
	}
	return pids
}

func TestParentsFirst(t *testing.T) {
	tests := map[string]struct {
		in   []Finding
		want []int
	}{
		"parent has the highest PID": {
			in:   []Finding{holder(100, 500, 1), holder(101, 500, 1), holder(500, 1)},
			want: []int{500, 100, 101},
		},
		"three generations": {
			in:   []Finding{holder(10, 20, 30, 1), holder(20, 30, 1), holder(30, 1)},
			want: []int{30, 20, 10},
		},
		"ancestor that holds nothing in between": {
			in:   []Finding{holder(10, 20, 30, 1), holder(30, 1)},
			want: []int{30, 10},
		},
		"only the parent PID is known": {
			in:   []Finding{{Socket: socket.Socket{PID: 7}, Process: &proc.Process{PID: 7, PPID: 9}}, holder(9)},
			want: []int{9, 7},
		},
		"unrelated holders and hidden owners keep their order": {
			in:   []Finding{{}, holder(5, 1), holder(3, 1)},
			want: []int{0, 5, 3},
		},
		// PID 1 is a service manager, so it does not stand in for its services.
		"PID 1 is nobody's master": {
			in:   []Finding{holder(1), holder(40, 1)},
			want: []int{40, 1},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			before := pidsOf(tt.in)

			got := pidsOf(ParentsFirst(tt.in))

			if !slices.Equal(got, tt.want) {
				t.Errorf("ParentsFirst() = %v, want %v", got, tt.want)
			}
			if !slices.Equal(pidsOf(tt.in), before) {
				t.Error("ParentsFirst() modified its input")
			}
		})
	}
}

func TestStartedByHolder(t *testing.T) {
	all := []Finding{holder(1), holder(40, 1), holder(500, 1), holder(100, 500, 1)}
	for i, want := range []bool{false, false, false, true} {
		if got := StartedByHolder(all[i], all); got != want {
			t.Errorf("StartedByHolder(PID %d) = %v, want %v", all[i].Socket.PID, got, want)
		}
	}
}
