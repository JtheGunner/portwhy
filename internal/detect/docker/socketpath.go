// Package docker explains ports that a Docker or Podman container publishes and
// stops the container through the Docker Engine API, which Podman serves too, on
// its Unix socket. It never uses a CLI or an SDK.
package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	unixScheme         = "unix://"
	maxConfigFileBytes = 1 << 20
)

// FindSockets returns every Docker API socket that exists, the preferred one
// first: $DOCKER_HOST (unix scheme only), the socket of the current Docker
// context, the system socket, the rootless socket, then the per-user sockets
// of Docker Desktop, the Colima profiles, OrbStack and Rancher Desktop. An
// empty home skips the per-user candidates. getenv reads the environment and
// isSocket reports whether a path is a usable socket.
func FindSockets(getenv func(string) string, home string, isSocket func(string) bool) []string {
	candidates := []string{
		unixPath(getenv("DOCKER_HOST")),
		contextSocket(getenv, home),
		"/var/run/docker.sock",
	}
	if runtimeDir := getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		candidates = append(candidates, filepath.Join(runtimeDir, "docker.sock"))
	}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".docker", "run", "docker.sock"),
			filepath.Join(home, ".docker", "desktop", "docker.sock"),
			filepath.Join(home, ".colima", "default", "docker.sock"),
		)
		candidates = append(candidates, colimaProfiles(filepath.Join(home, ".colima"))...)
		candidates = append(candidates, colimaProfiles(filepath.Join(home, ".config", "colima"))...)
		candidates = append(candidates,
			filepath.Join(home, ".orbstack", "run", "docker.sock"),
			filepath.Join(home, ".rd", "docker.sock"),
		)
	}

	var found []string
	for _, c := range candidates {
		if c != "" && !slices.Contains(found, c) && isSocket(c) {
			found = append(found, c)
		}
	}
	return found
}

// unixPath returns the socket path of a unix:// Docker host, or "" for any
// other host: remote daemons are never contacted.
func unixPath(host string) string {
	path, ok := strings.CutPrefix(host, unixScheme)
	if !ok {
		return ""
	}
	return path
}

// colimaProfiles returns the socket path of every profile directory in dir.
func colimaProfiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			paths = append(paths, filepath.Join(dir, e.Name(), "docker.sock"))
		}
	}
	return paths
}

// contextSocket returns the socket of the Docker context in use, or "" when
// there is none, it is remote or it cannot be read. The docker CLI keeps each
// context in a directory named after the SHA-256 of the context name.
func contextSocket(getenv func(string) string, home string) string {
	configDir := getenv("DOCKER_CONFIG")
	if configDir == "" {
		if home == "" {
			return ""
		}
		configDir = filepath.Join(home, ".docker")
	}

	name := getenv("DOCKER_CONTEXT")
	if name == "" {
		var config struct {
			CurrentContext string `json:"currentContext"`
		}
		if !readJSON(filepath.Join(configDir, "config.json"), &config) {
			return ""
		}
		name = config.CurrentContext
	}
	if name == "" || name == "default" {
		return ""
	}

	sum := sha256.Sum256([]byte(name))
	var meta struct {
		Endpoints struct {
			Docker struct {
				Host string `json:"Host"`
			} `json:"docker"`
		} `json:"Endpoints"`
	}
	if !readJSON(filepath.Join(configDir, "contexts", "meta", hex.EncodeToString(sum[:]), "meta.json"), &meta) {
		return ""
	}
	return unixPath(meta.Endpoints.Docker.Host)
}

// readJSON decodes the size-limited file at path into out and reports success.
// An unreadable or broken Docker configuration only drops that candidate.
func readJSON(path string, out any) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return json.NewDecoder(io.LimitReader(f, maxConfigFileBytes)).Decode(out) == nil
}

// IsSocket reports whether path exists and is a Unix socket.
func IsSocket(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}
