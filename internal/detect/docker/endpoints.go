package docker

import (
	"path/filepath"
	"strconv"
)

const rootfulPodmanSocket = "/run/podman/podman.sock"

// SocketEnv is what the socket search depends on.
type SocketEnv struct {
	GOOS   string
	Getenv func(string) string
	UID    int
	Home   string
}

// Endpoint is the API sockets of one engine, the preferred one first, and the
// engine implied by how they were found.
type Endpoint struct {
	Paths  []string
	Engine Engine
}

// FindEndpoints returns what to ask: the Docker sockets of FindSockets as one
// endpoint, of which the first that answers counts, then every Podman socket on
// its own, so that all of them are asked. Paths that resolve to the same socket
// are listed once. A Docker path that is an alias of a Podman socket, such as a
// linked docker.sock, is left to Podman: it must not stand in for Docker.
func FindEndpoints(env SocketEnv, isSocket func(string) bool, resolve func(string) string) []Endpoint {
	var podman []Endpoint
	seen := map[string]bool{}
	for _, path := range FindPodmanSockets(env, isSocket) {
		if target := resolve(path); !seen[target] {
			seen[target] = true
			podman = append(podman, Endpoint{Paths: []string{path}, Engine: PodmanEngine})
		}
	}

	var dockerPaths []string
	for _, path := range FindSockets(env.Getenv, env.Home, isSocket) {
		if target := resolve(path); !seen[target] {
			seen[target] = true
			dockerPaths = append(dockerPaths, path)
		}
	}
	if len(dockerPaths) == 0 {
		return podman
	}
	return append([]Endpoint{{Paths: dockerPaths, Engine: DockerEngine}}, podman...)
}

// FindPodmanSockets returns the Podman API sockets that exist, in this order:
// $CONTAINER_HOST (unix scheme only), rootless, rootful and, on macOS, Podman
// Machine.
func FindPodmanSockets(env SocketEnv, isSocket func(string) bool) []string {
	var candidates []string
	if path := unixPath(env.Getenv("CONTAINER_HOST")); path != "" {
		candidates = append(candidates, path)
	}
	if runtimeDir := env.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		candidates = append(candidates, filepath.Join(runtimeDir, "podman", "podman.sock"))
	}
	candidates = append(candidates,
		filepath.Join("/run/user", strconv.Itoa(env.UID), "podman", "podman.sock"),
		rootfulPodmanSocket,
	)
	if env.GOOS == "darwin" {
		// An unset variable must not turn these into relative or shared paths.
		if tmpDir := env.Getenv("TMPDIR"); tmpDir != "" {
			candidates = append(candidates, filepath.Join(tmpDir, "podman", "podman-machine-default-api.sock"))
		}
		if env.Home != "" {
			candidates = append(candidates, filepath.Join(env.Home, ".local", "share", "containers", "podman", "machine", "podman.sock"))
		}
	}

	var out []string
	for _, c := range candidates {
		if isSocket(c) {
			out = append(out, c)
		}
	}
	return out
}

// ResolvePath follows symlinks, so two names of one socket compare equal. A
// path that cannot be resolved is returned unchanged.
func ResolvePath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}
