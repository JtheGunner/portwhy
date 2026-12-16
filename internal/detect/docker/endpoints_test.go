package docker

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const (
	rootlessXDG      = "/run/xdg/podman/podman.sock"
	rootlessFallback = "/run/user/1000/podman/podman.sock"
	rootful          = "/run/podman/podman.sock"
	machineTmp       = "/var/tmp-dev/podman/podman-machine-default-api.sock"
	machineHome      = "/Users/dev/.local/share/containers/podman/machine/podman.sock"
	customPodman     = "/run/custom.sock"
)

func testEnv(goos, containerHost string) SocketEnv {
	vars := map[string]string{"CONTAINER_HOST": containerHost, "XDG_RUNTIME_DIR": "/run/xdg", "TMPDIR": "/var/tmp-dev/"}
	return SocketEnv{
		GOOS:   goos,
		Getenv: func(key string) string { return vars[key] },
		UID:    1000,
		Home:   "/Users/dev",
	}
}

func TestFindPodmanSockets(t *testing.T) {
	linux, darwin := testEnv("linux", ""), testEnv("darwin", "")
	tests := []struct {
		name    string
		env     SocketEnv
		present []string
		want    []string
	}{
		{"rootless in XDG_RUNTIME_DIR", linux, []string{rootlessXDG}, []string{rootlessXDG}},
		{"rootless fallback", linux, []string{rootlessFallback}, []string{rootlessFallback}},
		{"rootful", linux, []string{rootful}, []string{rootful}},
		{"Machine in TMPDIR", darwin, []string{machineTmp}, []string{machineTmp}},
		{"Machine in home", darwin, []string{machineHome}, []string{machineHome}},
		{"no Machine paths on Linux", linux, []string{machineTmp, machineHome}, nil},
		{"none", darwin, nil, nil},
		{
			"rootless, rootful, Machine in this order", darwin,
			[]string{machineHome, rootful, rootlessXDG}, []string{rootlessXDG, rootful, machineHome},
		},
		{
			"empty variables are skipped", SocketEnv{GOOS: "darwin", Getenv: func(string) string { return "" }, UID: 1000},
			[]string{rootlessFallback, "/podman/podman.sock", "podman/podman.sock"}, []string{rootlessFallback},
		},
		{
			"CONTAINER_HOST first", testEnv("linux", "unix://"+customPodman),
			[]string{rootful, customPodman}, []string{customPodman, rootful},
		},
		{"tcp CONTAINER_HOST ignored", testEnv("linux", "tcp://127.0.0.1:8888"), []string{rootful}, []string{rootful}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FindPodmanSockets(tt.env, func(p string) bool { return slices.Contains(tt.present, p) })

			if !slices.Equal(got, tt.want) {
				t.Errorf("FindPodmanSockets() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFindEndpoints(t *testing.T) {
	const dockerSock = "/var/run/docker.sock"
	const desktopSock = "/Users/dev/.docker/run/docker.sock"
	identity := func(p string) string { return p }
	linked := func(p string) string {
		if p == dockerSock {
			return rootful
		}
		return p
	}
	docker := func(paths ...string) Endpoint { return Endpoint{paths, DockerEngine} }
	podman := func(path string) Endpoint { return Endpoint{[]string{path}, PodmanEngine} }
	tests := []struct {
		name    string
		present []string
		resolve func(string) string
		want    []Endpoint
	}{
		{
			"Docker first, then Podman", []string{dockerSock, rootlessXDG}, identity,
			[]Endpoint{docker(dockerSock), podman(rootlessXDG)},
		},
		{
			"all Docker sockets share one endpoint", []string{dockerSock, desktopSock, rootful}, identity,
			[]Endpoint{docker(dockerSock, desktopSock), podman(rootful)},
		},
		{"docker.sock linked to Podman", []string{dockerSock, rootful}, linked, []Endpoint{podman(rootful)}},
		{
			"a linked docker.sock does not hide a running Docker", []string{dockerSock, desktopSock, rootful}, linked,
			[]Endpoint{docker(desktopSock), podman(rootful)},
		},
		{"Podman only", []string{rootful}, identity, []Endpoint{podman(rootful)}},
		{"none", nil, identity, nil},
	}
	same := func(a, b Endpoint) bool { return a.Engine == b.Engine && slices.Equal(a.Paths, b.Paths) }
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FindEndpoints(testEnv("linux", ""), func(p string) bool { return slices.Contains(tt.present, p) }, tt.resolve)

			if !slices.EqualFunc(got, tt.want, same) {
				t.Errorf("FindEndpoints() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolvePath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if got, want := ResolvePath(link), ResolvePath(target); got != want {
		t.Errorf("ResolvePath(link) = %q, want %q", got, want)
	}
	if missing := filepath.Join(dir, "missing"); ResolvePath(missing) != missing {
		t.Errorf("ResolvePath(missing) = %q, want the path unchanged", ResolvePath(missing))
	}
}
