package proc

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/JtheGunner/portwhy/internal/execx"
)

func TestPSReaderNames_AsksOnceForAllPIDs(t *testing.T) {
	fake := &execx.Fake{Responses: map[string][]byte{
		"ps -o pid=,comm= -p 42,7,9": []byte("    7 /usr/local/bin/nginx\n   42 /Applications/My App.app/Contents/MacOS/My App\n    9 php-fpm: master process (/opt/homebrew/etc/php/8.4/php-fpm.conf)\n"),
	}}

	got := newPSReader(fake).Names(context.Background(), []int{42, 7, 9})

	want := map[int]string{7: "nginx", 9: "php-fpm", 42: "My App"}
	if !maps.Equal(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
	if calls := fake.Calls(); len(calls) != 1 {
		t.Errorf("calls = %v, want one", calls)
	}
}

func TestPSReaderNames_NoPIDsOrFailureGivesNoNames(t *testing.T) {
	fake := &execx.Fake{}
	r := newPSReader(fake)

	if got := r.Names(context.Background(), nil); len(got) != 0 {
		t.Errorf("Names(nil) = %v, want none", got)
	}
	if calls := fake.Calls(); len(calls) != 0 {
		t.Errorf("calls = %v, want none", calls)
	}
	if got := r.Names(context.Background(), []int{1}); len(got) != 0 {
		t.Errorf("Names() = %v, want none when ps fails", got)
	}
}

func TestProcfsReaderNames_SkipsUnreadableProcesses(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "42")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stat := "42 (my server) S 1 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 100 0\n"
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}

	got := (&procfsReader{root: root}).Names(context.Background(), []int{42, 43})

	if want := map[int]string{42: "my server"}; !maps.Equal(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
}
