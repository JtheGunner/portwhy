package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

func fixtureVersion(t *testing.T, name string) Version {
	t.Helper()
	var v Version
	if err := json.Unmarshal(fixture(t, name), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// daemon is a fake engine on a Unix socket that records its requests.
type daemon struct {
	path string

	mu       sync.Mutex
	requests []string
}

// startEngine serves the fixtures of one engine; prefix selects them
// ("" for Docker, "podman_" for Podman).
func startEngine(t *testing.T, prefix string) *daemon {
	t.Helper()
	version := fixture(t, prefix+"version.json")
	containers := fixture(t, prefix+"containers.json")
	inspect := fixture(t, prefix+"inspect.json")
	d := &daemon{}
	d.path = startDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		d.mu.Unlock()
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write(version)
		case r.URL.Path == "/containers/json":
			_, _ = w.Write(containers)
		case strings.HasSuffix(r.URL.Path, "/stop"):
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write(inspect)
		}
	}))
	return d
}

// posts returns the requests that change something.
func (d *daemon) posts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, r := range d.requests {
		if strings.HasPrefix(r, http.MethodPost+" ") {
			out = append(out, r)
		}
	}
	return out
}

func TestDetector_DockerAndPodman(t *testing.T) {
	dockerd, podman := startEngine(t, ""), startEngine(t, "podman_")
	chain := detect.Chain(
		New(DockerEngine, NewClient(dockerd.path)),
		New(PodmanEngine, NewClient(podman.path)),
		detect.Generic(),
	)
	detectPort := func(port uint16) *detect.Explanation {
		got, _ := chain.Detect(context.Background(), listener(port, socket.TCP, "0.0.0.0"), nil)
		return got
	}

	fromDocker, fromPodman := detectPort(8125), detectPort(8080)

	if fromDocker.Source != detect.SourceDocker || fromDocker.Terminator.Describe() != "docker stop pw-test" {
		t.Errorf("8125 = %q, %q, want the Docker container", fromDocker.Source, fromDocker.Title)
	}
	if fromPodman.Source != detect.SourcePodman {
		t.Errorf("Source = %q, want podman", fromPodman.Source)
	}
	if want := `Podman container "web" (docker.io/library/nginx:1.27)`; fromPodman.Title != want {
		t.Errorf("Title = %q, want %q", fromPodman.Title, want)
	}
	for key, want := range map[string]string{"Mapping": "8080→80", "Restart policy": "always"} {
		if got := detail(fromPodman.Details, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if detail(fromPodman.Details, "Uptime") == "" {
		t.Error("Uptime is missing")
	}
	if got := fromPodman.Terminator.Describe(); got != "podman stop web" {
		t.Errorf("Describe() = %q, want podman stop web", got)
	}

	if err := fromPodman.Terminator.Terminate(context.Background()); err != nil {
		t.Fatalf("Terminate error: %v", err)
	}
	stop := "POST /containers/0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0/stop"
	if got := podman.posts(); !slices.Equal(got, []string{stop}) {
		t.Errorf("Podman POSTs = %q, want only the stop", got)
	}
	if got := dockerd.posts(); len(got) != 0 {
		t.Errorf("Docker POSTs = %q, want none", got)
	}
}

func TestDetector_EngineComesFromVersion(t *testing.T) {
	tests := []struct {
		name       string
		implied    Engine
		version    string
		versionErr error
		want       detect.Source
	}{
		{"Podman behind a Docker socket", DockerEngine, "podman_version.json", nil, detect.SourcePodman},
		{"Docker behind a Podman path", PodmanEngine, "version.json", nil, detect.SourceDocker},
		{"Docker stays Docker", DockerEngine, "version.json", nil, detect.SourceDocker},
		{"failed request keeps Docker", DockerEngine, "", errors.New("boom"), detect.SourceDocker},
		{"failed request keeps Podman", PodmanEngine, "", errors.New("boom"), detect.SourcePodman},
		{"no components keeps the implied engine", PodmanEngine, "", nil, detect.SourcePodman},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeAPI{containers: fixtureContainers(t), versionErr: tt.versionErr}
			if tt.version != "" {
				api.version = fixtureVersion(t, tt.version)
			}
			d := New(tt.implied, api)

			got, ok := d.Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)
			d.Detect(context.Background(), listener(5432, socket.TCP, "0.0.0.0"), nil)

			if !ok || got.Source != tt.want {
				t.Fatalf("Detect() = %v, %v, want source %q", got, ok, tt.want)
			}
			if api.versionCalls != 1 {
				t.Errorf("version fetched %d times, want 1", api.versionCalls)
			}
		})
	}
}

func TestDetector_NoVersionRequestWithoutMatch(t *testing.T) {
	api := &fakeAPI{containers: fixtureContainers(t)}

	New(DockerEngine, api).Detect(context.Background(), listener(9999, socket.TCP, "0.0.0.0"), nil)

	if api.versionCalls != 0 {
		t.Errorf("version fetched %d times, want none without a matching port", api.versionCalls)
	}
}

func TestDetector_PodmanHints(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
		want   []string
	}{
		{"no unit and no restart hint", nil, nil},
		{
			"systemd unit",
			map[string]string{"PODMAN_SYSTEMD_UNIT": "web\x1b.service"},
			[]string{`systemd unit "web?.service" manages this container and may start it again`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cs := fixtureContainers(t)
			cs[0].Labels = tt.labels
			api := &fakeAPI{containers: cs, inspect: fixtureInspect(t)}

			got, _ := New(PodmanEngine, api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

			if len(got.Hints) != len(tt.want) {
				t.Fatalf("Hints = %q, want %q", got.Hints, tt.want)
			}
			for i, want := range tt.want {
				if !strings.HasPrefix(got.Hints[i], want) || strings.ContainsRune(got.Hints[i], 0x1b) {
					t.Errorf("hint = %q, want it to start with %q", got.Hints[i], want)
				}
			}
			if detail(got.Details, "Restart policy") != "unless-stopped" {
				t.Error("Restart policy detail is missing")
			}
		})
	}
}

func TestDetector_GvproxyOnLoopback(t *testing.T) {
	tests := []struct {
		owner string
		match bool
	}{
		{"gvproxy", true},
		{"nginx", false},
	}
	for _, tt := range tests {
		t.Run(tt.owner, func(t *testing.T) {
			api := &fakeAPI{containers: publishing("0.0.0.0")}

			_, ok := New(PodmanEngine, api).Detect(context.Background(),
				listener(5432, socket.TCP, "127.0.0.1"), &proc.Process{PID: 700, Name: tt.owner})

			if ok != tt.match {
				t.Errorf("Detect() ok = %v, want %v", ok, tt.match)
			}
		})
	}
}

func TestDetector_PermissionDeniedSocketFallsThrough(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores socket permissions")
	}
	podman := startEngine(t, "podman_")
	if err := os.Chmod(podman.path, 0); err != nil {
		t.Fatal(err)
	}
	chain := detect.Chain(New(PodmanEngine, NewClient(podman.path)), detect.Generic())

	got, ok := chain.Detect(context.Background(), listener(8080, socket.TCP, "0.0.0.0"), nil)

	if !ok || got.Source != detect.SourceProcess {
		t.Errorf("Detect() = %v, %v, want the generic explanation of a busy port", got, ok)
	}
}

// DOCKER_HOST at an unknown path leads to Podman, while Docker listens on its
// usual socket. Both engines keep their own ports and names.
func TestDetector_PodmanBehindTheFirstDockerSocket(t *testing.T) {
	podman, dockerd := startEngine(t, "podman_"), startEngine(t, "")
	d := New(DockerEngine, NewClient(podman.path), NewClient(dockerd.path))

	fromDocker, okDocker := d.Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)
	fromPodman, okPodman := d.Detect(context.Background(), listener(8080, socket.TCP, "0.0.0.0"), nil)

	if !okDocker || fromDocker.Terminator.Describe() != "docker stop pw-test" {
		t.Fatalf("8125 = %+v, %v, want the Docker container", fromDocker, okDocker)
	}
	if !okPodman || fromPodman.Source != detect.SourcePodman {
		t.Fatalf("8080 = %+v, %v, want the Podman container", fromPodman, okPodman)
	}
	if err := fromDocker.Terminator.Terminate(context.Background()); err != nil {
		t.Fatalf("Terminate error: %v", err)
	}
	if len(dockerd.posts()) != 1 || len(podman.posts()) != 0 {
		t.Errorf("POSTs: docker %v, podman %v, want the stop at Docker only", dockerd.posts(), podman.posts())
	}
}

// Containers of different engines or sockets may share a name, so the name does
// not identify what a stop acts on.
func TestTerminator_CauseIDTellsContainersApart(t *testing.T) {
	id := func(container string) string {
		return (&terminator{command: "podman", id: container, name: "web"}).CauseID()
	}

	if id("aaa") == id("bbb") {
		t.Errorf("CauseID() = %q for two containers named web", id("aaa"))
	}
}
