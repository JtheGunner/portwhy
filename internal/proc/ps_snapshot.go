package proc

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// psSnapshot is the Reader that psReader.Snapshot returns: one look at all
// processes, plus the working directory of the requested ones.
type psSnapshot struct {
	lines map[int]string // ps line by PID, parsed on demand
	comms map[int]string // executable path by PID
	cwds  map[int]string
	err   error // why the processes could not be listed
}

// Snapshot implements Snapshotter with two ps runs and one lsof run, however
// many PIDs are asked for. -ww keeps ps from cutting long command lines off.
func (r *psReader) Snapshot(ctx context.Context, pids []int) Reader {
	out, err := r.runner.Run(ctx, "ps", "-axww", "-o", "pid=,ppid=,user=,lstart=,command=")
	if err != nil {
		return psSnapshot{err: fmt.Errorf("list processes: %w", err)}
	}
	// As in readComm, a failure only costs names that contain spaces.
	comms, err := r.runner.Run(ctx, "ps", "-axww", "-o", "pid=,comm=")
	if err != nil {
		comms = nil
	}
	return psSnapshot{
		lines: parsePSLines(out),
		comms: parsePSComms(comms),
		cwds:  r.readCwds(ctx, pids),
	}
}

// readCwds returns the working directories of pids. lsof exits 1 when one of
// them has nothing to report, so its output counts even then. -b -w keep lsof
// from blocking on an unreachable network mount, see lsofSockets in package
// socket.
func (r *psReader) readCwds(ctx context.Context, pids []int) map[int]string {
	sorted := slices.Compact(slices.Sorted(slices.Values(pids)))
	list := make([]string, len(sorted))
	for i, pid := range sorted {
		list[i] = strconv.Itoa(pid)
	}
	out, _ := r.runner.Run(ctx, "lsof", "-b", "-w", "-a", "-d", "cwd", "-p", strings.Join(list, ","), "-Fpn")
	return parseLsofCwds(out)
}

// Read implements Reader.
func (s psSnapshot) Read(ctx context.Context, pid int) (Process, error) {
	if err := ctx.Err(); err != nil {
		return Process{}, err
	}
	p, err := s.process(pid)
	if err != nil {
		return Process{}, err
	}
	p.Cwd = s.cwds[pid]
	p.Ancestors = walkAncestors(p.PPID, pid, s.process)
	return p, nil
}

// process returns what the ps runs tell about pid.
func (s psSnapshot) process(pid int) (Process, error) {
	if s.err != nil {
		return Process{}, s.err
	}
	p, err := parsePS([]byte(s.lines[pid]), s.comms[pid])
	if err != nil {
		return Process{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	return p, nil
}

// parsePSLines indexes "ps -o pid=,..." output by the PID in the first column.
// Lines without one are skipped.
func parsePSLines(out []byte) map[int]string {
	lines := make(map[int]string)
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if pid, err := strconv.Atoi(fields[0]); err == nil {
			lines[pid] = line
		}
	}
	return lines
}

// parsePSComms parses "ps -o pid=,comm=" output into the executable path by PID.
func parsePSComms(out []byte) map[int]string {
	comms := make(map[int]string)
	for pid, line := range parsePSLines(out) {
		_, comm, _ := strings.Cut(strings.TrimSpace(line), " ")
		if comm = strings.TrimSpace(comm); comm != "" {
			comms[pid] = comm
		}
	}
	return comms
}

// parseLsofCwds parses "lsof -d cwd -Fpn" output: a "p<pid>" line starts a
// process, the following "n<path>" line is its working directory.
func parseLsofCwds(out []byte) map[int]string {
	cwds := make(map[int]string)
	pid := 0
	for line := range strings.SplitSeq(string(out), "\n") {
		if field, ok := strings.CutPrefix(line, "p"); ok {
			// Atoi yields 0 on failure, which no process asks for.
			pid, _ = strconv.Atoi(field)
		} else if path, ok := strings.CutPrefix(line, "n"); ok && path != "" && pid > 0 {
			cwds[pid] = path
		}
	}
	return cwds
}
