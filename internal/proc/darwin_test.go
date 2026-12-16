//go:build darwin

package proc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/execx"
)

func TestDarwinReader_ReadsOwnProcess(t *testing.T) {
	r := NewDarwinReader(execx.NewRunner(5 * time.Second))

	p, err := r.Read(context.Background(), os.Getpid())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if p.PID != os.Getpid() {
		t.Errorf("PID = %d, want %d", p.PID, os.Getpid())
	}
	if p.PPID != os.Getppid() {
		t.Errorf("PPID = %d, want %d", p.PPID, os.Getppid())
	}
	if p.Name == "" {
		t.Error("Name is empty")
	}
	if age := time.Since(p.Started); age < 0 || age > time.Hour {
		t.Errorf("Started = %v, want a recent time", p.Started)
	}
}

func TestDarwinReader_SameFactsInEveryLocale(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "Zürich")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The shell blocks on its stdin until the pipe is closed.
	child := exec.Command("/bin/sh", "-c", "read line", "Grüezi")
	child.Dir = dir
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = child.Wait()
	})

	r := NewDarwinReader(execx.NewRunner(5 * time.Second))
	read := func(t *testing.T, locale string) Process {
		t.Helper()
		t.Setenv("LC_ALL", locale)
		p, err := r.Read(context.Background(), child.Process.Pid)
		if err != nil {
			t.Fatalf("Read with LC_ALL=%s: %v", locale, err)
		}
		return p
	}

	want := read(t, "en_US.UTF-8")
	if want.Cwd != dir {
		t.Errorf("Cwd = %q, want %q", want.Cwd, dir)
	}
	if !slices.Contains(want.Cmdline, "Grüezi") {
		t.Errorf("Cmdline = %q, want it to contain %q", want.Cmdline, "Grüezi")
	}

	for _, locale := range []string{"de_CH.UTF-8", "de_DE.UTF-8", "fr_CH.UTF-8", "C"} {
		t.Run(locale, func(t *testing.T) {
			if got := read(t, locale); !reflect.DeepEqual(got, want) {
				t.Errorf("Read = %+v, want %+v", got, want)
			}
		})
	}
}
