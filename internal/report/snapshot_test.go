package report

import (
	"context"
	"slices"
	"testing"

	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// snapshotReader records the snapshots taken of it; its own Read must not be
// used once a snapshot exists.
type snapshotReader struct {
	fakeReader
	snapshot  fakeReader
	requested [][]int
}

func (r *snapshotReader) Snapshot(_ context.Context, pids []int) proc.Reader {
	r.requested = append(r.requested, pids)
	return &r.snapshot
}

func TestService_SnapshotsTheReportedOwnersOnce(t *testing.T) {
	r := &snapshotReader{snapshot: fakeReader{procs: map[int]proc.Process{7: {PID: 7, Name: "a"}}}}
	sockets := []socket.Socket{
		sock(3000, socket.Listen, "127.0.0.1", 7),
		sock(3001, socket.Listen, "127.0.0.1", 7),
		sock(3001, socket.Listen, "127.0.0.2", 0),
		sock(3002, socket.TimeWait, "127.0.0.1", 8),
		sock(9000, socket.Listen, "127.0.0.1", 9),
	}

	got, err := Service{Sockets: fakeCollector{sockets: sockets}, Procs: r}.
		Explain(context.Background(), []uint16{3000, 3001, 3002})

	if err != nil {
		t.Fatal(err)
	}
	if len(r.requested) != 1 || !slices.Equal(r.requested[0], []int{7}) {
		t.Errorf("snapshots = %v, want one of PID 7", r.requested)
	}
	if len(r.reads) != 0 {
		t.Errorf("uncached reads = %v, want none", r.reads)
	}
	if p := got[0].Findings[0].Process; p == nil || p.Name != "a" {
		t.Errorf("Process = %+v, want the snapshot's", p)
	}
}

func TestService_NoSnapshotWithoutVisibleOwners(t *testing.T) {
	r := &snapshotReader{}
	sockets := []socket.Socket{sock(3000, socket.Listen, "127.0.0.1", 0)}

	_, err := Service{Sockets: fakeCollector{sockets: sockets}, Procs: r}.
		Explain(context.Background(), []uint16{3000, 4000})

	if err != nil {
		t.Fatal(err)
	}
	if len(r.requested) != 0 {
		t.Errorf("snapshots = %v, want none", r.requested)
	}
}
