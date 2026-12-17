package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

type fakeAPI struct {
	containers []Container
	listErr    error
	inspect    Inspect
	inspectErr error
	stopErr    error
	listCalls  int
	inspectIDs []string
	stoppedIDs []string

	version      Version
	versionErr   error
	versionCalls int
}

func (f *fakeAPI) Version(context.Context) (Version, error) {
	f.versionCalls++
	return f.version, f.versionErr
}

func (f *fakeAPI) ListContainers(context.Context) ([]Container, error) {
	f.listCalls++
	return f.containers, f.listErr
}

func (f *fakeAPI) InspectContainer(_ context.Context, id string) (Inspect, error) {
	f.inspectIDs = append(f.inspectIDs, id)
	return f.inspect, f.inspectErr
}

func (f *fakeAPI) StopContainer(_ context.Context, id string) error {
	f.stoppedIDs = append(f.stoppedIDs, id)
	return f.stopErr
}

func fixtureContainers(t *testing.T) []Container {
	t.Helper()
	var cs []Container
	if err := json.Unmarshal(fixture(t, "containers.json"), &cs); err != nil {
		t.Fatal(err)
	}
	return cs
}

func fixtureInspect(t *testing.T) Inspect {
	t.Helper()
	var in Inspect
	if err := json.Unmarshal(fixture(t, "inspect.json"), &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func listener(port uint16, protocol socket.Protocol, addr string) socket.Socket {
	return socket.Socket{Port: port, Protocol: protocol, Addr: netip.MustParseAddr(addr), State: socket.Listen}
}

// publishing returns a container that publishes 5432/tcp on each of ips.
func publishing(ips ...string) []Container {
	c := Container{ID: "c1", Names: []string{"/db"}, Image: "postgres:16"}
	for _, ip := range ips {
		c.Ports = append(c.Ports, Port{IP: ip, PrivatePort: 5432, PublicPort: 5432, Type: "tcp"})
	}
	return []Container{c}
}

func newTestDetector(api API) *Detector {
	d := New(DockerEngine, api)
	d.now = func() time.Time { return time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC) }
	return d
}

func detail(details []detect.Detail, key string) string {
	for _, d := range details {
		if d.Key == key {
			return d.Value
		}
	}
	return ""
}

func TestDetector_MatchesPublicPortAndProtocol(t *testing.T) {
	tests := []struct {
		name  string
		sock  socket.Socket
		match bool
		title string
	}{
		{"tcp published", listener(8125, socket.TCP, "0.0.0.0"), true, `Docker container "pw-test" (nginx:1.27)`},
		{"udp published", listener(5353, socket.UDP, "0.0.0.0"), true, `Docker container "pw-test" (nginx:1.27)`},
		{"wrong protocol", listener(8125, socket.UDP, "0.0.0.0"), false, ""},
		{"private port only", listener(80, socket.TCP, "0.0.0.0"), false, ""},
		{"unrelated port", listener(9999, socket.TCP, "0.0.0.0"), false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeAPI{containers: fixtureContainers(t), inspect: fixtureInspect(t)}

			got, ok := newTestDetector(api).Detect(context.Background(), tt.sock, nil)

			if ok != tt.match {
				t.Fatalf("Detect() ok = %v, want %v", ok, tt.match)
			}
			if ok && got.Title != tt.title {
				t.Errorf("Title = %q, want %q", got.Title, tt.title)
			}
		})
	}
}

func TestDetector_MatchesPublishedAddress(t *testing.T) {
	// The default "-p 5432:5432" is reported once per address family.
	dualStack := []string{"0.0.0.0", "::"}
	tests := []struct {
		name      string
		published []string
		sockAddr  string
		match     bool
	}{
		{"same specific address", []string{"127.0.0.2"}, "127.0.0.2", true},
		{"same port on another address", []string{"127.0.0.2"}, "127.0.0.1", false},
		{"same specific IPv6 address", []string{"::1"}, "::1", true},
		{"other IPv6 address", []string{"fd00::1"}, "::1", false},
		{"loopback of the other family", []string{"127.0.0.1"}, "::1", false},
		{"IPv4-mapped form of the address", []string{"127.0.0.1"}, "::ffff:127.0.0.1", true},
		{"zoned socket address", []string{"fe80::1"}, "fe80::1%lo0", true},

		{"dual-stack on IPv4 wildcard socket", dualStack, "0.0.0.0", true},
		{"dual-stack on IPv6 wildcard socket", dualStack, "::", true},
		// lsof reports every wildcard as 0.0.0.0, whatever its family.
		{"IPv6 wildcard publication, IPv4 wildcard socket", []string{"::"}, "0.0.0.0", true},
		// A dual-stack listener can show up as :: only.
		{"IPv4 wildcard publication, IPv6 wildcard socket", []string{"0.0.0.0"}, "::", true},
		{"no address means wildcard", []string{""}, "0.0.0.0", true},

		{"wildcard publication, IPv4 loopback socket", dualStack, "127.0.0.1", false},
		{"wildcard publication, IPv6 loopback socket", dualStack, "::1", false},
		{"specific publication, wildcard socket", []string{"127.0.0.1"}, "0.0.0.0", false},
		{"unreadable published address", []string{"nonsense"}, "127.0.0.1", false},

		{"second publication matches", []string{"127.0.0.2", "127.0.0.3"}, "127.0.0.3", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeAPI{containers: publishing(tt.published...)}

			_, ok := newTestDetector(api).Detect(context.Background(), listener(5432, socket.TCP, tt.sockAddr), nil)

			if ok != tt.match {
				t.Errorf("Detect() ok = %v, want %v (published %q, socket %s)", ok, tt.match, tt.published, tt.sockAddr)
			}
		})
	}
}

func TestDetector_PicksContainerByAddress(t *testing.T) {
	first, second := publishing("127.0.0.2")[0], publishing("127.0.0.3")[0]
	second.ID, second.Names = "c2", []string{"/other-db"}
	api := &fakeAPI{containers: []Container{first, second}}

	got, ok := newTestDetector(api).Detect(context.Background(), listener(5432, socket.TCP, "127.0.0.3"), nil)

	if !ok || got.Terminator.Describe() != "docker stop other-db" {
		t.Errorf("Detect() = %v, %v, want the container published on 127.0.0.3", got, ok)
	}
}

// Under Docker Desktop (likewise Colima and OrbStack) the listener belongs to
// a VM helper that binds the published address, so a local process on another
// address of the same port must not be taken for the container.
func TestDetector_DockerDesktop(t *testing.T) {
	helper := &proc.Process{PID: 700, Name: "com.docker.backend"}
	local := &proc.Process{PID: 812, Name: "postgres"}
	api := &fakeAPI{containers: publishing("0.0.0.0", "::")}
	chain := detect.Chain(newTestDetector(api), detect.Generic())

	tests := []struct {
		name   string
		addr   string
		p      *proc.Process
		source detect.Source
	}{
		{"helper listening for the container", "0.0.0.0", helper, detect.SourceDocker},
		{"local server on IPv4 loopback", "127.0.0.1", local, detect.SourceProcess},
		{"local server on IPv6 loopback", "::1", local, detect.SourceProcess},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := chain.Detect(context.Background(), listener(5432, socket.TCP, tt.addr), tt.p)

			if !ok || got.Source != tt.source {
				t.Errorf("Detect() = %v, %v, want source %q", got, ok, tt.source)
			}
		})
	}
}

// Some setups (LAN exposure switched off, no admin rights, default Lima
// forwarding) make the VM helper bind loopback although the container is
// published on all interfaces. Taking the helper for a plain process would
// offer to signal the Docker VM.
func TestDetector_HelperOnLoopbackForWildcardPublication(t *testing.T) {
	named := func(name string, cmdline ...string) *proc.Process {
		return &proc.Process{PID: 700, Name: name, Cmdline: cmdline}
	}
	const mux = "/Users/dev/.colima/_lima/colima/ssh.sock [mux]"
	wildcard := []string{"0.0.0.0", "::"}
	tests := []struct {
		name      string
		published []string
		addr      string
		p         *proc.Process
		match     bool
	}{
		{"Docker Desktop", wildcard, "127.0.0.1", named("com.docker.backend"), true},
		{"Docker Desktop on IPv6 loopback", wildcard, "::1", named("com.docker.backend"), true},
		// Linux truncates the process name to 15 characters.
		{"truncated name", wildcard, "127.0.0.1", named("com.docker.back", "/opt/docker-desktop/bin/com.docker.backend"), true},
		{"VPNKit", wildcard, "127.0.0.1", named("com.docker.vpnkit"), true},
		{"OrbStack", wildcard, "127.0.0.1", named("OrbStack Helper"), true},
		{"Lima", wildcard, "127.0.0.1", named("limactl"), true},
		{"Lima ssh mux on macOS", wildcard, "127.0.0.1", named("ssh.sock [mux]", "ssh: "+mux), true},
		{"Lima ssh mux on Linux", wildcard, "127.0.0.1", named("ssh", "ssh: /home/dev/.lima/default/ssh.sock [mux]"), true},
		{"Rancher Desktop ssh mux", wildcard, "127.0.0.1", named("ssh", "ssh: /Users/dev/Library/Application Support/rancher-desktop/lima/0/ssh.sock [mux]"), true},

		{"local server", wildcard, "127.0.0.1", named("postgres", "postgres", "-D", "/var/lib/postgres"), false},
		{"own ssh tunnel", wildcard, "127.0.0.1", named("ssh", "ssh", "-L", "5432:db:5432", "lima-host"), false},
		{"own ssh mux", wildcard, "127.0.0.1", named("ssh", "ssh: /Users/dev/.ssh/cm-db [mux]"), false},
		{"owner not visible", wildcard, "127.0.0.1", nil, false},
		{"helper on a network address", wildcard, "192.168.1.10", named("com.docker.backend"), false},
		{"helper on another address than the specific publication", []string{"127.0.0.2"}, "127.0.0.1", named("com.docker.backend"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeAPI{containers: publishing(tt.published...)}

			_, ok := newTestDetector(api).Detect(context.Background(), listener(5432, socket.TCP, tt.addr), tt.p)

			if ok != tt.match {
				t.Errorf("Detect() ok = %v, want %v (published %q, socket %s)", ok, tt.match, tt.published, tt.addr)
			}
		})
	}
}

func TestDetector_ExplanationDetails(t *testing.T) {
	api := &fakeAPI{containers: fixtureContainers(t), inspect: fixtureInspect(t)}

	got, ok := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !ok {
		t.Fatal("Detect() did not match")
	}
	if got.Source != "docker" {
		t.Errorf("Source = %q, want docker", got.Source)
	}
	if m := detail(got.Details, "Mapping"); m != "8125→80" {
		t.Errorf("Mapping = %q, want 8125→80", m)
	}
	if u := detail(got.Details, "Uptime"); u != "2d 23h" {
		t.Errorf("Uptime = %q, want 2d 23h", u)
	}
	if p := detail(got.Details, "Restart policy"); p != "unless-stopped" {
		t.Errorf("Restart policy = %q, want unless-stopped", p)
	}
	if len(got.Hints) != 1 || !strings.Contains(got.Hints[0], "unless-stopped") {
		t.Errorf("Hints = %v, want one hint naming the restart policy", got.Hints)
	}
	if got.Terminator == nil || got.Terminator.Describe() != "docker stop pw-test" {
		t.Errorf("Terminator = %v, want docker stop pw-test", got.Terminator)
	}
}

func TestDetector_RestartPolicyHint(t *testing.T) {
	tests := []struct {
		policy   string
		wantHint bool
		wantRow  bool
	}{
		{"always", true, true},
		{"unless-stopped", true, true},
		{"on-failure", false, true},
		{"no", false, false},
		{"", false, false},
	}
	for _, tt := range tests {
		t.Run("policy "+tt.policy, func(t *testing.T) {
			in := fixtureInspect(t)
			in.HostConfig.RestartPolicy.Name = tt.policy
			api := &fakeAPI{containers: fixtureContainers(t), inspect: in}

			got, _ := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

			if hasHint := len(got.Hints) > 0; hasHint != tt.wantHint {
				t.Errorf("hint present = %v, want %v", hasHint, tt.wantHint)
			}
			if hasRow := detail(got.Details, "Restart policy") != ""; hasRow != tt.wantRow {
				t.Errorf("restart policy row present = %v, want %v", hasRow, tt.wantRow)
			}
		})
	}
}

func TestDetector_InspectFailureStillExplains(t *testing.T) {
	api := &fakeAPI{containers: fixtureContainers(t), inspectErr: errors.New("boom")}

	got, ok := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !ok || got.Terminator == nil {
		t.Fatalf("Detect() = %v, %v, want a match with a Terminator despite the failed inspect", got, ok)
	}
	if detail(got.Details, "Mapping") == "" {
		t.Error("Mapping is missing")
	}
	if len(got.Hints) != 0 {
		t.Errorf("Hints = %v, want none when the restart policy is unknown", got.Hints)
	}
}

func TestDetector_FetchesContainerListOnce(t *testing.T) {
	api := &fakeAPI{containers: fixtureContainers(t), inspect: fixtureInspect(t)}
	d := newTestDetector(api)

	for _, port := range []uint16{8125, 5432, 9999, 8125} {
		d.Detect(context.Background(), listener(port, socket.TCP, "0.0.0.0"), nil)
	}

	if api.listCalls != 1 {
		t.Errorf("container list fetched %d times, want 1", api.listCalls)
	}
}

func TestDetector_FailedListIsNotRetried(t *testing.T) {
	api := &fakeAPI{listErr: errors.New("daemon down")}
	d := newTestDetector(api)

	for range 3 {
		if _, ok := d.Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil); ok {
			t.Fatal("Detect() matched although the daemon is unreachable")
		}
	}

	if api.listCalls != 1 {
		t.Errorf("container list fetched %d times after a failure, want 1", api.listCalls)
	}
}

func TestDetector_SilentFallbackOnHangingDaemon(t *testing.T) {
	release := make(chan struct{})
	sock := startDaemon(t, httpBlock(release))
	t.Cleanup(func() { close(release) })
	c := NewClient(sock)
	c.readTimeout = 100 * time.Millisecond

	start := time.Now()
	_, ok := New(DockerEngine, c).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if ok {
		t.Error("Detect() matched against a hanging daemon")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("Detect() did not give up promptly")
	}
}

func TestDetector_CleansExternalStrings(t *testing.T) {
	cs := fixtureContainers(t)
	cs[0].Names = []string{"/evil\x1b[2Jname"}
	cs[0].Image = "img\x07\r\nspoof"
	in := fixtureInspect(t)
	in.HostConfig.RestartPolicy.Name = "always\x1b[0m"
	api := &fakeAPI{containers: cs, inspect: in}

	got, _ := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	var all []string
	all = append(all, got.Title, got.Terminator.Describe())
	all = append(all, got.Hints...)
	for _, d := range got.Details {
		all = append(all, d.Key, d.Value)
	}
	for _, s := range all {
		if strings.ContainsAny(s, "\x1b\x07\r\n") {
			t.Errorf("output %q still contains a control character", s)
		}
	}
}

func TestDetector_NameFallsBackToShortID(t *testing.T) {
	cs := fixtureContainers(t)
	cs[0].Names = nil
	api := &fakeAPI{containers: cs, inspect: fixtureInspect(t)}

	got, _ := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !strings.Contains(got.Title, "a1b2c3d4e5f6") {
		t.Errorf("Title = %q, want the short container id", got.Title)
	}
}

func TestTerminator_PostsStop(t *testing.T) {
	api := &fakeAPI{containers: fixtureContainers(t), inspect: fixtureInspect(t)}
	got, _ := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if err := got.Terminator.Terminate(context.Background()); err != nil {
		t.Fatalf("Terminate error: %v", err)
	}

	want := "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
	if len(api.stoppedIDs) != 1 || api.stoppedIDs[0] != want {
		t.Errorf("stopped %v, want [%s]", api.stoppedIDs, want)
	}
}

func TestTerminator_PropagatesError(t *testing.T) {
	api := &fakeAPI{containers: fixtureContainers(t), inspect: fixtureInspect(t), stopErr: errors.New("denied")}
	got, _ := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	err := got.Terminator.Terminate(context.Background())

	if err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "pw-test") {
		t.Errorf("Terminate error = %v, want it to wrap the cause and name the container", err)
	}
}

func TestDetector_TriesNextDaemonWhenOneDoesNotAnswer(t *testing.T) {
	dead := &fakeAPI{listErr: errors.New("connection refused")}
	alive := &fakeAPI{containers: fixtureContainers(t), inspect: fixtureInspect(t)}

	got, ok := New(DockerEngine, dead, alive).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !ok {
		t.Fatal("Detect() did not match through the second daemon")
	}
	if err := got.Terminator.Terminate(context.Background()); err != nil {
		t.Fatalf("Terminate error: %v", err)
	}
	if len(alive.stoppedIDs) != 1 || len(dead.stoppedIDs) != 0 || len(dead.inspectIDs) != 0 {
		t.Errorf("wrong daemon used: alive stopped %v, dead stopped %v, inspected %v", alive.stoppedIDs, dead.stoppedIDs, dead.inspectIDs)
	}
}

func TestDetector_PreferredDaemonWinsForAPortBothPublish(t *testing.T) {
	first := &fakeAPI{containers: fixtureContainers(t)}
	second := &fakeAPI{containers: fixtureContainers(t)}

	got, ok := New(DockerEngine, first, second).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !ok {
		t.Fatal("Detect() did not match")
	}
	if err := got.Terminator.Terminate(context.Background()); err != nil {
		t.Fatalf("Terminate error: %v", err)
	}
	if len(first.stoppedIDs) != 1 || len(second.stoppedIDs) != 0 {
		t.Errorf("stopped by first %v, by second %v, want only the preferred daemon", first.stoppedIDs, second.stoppedIDs)
	}
}

// A socket that answers first, for example DOCKER_HOST leading to Podman, must
// not hide the containers of the daemons behind the other sockets.
func TestDetector_AsksFurtherDaemonsForOtherPorts(t *testing.T) {
	first := &fakeAPI{containers: publishing("0.0.0.0")}
	second := &fakeAPI{containers: fixtureContainers(t)}

	_, ok := New(DockerEngine, first, second).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !ok {
		t.Error("Detect() did not find a port that only the second daemon publishes")
	}
}

func TestDetector_HangingDaemonsAreAskedAtOnce(t *testing.T) {
	release := make(chan struct{})
	first := startDaemon(t, httpBlock(release))
	second := startDaemon(t, httpBlock(release))
	answering := startDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixture(t, "containers.json"))
	}))
	t.Cleanup(func() { close(release) })
	client := func(path string) API {
		c := NewClient(path)
		c.readTimeout = 500 * time.Millisecond
		return c
	}
	d := New(DockerEngine, client(first), client(second), client(answering))

	start := time.Now()
	_, ok := d.Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil)

	if !ok {
		t.Fatal("Detect() did not reach the answering daemon")
	}
	// One after the other the two hanging daemons would take 1 s.
	if elapsed := time.Since(start); elapsed > 950*time.Millisecond {
		t.Errorf("Detect() took %v, want about one read timeout", elapsed)
	}
}

func TestDetector_NoDaemonNeverMatches(t *testing.T) {
	if _, ok := New(DockerEngine).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), nil); ok {
		t.Error("Detect() matched without any daemon")
	}
}

// httpBlock returns a handler that never answers until release is closed.
func httpBlock(release <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release })
}

func TestDetector_HostProcessFactsAreLabelledAsHost(t *testing.T) {
	inspect := fixtureInspect(t)
	api := &fakeAPI{containers: fixtureContainers(t), inspect: inspect}
	owner := &proc.Process{
		PID: 900, Name: "docker-proxy", Cmdline: []string{"docker-proxy", "-host-port", "8125"}, User: "root",
		Cwd: "/", Started: inspect.State.StartedAt.Add(-time.Hour), Ancestors: []proc.Ancestor{{PID: 1, Name: "systemd"}},
	}

	got, ok := newTestDetector(api).Detect(context.Background(), listener(8125, socket.TCP, "0.0.0.0"), owner)

	if !ok {
		t.Fatal("Detect() did not match")
	}
	want := map[string]string{
		"Host command":    "docker-proxy -host-port 8125",
		"Host user":       "root",
		"Host cwd":        "/",
		"Host started by": "docker-proxy ← systemd",
		"Since":           inspect.State.StartedAt.Local().Format("2006-01-02 15:04"),
		"Command":         "",
		"User":            "",
	}
	for k, v := range want {
		if g := detail(got.Details, k); g != v {
			t.Errorf("detail %q = %q, want %q", k, g, v)
		}
	}
}
