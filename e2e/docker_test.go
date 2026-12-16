//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/detect/docker"
)

// requireDockerEnv turns the skip of the Docker tests into a failure, so that
// CI notices when it no longer runs them.
const requireDockerEnv = "PORTWHY_E2E_REQUIRE_DOCKER"

const dockerCommandTimeout = 2 * time.Minute

// dockerCLI drives the daemon that portwhy itself talks to. It only sets up and
// inspects the tests' own containers.
type dockerCLI struct {
	host string
}

func (d dockerCLI) run(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), "DOCKER_HOST="+d.host, "DOCKER_CONTEXT=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// requireDocker skips the test unless a daemon and the docker CLI are there.
func requireDocker(t *testing.T) dockerCLI {
	t.Helper()
	unavailable := func(reason string) {
		t.Helper()
		if os.Getenv(requireDockerEnv) == "1" {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}
	home, _ := os.UserHomeDir()
	sockets := docker.FindSockets(os.Getenv, home, docker.IsSocket)
	if len(sockets) == 0 {
		unavailable("no Docker socket")
	}
	// Like portwhy, take the first daemon that answers.
	var socket string
	var failures []error
	for _, candidate := range sockets {
		if _, err := docker.NewClient(candidate).ListContainers(context.Background()); err != nil {
			failures = append(failures, err)
			continue
		}
		socket = candidate
		break
	}
	if socket == "" {
		unavailable(fmt.Sprintf("Docker daemon not reachable: %v", errors.Join(failures...)))
	}
	if _, err := exec.LookPath("docker"); err != nil {
		unavailable("the docker CLI is not installed")
	}
	return dockerCLI{host: "unix://" + socket}
}

// buildImage builds an image that holds only the listener of testdata, so that
// nothing has to be pulled from a registry.
func buildImage(t *testing.T, d dockerCLI) string {
	t.Helper()
	arch, err := d.run("version", "--format", "{{.Server.Arch}}")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "listener"), "./testdata/listener")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build listener: %v\n%s", err, out)
	}
	dockerfile := "FROM scratch\nCOPY listener /listener\nENTRYPOINT [\"/listener\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	image := fmt.Sprintf("portwhy-e2e:%d", os.Getpid())
	t.Cleanup(func() {
		if _, err := d.run("rmi", "--force", image); err != nil {
			t.Log(err)
		}
	})
	if _, err := d.run("build", "--tag", image, dir); err != nil {
		t.Fatal(err)
	}
	return image
}

// startContainer runs image with port published on each of the hosts and
// removes the container on cleanup.
func startContainer(t *testing.T, d dockerCLI, image, suffix string, port int, hosts ...string) (name string) {
	t.Helper()
	name = fmt.Sprintf("portwhy-e2e-%d-%s", os.Getpid(), suffix)
	args := []string{"run", "--detach", "--name", name}
	for _, host := range hosts {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		args = append(args, "--publish", fmt.Sprintf("%s:%d:8080", host, port))
	}
	// A failed "run" can leave the container behind, so register first.
	t.Cleanup(func() {
		if _, err := d.run("rm", "--force", name); err != nil {
			t.Log(err)
		}
	})
	if _, err := d.run(append(args, image)...); err != nil {
		t.Fatal(err)
	}
	return name
}

// explainContainers waits until portwhy sees both loopback addresses of port.
func explainContainers(t *testing.T, port int) []finding {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		stdout, stderr, code := portwhy(t, strconv.Itoa(port), "--json")
		findings := parseFindings(t, stdout, stderr)
		if code == 0 && slices.Equal(addresses(findings), loopbacks) {
			return findings
		}
		if time.Now().After(deadline) {
			t.Fatalf("exit code = %d, want 0 and findings on %v\nstdout: %s\nstderr: %s", code, loopbacks, stdout, stderr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// killContainers stops what holds port and checks that the containers no longer
// run. The findings must have been verified to name only the test's containers.
func killContainers(t *testing.T, d dockerCLI, port int, names ...string) {
	t.Helper()
	stdout, stderr, code := portwhy(t, strconv.Itoa(port), "-k", "-y")
	if code != 0 {
		t.Logf("stdout: %s", stdout)
		logHolders(t, port)
		t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr)
	}
	for _, name := range names {
		running, err := d.run("inspect", "--format", "{{.State.Running}}", name)
		if err != nil {
			t.Fatal(err)
		}
		if running != "false" {
			t.Errorf("container %s is still running", name)
		}
	}
}

// One container published on two addresses is explained on each and stopped.
func TestE2E_DockerContainer(t *testing.T) {
	d := requireDocker(t)
	image := buildImage(t, d)
	port := freeLoopbackPort(t)
	name := startContainer(t, d, image, "single", port, loopbacks...)

	for _, f := range explainContainers(t, port) {
		if f.Source != "docker" || !strings.Contains(f.Title, strconv.Quote(name)) {
			t.Errorf("on %s: source %q, title %q, want container %s", f.Address, f.Source, f.Title, name)
		}
		if got, want := f.detail("Mapping"), fmt.Sprintf("%d→8080", port); got != want {
			t.Errorf("mapping = %q, want %q", got, want)
		}
		// Never stop anything but the container of this test.
		if f.Terminate.Command != "docker stop "+name {
			t.Fatalf("command = %q, want docker stop %s", f.Terminate.Command, name)
		}
	}

	killContainers(t, d, port, name)
}

// Two containers that share a port number on different addresses are both
// stopped.
func TestE2E_DockerTwoContainersOnOnePort(t *testing.T) {
	d := requireDocker(t)
	image := buildImage(t, d)
	port := freeLoopbackPort(t)
	first := startContainer(t, d, image, "first", port, loopbacks[0])
	second := startContainer(t, d, image, "second", port, loopbacks[1])

	want := []string{"docker stop " + first, "docker stop " + second}
	if got := commands(explainContainers(t, port)); !slices.Equal(got, want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}

	killContainers(t, d, port, first, second)
}
