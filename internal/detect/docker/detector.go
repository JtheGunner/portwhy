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

const shortIDLength = 12

// vmHelpers are the processes that forward published ports out of a Docker VM.
var vmHelpers = []string{
	"com.docker.backend", "com.docker.vpnkit", "vpnkit", // Docker Desktop
	"OrbStack Helper", // OrbStack
	"limactl",         // Lima, Colima, Rancher Desktop
}

// Detector explains a socket whose port a running container publishes. It
// matches on the published port and address, because under Docker Desktop,
// Colima and OrbStack the listener is a VM helper. The owning process only
// matters when such a helper binds loopback (see publishedOn). The container list is fetched at most once per Detector; when the daemon is
// unreachable the Detector never matches, so the next detector in the chain
// takes over.
type Detector struct {
	api API
	now func() time.Time

	once       sync.Once
	containers []Container
}

// New returns a Detector that asks api for the container list.
func New(api API) *Detector {
	return &Detector{api: api, now: time.Now}
}

// Detect implements detect.Detector.
func (d *Detector) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	container, port, ok := d.find(ctx, s, p)
	if !ok {
		return nil, false
	}

	name := containerName(container)
	cleanName := textutil.Clean(name)
	e := &detect.Explanation{
		Source:     detect.SourceDocker,
		Title:      fmt.Sprintf("Docker container %q (%s)", cleanName, textutil.Clean(container.Image)),
		Details:    []detect.Detail{{Key: "Mapping", Value: fmt.Sprintf("%d→%d", port.PublicPort, port.PrivatePort)}},
		Terminator: &terminator{api: d.api, id: container.ID, name: name},
	}

	// The inspect call is best effort: without it the container is still
	// explained and stoppable, only uptime and restart policy are missing.
	if in, err := d.api.InspectContainer(ctx, container.ID); err == nil {
		e.Details = append(e.Details, detect.UptimeDetails(in.State.StartedAt, d.now())...)
		policy := in.HostConfig.RestartPolicy.Name
		if policy != "" && policy != "no" {
			e.Details = append(e.Details, detect.Detail{Key: "Restart policy", Value: textutil.Clean(policy)})
		}
		if policy == "always" || policy == "unless-stopped" {
			e.Hints = append(e.Hints, fmt.Sprintf("restart policy %q: the container comes back after a Docker restart", policy))
		}
	}
	e.Details = append(e.Details, hostDetails(p)...)
	return e, true
}

// hostDetails describes the local process holding the port, which forwards to
// the container and is not part of it. The "Host " prefix keeps its facts apart
// from those of the container. p is nil when the owner is not visible.
func hostDetails(p *proc.Process) []detect.Detail {
	if p == nil {
		return nil
	}
	details := detect.OwnerDetails(*p)
	for i := range details {
		details[i].Key = "Host " + strings.ToLower(details[i].Key)
	}
	return details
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

// isVMHelper reports whether p forwards ports for a Docker VM.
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

// terminator stops a container through the Docker API.
type terminator struct {
	api  API
	id   string
	name string
}

var _ kill.Terminator = (*terminator)(nil)

func (t *terminator) Describe() string {
	return "docker stop " + textutil.Clean(t.name)
}

func (t *terminator) Terminate(ctx context.Context) error {
	if err := t.api.StopContainer(ctx, t.id); err != nil {
		return fmt.Errorf("stop container %q: %w", textutil.Clean(t.name), err)
	}
	return nil
}
