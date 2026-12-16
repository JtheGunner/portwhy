package docker

import (
	"context"
	"fmt"
	"net/netip"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
	"github.com/JtheGunner/portwhy/internal/textutil"
)

const (
	shortIDLength = 12
	// systemdUnitLabel is set by Podman on containers that a unit runs.
	systemdUnitLabel = "PODMAN_SYSTEMD_UNIT"
)

// vmHelpers are the processes that forward published ports out of a VM.
var vmHelpers = []string{
	"com.docker.backend", "com.docker.vpnkit", "vpnkit", // Docker Desktop
	"OrbStack Helper", // OrbStack
	"limactl",         // Lima, Colima, Rancher Desktop
	"gvproxy",         // Podman Machine
}

// Detector explains a socket whose port a running container publishes. It
// matches on the published port and address, because under Docker Desktop,
// Colima and OrbStack the listener is a VM helper. The owning process only
// matters when such a helper binds loopback (see publishedOn). One Detector asks
// one engine. The container list is fetched at most once per Detector; when the
// daemon is unreachable the Detector never matches, so the next detector in the
// chain takes over.
type Detector struct {
	api API
	now func() time.Time

	once       sync.Once
	containers []Container

	identify sync.Once
	kind     Engine
}

// New returns a Detector that asks api for the container list. implied is the
// engine assumed when the daemon does not say what it is.
func New(api API, implied Engine) *Detector {
	return &Detector{api: api, now: time.Now, kind: implied}
}

// Detect implements detect.Detector.
func (d *Detector) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	container, port, ok := d.find(ctx, s, p)
	if !ok {
		return nil, false
	}

	engine := d.engine(ctx)
	name := containerName(container)
	cleanName := textutil.Clean(name)
	e := &detect.Explanation{
		Source:     engine.Source,
		Title:      fmt.Sprintf("%s container %q (%s)", engine.Title, cleanName, textutil.Clean(container.Image)),
		Details:    []detect.Detail{{Key: "Mapping", Value: fmt.Sprintf("%d→%d", port.PublicPort, port.PrivatePort)}},
		Terminator: &terminator{api: d.api, command: engine.Command, id: container.ID, name: name},
	}

	// The inspect call is best effort: without it the container is still
	// explained and stoppable, only uptime and restart policy are missing.
	if in, err := d.api.InspectContainer(ctx, container.ID); err == nil {
		if started := in.State.StartedAt; !started.IsZero() {
			e.Details = append(e.Details, detect.Detail{Key: "Uptime", Value: detect.FormatUptime(d.now().Sub(started))})
		}
		policy := in.HostConfig.RestartPolicy.Name
		if policy != "" && policy != "no" {
			e.Details = append(e.Details, detect.Detail{Key: "Restart policy", Value: textutil.Clean(policy)})
		}
		if engine == DockerEngine && (policy == "always" || policy == "unless-stopped") {
			e.Hints = append(e.Hints, fmt.Sprintf("restart policy %q: the container comes back after a Docker restart", policy))
		}
	}
	if unit := container.Labels[systemdUnitLabel]; engine == PodmanEngine && unit != "" {
		e.Hints = append(e.Hints, fmt.Sprintf("systemd unit %q manages this container and may start it again; stop the unit to keep it down", textutil.Clean(unit)))
	}
	return e, true
}

// find returns the container publishing the socket's port, protocol and
// address. p is the socket's owner, nil when it is not visible.
func (d *Detector) find(ctx context.Context, s socket.Socket, p *proc.Process) (Container, Port, bool) {
	d.once.Do(func() {
		// A failed fetch leaves the list empty and is not retried: every port
		// of the run then falls through to the next detector at once.
		if cs, err := d.api.ListContainers(ctx); err == nil {
			d.containers = cs
		}
	})
	for _, c := range d.containers {
		for _, port := range c.Ports {
			if port.PublicPort == s.Port && strings.EqualFold(port.Type, string(s.Protocol)) && publishedOn(port.IP, s.Addr, p) {
				return c, port, true
			}
		}
	}
	return Container{}, Port{}, false
}

// publishedOn reports whether a socket bound to addr and owned by owner can be
// the listener of a port published on ip. A specific address only matches
// itself. An empty ip means wildcard.
//
// A wildcard publication matches a wildcard socket, and a loopback socket only
// when a VM helper owns it: some setups forward such a publication to loopback
// only, while any other process there is a server of its own. The wildcard
// families are not told apart: lsof reports both as 0.0.0.0 and a dual-stack
// listener can show up as :: only. In return, a foreign IPv6-only listener on
// :: next to a 0.0.0.0-only publication is attributed to the container.
func publishedOn(ip string, addr netip.Addr, owner *proc.Process) bool {
	published := netip.IPv4Unspecified()
	if ip != "" {
		parsed, err := netip.ParseAddr(ip)
		if err != nil {
			return false
		}
		published = parsed
	}
	addr = addr.Unmap().WithZone("")
	if published.IsUnspecified() {
		return addr.IsUnspecified() || (addr.IsLoopback() && isVMHelper(owner))
	}
	return published.Unmap() == addr
}

// isVMHelper reports whether p forwards ports for a container VM.
func isVMHelper(p *proc.Process) bool {
	if p == nil {
		return false
	}
	// Linux truncates the process name, so the executable is checked too.
	if slices.Contains(vmHelpers, p.Name) || len(p.Cmdline) > 0 && slices.Contains(vmHelpers, path.Base(p.Cmdline[0])) {
		return true
	}
	// Lima forwards through an SSH control master that renames itself to
	// "ssh: <instance directory>/ssh.sock [mux]".
	title := strings.Join(p.Cmdline, " ")
	return strings.HasPrefix(title, "ssh: ") && strings.Contains(title, "lima/") && strings.Contains(title, "/ssh.sock [mux]")
}

// containerName returns the container's first name without the leading slash,
// or its short id when it has none.
func containerName(c Container) string {
	for _, n := range c.Names {
		if name := strings.TrimPrefix(n, "/"); name != "" {
			return name
		}
	}
	if len(c.ID) > shortIDLength {
		return c.ID[:shortIDLength]
	}
	return c.ID
}

// terminator stops a container through the engine API. command only names the
// engine in the description; no CLI is run.
type terminator struct {
	api     API
	command string
	id      string
	name    string
}

var _ kill.Terminator = (*terminator)(nil)

func (t *terminator) Describe() string {
	return t.command + " stop " + textutil.Clean(t.name)
}

func (t *terminator) Terminate(ctx context.Context) error {
	if err := t.api.StopContainer(ctx, t.id); err != nil {
		return fmt.Errorf("stop container %q: %w", textutil.Clean(t.name), err)
	}
	return nil
}
