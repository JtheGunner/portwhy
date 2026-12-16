package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// env returns a getenv function backed by vars.
func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

func present(paths ...string) func(string) bool {
	return func(p string) bool { return slices.Contains(paths, p) }
}

func TestFindSockets_Order(t *testing.T) {
	const home = "/home/dev"
	all := []string{
		"/run/custom.sock",
		"/var/run/docker.sock",
		"/run/user/1000/docker.sock",
		"/home/dev/.docker/run/docker.sock",
		"/home/dev/.docker/desktop/docker.sock",
		"/home/dev/.colima/default/docker.sock",
		"/home/dev/.orbstack/run/docker.sock",
		"/home/dev/.rd/docker.sock",
	}
	vars := map[string]string{"DOCKER_HOST": "unix:///run/custom.sock", "XDG_RUNTIME_DIR": "/run/user/1000"}

	got := FindSockets(env(vars), home, present(all...))

	if !slices.Equal(got, all) {
		t.Errorf("FindSockets() = %q, want %q", got, all)
	}
}

func TestFindSockets_ReturnsOnlyExisting(t *testing.T) {
	vars := map[string]string{"DOCKER_HOST": "unix:///run/custom.sock"}

	got := FindSockets(env(vars), "/home/dev", present("/home/dev/.rd/docker.sock"))

	if !slices.Equal(got, []string{"/home/dev/.rd/docker.sock"}) {
		t.Errorf("FindSockets() = %q, want only the Rancher Desktop socket", got)
	}
}

func TestFindSockets_IgnoresTCPDockerHost(t *testing.T) {
	vars := map[string]string{"DOCKER_HOST": "tcp://127.0.0.1:2375"}

	got := FindSockets(env(vars), "/home/dev", present("/var/run/docker.sock"))

	if !slices.Equal(got, []string{"/var/run/docker.sock"}) {
		t.Errorf("FindSockets() = %q, want the default socket (tcp DOCKER_HOST is ignored)", got)
	}
}

func TestFindSockets_ListsEachPathOnce(t *testing.T) {
	vars := map[string]string{"DOCKER_HOST": "unix:///var/run/docker.sock"}

	got := FindSockets(env(vars), "", present("/var/run/docker.sock"))

	if !slices.Equal(got, []string{"/var/run/docker.sock"}) {
		t.Errorf("FindSockets() = %q, want the socket once", got)
	}
}

func TestFindSockets_EmptyEnvironmentProbesOnlySystemSocket(t *testing.T) {
	seen := []string{}

	FindSockets(env(nil), "", func(p string) bool { seen = append(seen, p); return false })

	if !slices.Equal(seen, []string{"/var/run/docker.sock"}) {
		t.Errorf("probed %q, want only /var/run/docker.sock", seen)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFindSockets_ColimaProfiles(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, ".colima", "work", "docker.sock")
	xdg := filepath.Join(home, ".config", "colima", "ci", "docker.sock")
	writeFile(t, work, "")
	writeFile(t, xdg, "")

	got := FindSockets(env(nil), home, present(work, xdg))

	if !slices.Equal(got, []string{work, xdg}) {
		t.Errorf("FindSockets() = %q, want both Colima profiles", got)
	}
}

// writeContext stores a Docker context the way the docker CLI does: in a
// directory named after the SHA-256 of the context name.
func writeContext(t *testing.T, configDir, name, host string) {
	t.Helper()
	sum := sha256.Sum256([]byte(name))
	writeFile(t, filepath.Join(configDir, "contexts", "meta", hex.EncodeToString(sum[:]), "meta.json"),
		`{"Name":"`+name+`","Endpoints":{"docker":{"Host":"`+host+`"}}}`)
}

func TestFindSockets_DockerContext(t *testing.T) {
	const (
		ctxSocket = "/run/ctx.sock"
		system    = "/var/run/docker.sock"
		local     = "unix://" + ctxSocket
		current   = `{"currentContext":"mine"}`
	)
	tests := []struct {
		name    string
		config  string
		envName string
		host    string
		want    []string
	}{
		{"current context comes before the system socket", current, "", local, []string{ctxSocket, system}},
		{"DOCKER_CONTEXT selects the context", `{}`, "mine", local, []string{ctxSocket, system}},
		{"DOCKER_CONTEXT overrides the config file", `{"currentContext":"other"}`, "mine", local, []string{ctxSocket, system}},
		{"remote context is ignored", current, "", "ssh://dev@example.test", []string{system}},
		{"unknown context", `{"currentContext":"missing"}`, "", local, []string{system}},
		{"broken config file", `{`, "", local, []string{system}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			configDir := filepath.Join(home, ".docker")
			writeFile(t, filepath.Join(configDir, "config.json"), tt.config)
			writeContext(t, configDir, "mine", tt.host)

			got := FindSockets(env(map[string]string{"DOCKER_CONTEXT": tt.envName}), home, present(ctxSocket, system))

			if !slices.Equal(got, tt.want) {
				t.Errorf("FindSockets() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFindSockets_DockerConfigDirectory(t *testing.T) {
	configDir := t.TempDir()
	writeFile(t, filepath.Join(configDir, "config.json"), `{"currentContext":"mine"}`)
	writeContext(t, configDir, "mine", "unix:///run/ctx.sock")

	got := FindSockets(env(map[string]string{"DOCKER_CONFIG": configDir}), "", present("/run/ctx.sock"))

	if !slices.Equal(got, []string{"/run/ctx.sock"}) {
		t.Errorf("FindSockets() = %q, want the context socket", got)
	}
}

func TestIsSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	regular := filepath.Join(dir, "file")
	if err := os.WriteFile(regular, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if !IsSocket(sock) {
		t.Error("IsSocket(socket) = false, want true")
	}
	if IsSocket(regular) {
		t.Error("IsSocket(regular file) = true, want false")
	}
	if IsSocket(filepath.Join(dir, "missing")) {
		t.Error("IsSocket(missing) = true, want false")
	}
}
