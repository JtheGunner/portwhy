package execx

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// ErrNotFound is returned by a pinned Runner when none of the fixed locations
// of a command exists.
var ErrNotFound = errors.New("command not found at its fixed location")

type pinned struct {
	inner  Runner
	paths  map[string][]string
	exists func(string) bool
}

// Pinned returns a Runner that runs the commands listed in paths from a fixed
// location instead of searching PATH, which a caller such as sudo may have
// changed. paths maps a command name to its candidate locations; the first
// one that is an executable file is used. A listed command that is nowhere
// to be found fails with ErrNotFound and is never looked up on PATH. Other
// names, absolute paths included, go to inner unchanged.
func Pinned(inner Runner, paths map[string][]string) Runner {
	return newPinned(inner, paths, isExecutable)
}

func newPinned(inner Runner, paths map[string][]string, exists func(string) bool) Runner {
	return pinned{inner: inner, paths: paths, exists: exists}
}

func (p pinned) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	candidates, ok := p.paths[name]
	if !ok {
		return p.inner.Run(ctx, name, args...)
	}
	for _, path := range candidates {
		if p.exists(path) {
			return p.inner.Run(ctx, path, args...)
		}
	}
	return nil, fmt.Errorf("%s (looked at %v): %w", name, candidates, ErrNotFound)
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
