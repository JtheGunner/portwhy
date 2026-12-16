package report

import (
	"cmp"
	"slices"
)

// initPID is the system's first process. Every orphan and service descends
// from it and it is never stopped, so it does not count as a master.
const initPID = 1

// ParentsFirst returns the findings of one port ordered so that a holder comes
// before every holder it started, directly or indirectly: a master precedes its
// workers whatever their PIDs are. Unrelated holders keep their order. The
// input is not modified.
func ParentsFirst(findings []Finding) []Finding {
	holders := holderPIDs(findings)
	out := slices.Clone(findings)
	slices.SortStableFunc(out, func(a, b Finding) int {
		return cmp.Compare(holderDepth(a, holders), holderDepth(b, holders))
	})
	return out
}

// StartedByHolder reports whether the owner of f descends from the owner of
// another of the findings.
func StartedByHolder(f Finding, findings []Finding) bool {
	return holderDepth(f, holderPIDs(findings)) > 0
}

func holderPIDs(findings []Finding) map[int]bool {
	pids := make(map[int]bool, len(findings))
	for _, f := range findings {
		if f.Process != nil && f.Process.PID > initPID {
			pids[f.Process.PID] = true
		}
	}
	return pids
}

// holderDepth counts the holders among the ancestors of f's process.
func holderDepth(f Finding, holders map[int]bool) int {
	p := f.Process
	if p == nil {
		return 0
	}
	found := make(map[int]bool)
	if holders[p.PPID] {
		found[p.PPID] = true
	}
	for _, a := range p.Ancestors {
		if holders[a.PID] {
			found[a.PID] = true
		}
	}
	delete(found, p.PID)
	return len(found)
}
