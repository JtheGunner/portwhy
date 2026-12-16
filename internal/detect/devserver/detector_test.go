package devserver

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

const home = "/home/dev"

// mapFS serves absolute paths from an fstest.MapFS.
type mapFS fstest.MapFS

func (m mapFS) Stat(path string) (fs.FileInfo, error) {
	return fstest.MapFS(m).Stat(strings.TrimPrefix(path, "/"))
}

func (m mapFS) ReadFile(path string) ([]byte, error) {
	return fstest.MapFS(m).ReadFile(strings.TrimPrefix(path, "/"))
}

func file(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }

func detectIn(t *testing.T, files mapFS, cwd string, cmdline ...string) (*detect.Explanation, bool) {
	t.Helper()
	d := New(detect.Generic(), files, home)
	p := &proc.Process{PID: 42, Name: "node", Cmdline: cmdline, Cwd: cwd, User: "dev"}
	return d.Detect(context.Background(), socket.Socket{Port: 5173}, p)
}

func detail(e *detect.Explanation, key string) string {
	for _, d := range e.Details {
		if d.Key == key {
			return d.Value
		}
	}
	return ""
}

var vite = []string{"node", "node_modules/.bin/vite"}

func TestDetect_DescribesProjectAndBranch(t *testing.T) {
	files := mapFS{"srv/shop/.git/HEAD": file("ref: refs/heads/feat/cart\n")}

	e, ok := detectIn(t, files, "/srv/shop/web", vite...)

	if !ok {
		t.Fatal("not detected")
	}
	if e.Title != `Vite "shop"` || !e.TitleNamesCause || e.Source != detect.SourceProcess {
		t.Errorf("got %+v", e)
	}
	var keys []string
	for _, d := range e.Details {
		keys = append(keys, d.Key)
	}
	want := []string{"Command", "User", "Cwd", "Framework", "Project", "Branch"}
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %q, want %q", keys, want)
	}
	if detail(e, "Framework") != "Vite" || detail(e, "Project") != "/srv/shop" || detail(e, "Branch") != "feat/cart" {
		t.Errorf("details = %+v", e.Details)
	}
}

func TestDetect_Branch(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	tests := []struct {
		name  string
		files mapFS
		want  string
	}{
		{"detached", mapFS{"srv/shop/.git/HEAD": file(hash + "\n")}, "0123456"},
		{"worktree with absolute gitdir", mapFS{
			"srv/shop/.git":                     file("gitdir: /srv/main/.git/worktrees/shop\n"),
			"srv/main/.git/worktrees/shop/HEAD": file("ref: refs/heads/fix\n"),
		}, "fix"},
		{"worktree with relative gitdir", mapFS{
			"srv/shop/.git": file("gitdir: ../meta\n"),
			"srv/meta/HEAD": file("ref: refs/heads/rel\n"),
		}, "rel"},
		{"control characters", mapFS{"srv/shop/.git/HEAD": file("ref: refs/heads/a\x1b[31mb\n")}, "a?[31mb"},
		{"no HEAD", mapFS{"srv/shop/.git/config": file("")}, ""},
		{"garbage", mapFS{"srv/shop/.git/HEAD": file("hello\n")}, ""},
		{"other ref", mapFS{"srv/shop/.git/HEAD": file("ref: refs/remotes/origin/main\n")}, ""},
		{"reftable placeholder", mapFS{"srv/shop/.git/HEAD": file("ref: refs/heads/.invalid\n")}, ""},
		{"gitdir file without prefix", mapFS{"srv/shop/.git": file("nonsense\n")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, ok := detectIn(t, tt.files, "/srv/shop", vite...)

			if !ok || e.Title != `Vite "shop"` {
				t.Fatalf("got %+v, %v", e, ok)
			}
			if got := detail(e, "Branch"); got != tt.want {
				t.Errorf("Branch = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDetect_ProjectFolder(t *testing.T) {
	artisan := []string{"php", "artisan", "serve"}
	tests := []struct {
		name    string
		files   mapFS
		cwd     string
		cmdline []string
		title   string
		project string
	}{
		{"nearest repository wins", mapFS{"srv/.git/HEAD": file(""), "srv/shop/.git/HEAD": file("")}, "/srv/shop/a/b", vite, `Vite "shop"`, "/srv/shop"},
		{"without repository", mapFS{}, "/srv/shop", vite, `Vite "shop"`, "/srv/shop"},
		{"repository in home is ignored", mapFS{"home/dev/.git/HEAD": file("ref: refs/heads/dotfiles\n")}, "/home/dev/shop", vite, `Vite "shop"`, "/home/dev/shop"},
		{"repository in root is ignored", mapFS{".git/HEAD": file("ref: refs/heads/root\n")}, "/srv/shop", vite, `Vite "shop"`, "/srv/shop"},
		{"artisan in public", mapFS{}, "/srv/shop/public", artisan, `Laravel "shop"`, "/srv/shop"},
		{"vite in public", mapFS{}, "/srv/shop/public", vite, `Vite "public"`, "/srv/shop/public"},
		{"unreadable cwd", mapFS{}, "", vite, "Vite", ""},
		{"root cwd", mapFS{}, "/", vite, "Vite", ""},
		{"control characters", mapFS{}, "/srv/sh\x07op", vite, `Vite "sh?op"`, "/srv/sh?op"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, ok := detectIn(t, tt.files, tt.cwd, tt.cmdline...)

			if !ok {
				t.Fatal("not detected")
			}
			if e.Title != tt.title || detail(e, "Project") != tt.project || detail(e, "Branch") != "" {
				t.Errorf("title = %q, details = %+v", e.Title, e.Details)
			}
		})
	}
}

func TestDetect_RepositoryInHomeIsIgnoredHoweverHomeIsSpelled(t *testing.T) {
	// The working directory of a process comes with symlinks resolved.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realHome := filepath.Join(root, "home")
	cwd := filepath.Join(realHome, "shop")
	for _, dir := range []string{cwd, filepath.Join(realHome, ".git")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(realHome, link); err != nil {
		t.Fatal(err)
	}

	for name, spelled := range map[string]string{
		"trailing slash":             realHome + "/",
		"symlink":                    link,
		"symlink and trailing slash": link + "/",
	} {
		d := New(detect.Generic(), OSFileSystem{}, spelled)
		p := &proc.Process{PID: 42, Name: "node", Cmdline: vite, Cwd: cwd, User: "dev"}

		e, ok := d.Detect(context.Background(), socket.Socket{Port: 5173}, p)

		if !ok || detail(e, "Project") != cwd {
			t.Errorf("%s: got %+v, %v, want project %s", name, e, ok, cwd)
		}
	}
}

func TestDetect_RetitledPumaNeedsRailsMarkers(t *testing.T) {
	puma := "puma 6.4.2 (tcp://localhost:3000) [shop]"
	rails := mapFS{"srv/shop/config/application.rb": file(""), "srv/shop/bin/rails": file("")}

	if e, ok := detectIn(t, rails, "/srv/shop", puma); !ok || e.Title != `Rails "shop"` {
		t.Errorf("with markers: %+v, %v", e, ok)
	}
	for name, files := range map[string]mapFS{
		"none":     {},
		"only bin": {"srv/shop/bin/rails": file("")},
		"only app": {"srv/shop/config/application.rb": file("")},
	} {
		if _, ok := detectIn(t, files, "/srv/shop", puma); ok {
			t.Errorf("%s: detected without Rails markers", name)
		}
	}
	if _, ok := detectIn(t, rails, "", puma); ok {
		t.Error("detected without a working directory")
	}
}

func TestDetect_LeavesOtherProcessesAlone(t *testing.T) {
	if _, ok := detectIn(t, mapFS{}, "/srv/shop", "node", "server.js"); ok {
		t.Error("plain process detected")
	}
	d := New(detect.Generic(), mapFS{}, home)
	if _, ok := d.Detect(context.Background(), socket.Socket{Port: 1}, nil); ok {
		t.Error("hidden owner detected")
	}
}

func TestOSFileSystem_ReadsOnlySmallRegularFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	small := write("small", "ref: refs/heads/main\n")
	big := write("big", strings.Repeat("a", maxFileSize+1))
	link := filepath.Join(dir, "link")
	if err := os.Symlink(small, link); err != nil {
		t.Fatal(err)
	}

	if b, err := (OSFileSystem{}).ReadFile(small); err != nil || string(b) != "ref: refs/heads/main\n" {
		t.Errorf("small: %q, %v", b, err)
	}
	// The open itself refuses the symlink, so swapping one in cannot win a race.
	if _, err := (OSFileSystem{}).ReadFile(link); !errors.Is(err, syscall.ELOOP) {
		t.Errorf("link: %v, want ELOOP", err)
	}
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (OSFileSystem{}).ReadFile(pipe); !errors.Is(err, errNotRegular) {
		t.Errorf("pipe: %v, want errNotRegular", err)
	}
	for _, path := range []string{big, dir, filepath.Join(dir, "missing")} {
		if _, err := (OSFileSystem{}).ReadFile(path); err == nil {
			t.Errorf("%s: read without error", path)
		}
	}
}

// Laravel uses server.php from the application folder when there is one.
func TestDetect_ArtisanChildWithTheProjectsOwnRouter(t *testing.T) {
	app := mapFS{"srv/shop/artisan": file(""), "srv/shop/server.php": file("")}
	child := func(router string) []string { return []string{"php", "-S", "127.0.0.1:8000", router} }

	if e, ok := detectIn(t, app, "/srv/shop/public", child("/srv/shop/server.php")...); !ok || e.Title != `Laravel "shop"` {
		t.Errorf("own router: %+v, %v", e, ok)
	}

	tests := map[string]struct {
		files       mapFS
		cwd, router string
	}{
		"no artisan":                   {mapFS{"srv/shop/server.php": file("")}, "/srv/shop/public", "/srv/shop/server.php"},
		"not served from public":       {app, "/srv/shop", "/srv/shop/server.php"},
		"router of another folder":     {app, "/srv/shop/public", "/srv/other/server.php"},
		"another script as the router": {app, "/srv/shop/public", "/srv/shop/router.php"},
	}
	for name, tt := range tests {
		if e, ok := detectIn(t, tt.files, tt.cwd, child(tt.router)...); ok {
			t.Errorf("%s: detected as %q", name, e.Title)
		}
	}
}
