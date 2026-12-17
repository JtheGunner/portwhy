package execx

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func existsOnly(paths ...string) func(string) bool {
	return func(p string) bool {
		for _, q := range paths {
			if p == q {
				return true
			}
		}
		return false
	}
}

func TestPinned_RunsTheFirstExistingCandidate(t *testing.T) {
	inner := &Fake{Responses: map[string][]byte{"/usr/local/bin/brew list": []byte("ok")}}
	r := newPinned(inner, map[string][]string{"brew": {"/opt/homebrew/bin/brew", "/usr/local/bin/brew"}}, existsOnly("/usr/local/bin/brew"))

	out, err := r.Run(context.Background(), "brew", "list")

	if err != nil || string(out) != "ok" {
		t.Fatalf("Run = %q, %v, want ok", out, err)
	}
	if calls := inner.Calls(); len(calls) != 1 || calls[0] != "/usr/local/bin/brew list" {
		t.Errorf("ran %v, want the pinned path", calls)
	}
}

func TestPinned_MissingToolFailsInsteadOfUsingPATH(t *testing.T) {
	inner := &Fake{}
	r := newPinned(inner, map[string][]string{"ps": {"/bin/ps"}}, existsOnly())

	_, err := r.Run(context.Background(), "ps", "-x")

	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want one wrapping ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "/bin/ps") {
		t.Errorf("error %q does not name the searched path", err)
	}
	if calls := inner.Calls(); len(calls) != 0 {
		t.Errorf("ran %v, want nothing: no fallback to PATH", calls)
	}
}

func TestPinned_UnlistedAndAbsoluteNamesPassThrough(t *testing.T) {
	inner := &Fake{Responses: map[string][]byte{"echo hi": nil, "/bin/launchctl list": nil}}
	r := newPinned(inner, map[string][]string{"ps": {"/bin/ps"}}, existsOnly())

	for _, c := range [][]string{{"echo", "hi"}, {"/bin/launchctl", "list"}} {
		if _, err := r.Run(context.Background(), c[0], c[1:]...); err != nil {
			t.Errorf("Run(%v) error: %v", c, err)
		}
	}
}
