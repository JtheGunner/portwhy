package docker

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const rootfulPodmanSocket = "/run/podman/podman.sock"

// SocketEnv is what the socket search depends on.
type SocketEnv struct {
	GOOS          string
	DockerHost    string // $DOCKER_HOST
	ContainerHost string // $CONTAINER_HOST
	XDGRuntimeDir string // $XDG_RUNTIME_DIR
	UID           int
	Home          string
	TmpDir        string // $TMPDIR
}

// Endpoint is one API socket and the engine implied by how it was found.
type Endpoint struct {
	Path   string
	Engine Engine
}

// FindEndpoints returns the API sockets to ask: the Docker socket of FindSocket
// first, then the Podman sockets. Paths that resolve to the same socket are
// listed once.
func FindEndpoints(env SocketEnv, isSocket func(string) bool, resolve func(string) string) []Endpoint {
	var found []Endpoint
	if path := FindSocket(env.DockerHost, env.Home, isSocket); path != "" {
		found = append(found, Endpoint{Path: path, Engine: DockerEngine})
	}
	for _, path := range FindPodmanSockets(env, isSocket) {
		found = append(found, Endpoint{Path: path, Engine: PodmanEngine})
	}

	var out []Endpoint
	var seen []string
	for _, e := range found {
		target := resolve(e.Path)
		if slices.Contains(seen, target) {
			continue
		}
		seen = append(seen, target)
		out = append(out, e)
	}
	return out
}

// FindPodmanSockets returns the Podman API sockets that exist, in this order:
// $CONTAINER_HOST (unix scheme only), rootless, rootful and, on macOS, Podman
// Machine.
func FindPodmanSockets(env SocketEnv, isSocket func(string) bool) []string {
	var candidates []string
	if path, ok := strings.CutPrefix(env.ContainerHost, unixScheme); ok && path != "" {
		candidates = append(candidates, path)
	}
	if env.XDGRuntimeDir != "" {
		candidates = append(candidates, filepath.Join(env.XDGRuntimeDir, "podman", "podman.sock"))
	}
	candidates = append(candidates,
		filepath.Join("/run/user", strconv.Itoa(env.UID), "podman", "podman.sock"),
		rootfulPodmanSocket,
	)
	if env.GOOS == "darwin" {
		// An unset variable must not turn these into relative or shared paths.
		if env.TmpDir != "" {
			candidates = append(candidates, filepath.Join(env.TmpDir, "podman", "podman-machine-default-api.sock"))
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
