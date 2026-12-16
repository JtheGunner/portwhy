// Package report assembles sockets, processes, explanations and advice into
// per-port reports.
package report

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"

	"github.com/JtheGunner/portwhy/internal/advise"
	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// Finding is one listening socket together with its explanation. Process is
// nil when the owner is not visible, vanished or could not be read.
type Finding struct {
	Socket      socket.Socket
	Process     *proc.Process
	Explanation detect.Explanation
	Advice      []advise.Advice
	// Blocked says why nothing portwhy could run would free this socket: a
	// service manager holds it. It is empty otherwise.
	Blocked string
}

// PortReport is the result for one port. A port without findings is free;
// TimeWaitOnly is set when only lingering time_wait sockets exist; Advice then
// holds the port-level hints for that free port.
type PortReport struct {
	Port         uint16
	Findings     []Finding
	TimeWaitOnly bool
	Advice       []advise.Advice
}

// Service builds port reports. A nil Detector falls back to detect.Generic and
// an empty GOOS to runtime.GOOS.
type Service struct {
	Sockets  socket.Collector
	Procs    proc.Reader
	Detector detect.Detector
	GOOS     string
}

// Explain reports on the given ports in ascending order. A nil ports slice
// means every port with a listening socket.
//
// With an error matching socket.ErrRestricted the reports are returned too,
// built from the sockets that were visible: a port without findings is then
// unknown, not free.
func (s Service) Explain(ctx context.Context, ports []uint16) ([]PortReport, error) {
	collected, err := s.Sockets.Sockets(ctx)
	var restricted error
	if errors.Is(err, socket.ErrRestricted) {
		restricted = fmt.Errorf("collect sockets: %w", err)
	} else if err != nil {
		return nil, fmt.Errorf("collect sockets: %w", err)
	}
	all := socket.Dedupe(collected)

	if ports == nil {
		for _, sk := range all {
			if sk.State == socket.Listen {
				ports = append(ports, sk.Port)
			}
		}
	}
	ports = slices.Clone(ports)
	slices.Sort(ports)
	ports = slices.Compact(ports)

	detector := s.Detector
	if detector == nil {
		detector = detect.Generic()
	}

	goos := s.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}

	s.Procs = s.runReader(ctx, ports, all)

	reports := make([]PortReport, 0, len(ports))
	for _, port := range ports {
		r := PortReport{Port: port}
		var timeWait *socket.Socket
		for _, sk := range all {
			if sk.Port != port {
				continue
			}
			switch sk.State {
			case socket.TimeWait:
				if timeWait == nil {
					timeWait = &sk
				}
			case socket.Listen:
				f, err := s.finding(ctx, detector, goos, sk, all)
				if err != nil {
					return nil, err
				}
				r.Findings = append(r.Findings, f)
			}
		}
		guardManagers(r.Findings)
		if len(r.Findings) == 0 && timeWait != nil {
			r.TimeWaitOnly = true
			r.Advice = advise.Advise(advise.Input{GOOS: goos, Socket: *timeWait, All: all})
		}
		reports = append(reports, r)
	}
	return reports, restricted
}

// runReader returns the reader for this run: a snapshot of the owners of the
// listening sockets on ports (sorted) if Procs can take one, else Procs itself.
// Terminators keep their own reader and so always look at the process afresh.
func (s Service) runReader(ctx context.Context, ports []uint16, all []socket.Socket) proc.Reader {
	snapshotter, ok := s.Procs.(proc.Snapshotter)
	if !ok {
		return s.Procs
	}
	var pids []int
	for _, sk := range all {
		if _, wanted := slices.BinarySearch(ports, sk.Port); wanted && sk.State == socket.Listen && sk.PID != 0 {
			pids = append(pids, sk.PID)
		}
	}
	if len(pids) == 0 {
		return s.Procs
	}
	slices.Sort(pids)
	return snapshotter.Snapshot(ctx, slices.Compact(pids))
}

func (s Service) finding(ctx context.Context, d detect.Detector, goos string, sk socket.Socket, all []socket.Socket) (Finding, error) {
	p, err := s.readProcess(ctx, sk.PID)
	if err != nil {
		return Finding{}, err
	}

	f := Finding{Socket: sk, Process: p}
	if e, ok := d.Detect(ctx, sk, p); ok && e != nil {
		f.Explanation = *e
	}
	f.Advice = advise.Advise(advise.Input{
		GOOS:    goos,
		Socket:  sk,
		Process: p,
		Source:  f.Explanation.Source,
		All:     all,
	})
	return f, nil
}

// readProcess returns nil for a process that cannot be inspected. PID 0 means
// the owner is not visible, so nothing is read. A vanished process
// (proc.ErrNotFound), a permission problem (proc.ErrPermission) and any other
// reader error all degrade to nil, because a report that
// merely lacks process details is more useful than none and the socket itself
// was collected successfully. Only context cancellation aborts, since every
// further read would fail the same way.
func (s Service) readProcess(ctx context.Context, pid int) (*proc.Process, error) {
	if pid == 0 {
		return nil, nil
	}
	p, err := s.Procs.Read(ctx, pid)
	if err == nil {
		return &p, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return nil, nil
}
