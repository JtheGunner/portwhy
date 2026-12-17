package docker

import (
	"context"
	"fmt"
	"net/netip"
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

// Detector explains a socket whose port a running container publishes. It
// matches on the published port and address, because under Docker Desktop,
// Colima and OrbStack the listener is a VM helper. The owning process only
// matters when such a helper binds loopback (see publishedOn). All daemons are
// asked for their containers, at once and at most once per Detector, and the
// first in order that publishes the port wins. A daemon that does not answer is
// left out; without any match the next detector in the chain takes over.
type Detector struct {
	daemons []*backend
	now     func() time.Time

	once sync.Once
}

// backend is one socket of a container engine and what it told.
type backend struct {
	api        API
	containers []Container

	identify sync.Once
	kind     Engine
}

// New returns a Detector for the daemons behind apis, the preferred one first.
// implied is the engine assumed when a daemon does not say what it is.
func New(implied Engine, apis ...API) *Detector {
	return (&Detector{now: time.Now}).With(implied, apis...)
}

// With adds daemons of another implied engine, preferred less than those
// already there.
func (d *Detector) With(implied Engine, apis ...API) *Detector {
	for _, api := range apis {
		d.daemons = append(d.daemons, &backend{api: api, kind: implied})
	}
	return d
}

// Detect implements detect.Detector.
func (d *Detector) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	from, container, port, ok := d.find(ctx, s, p)
	if !ok {
		return nil, false
	}

	engine := from.engine(ctx)
	name := containerName(container)
	cleanName := textutil.Clean(name)
	e := &detect.Explanation{
		Source:     engine.Source,
		Title:      fmt.Sprintf("%s container %q (%s)", engine.Title, cleanName, textutil.Clean(container.Image)),
		Details:    []detect.Detail{{Key: "Mapping", Value: fmt.Sprintf("%d→%d", port.PublicPort, port.PrivatePort)}},
		Terminator: &terminator{api: from.api, command: engine.Command, id: container.ID, name: name},
	}

	// The inspect call is best effort: without it the container is still
	// explained and stoppable, only uptime and restart policy are missing.
	if in, err := from.api.InspectContainer(ctx, container.ID); err == nil {
		e.Details = append(e.Details, detect.UptimeDetails(in.State.StartedAt, d.now())...)
		policy := in.HostConfig.RestartPolicy.Name
		if policy != "" && policy != "no" {
			e.Details = append(e.Details, detect.Detail{Key: "Restart policy", Value: textutil.Clean(policy)})
		}
		if engine == DockerEngine && (policy == "always" || policy == "unless-stopped") {
			e.Hints = append(e.Hints, fmt.Sprintf("restart policy %q: the container comes back after a Docker restart", policy))
		}
	}
	e.Details = append(e.Details, hostDetails(p)...)
	if unit := container.Labels[systemdUnitLabel]; engine == PodmanEngine && unit != "" {
		e.Hints = append(e.Hints, fmt.Sprintf("systemd unit %q manages this container and may start it again; stop the unit to keep it down", textutil.Clean(unit)))
	}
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

// find returns the container publishing the socket's port, protocol and address,
// and the daemon that has it. p is the socket's owner, nil when it is not
// visible.
func (d *Detector) find(ctx context.Context, s socket.Socket, p *proc.Process) (*backend, Container, Port, bool) {
	// A failed fetch is not retried: every port of the run then falls through
	// to the next detector at once.
	d.once.Do(func() { d.connect(ctx) })
	for _, from := range d.daemons {
		for _, c := range from.containers {
			for _, port := range c.Ports {
				if port.PublicPort == s.Port && strings.EqualFold(port.Type, string(s.Protocol)) && publishedOn(port.IP, s.Addr, p) {
					return from, c, port, true
				}
			}
		}
	}
	return nil, Container{}, Port{}, false
}

// connect asks all daemons at once, so that hanging ones cost one timeout
// rather than one each.
func (d *Detector) connect(ctx context.Context) {
	var wg sync.WaitGroup
	for _, from := range d.daemons {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if containers, err := from.api.ListContainers(ctx); err == nil {
				from.containers = containers
			}
		}()
	}
	wg.Wait()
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
	h, ok := HelperOf(p)
	return ok && h.vm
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

// CauseID tells containers apart: two engines or sockets may each have a
// container of the same name, and both then have the same description.
func (t *terminator) CauseID() string {
	return "container:" + t.id
}

func (t *terminator) Terminate(ctx context.Context) error {
	if err := t.api.StopContainer(ctx, t.id); err != nil {
		return fmt.Errorf("stop container %q: %w", textutil.Clean(t.name), err)
	}
	return nil
}
