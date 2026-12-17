package docker

import (
	"context"
	"path"
	"strings"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// Helper is a process that forwards ports for a container runtime or its VM.
// Stopping it can take down the whole environment, not just one port.
type Helper struct {
	// Runtime names what the helper belongs to.
	Runtime string
	// vm marks the forwarders that may bind loopback for a port published on
	// all interfaces (see publishedOn).
	vm bool
}

const limaRuntime = "Lima (Colima, Rancher Desktop)"

// helpers maps the process name of each known forwarder.
var helpers = map[string]Helper{
	"com.docker.backend": {Runtime: "Docker Desktop", vm: true},
	"com.docker.vpnkit":  {Runtime: "Docker Desktop", vm: true},
	"vpnkit":             {Runtime: "Docker Desktop", vm: true},
	"OrbStack Helper":    {Runtime: "OrbStack", vm: true},
	"limactl":            {Runtime: limaRuntime, vm: true},
	"gvproxy":            {Runtime: "Podman Machine", vm: true},
	"docker-proxy":       {Runtime: "Docker"},
	"rootlesskit":        {Runtime: "rootless Docker"},
	"slirp4netns":        {Runtime: "rootless Docker or Podman"},
	"rootlessport":       {Runtime: "rootless Podman"},
	"pasta":              {Runtime: "rootless Podman"},
	"pasta.avx2":         {Runtime: "rootless Podman"},
	// conmon holds the published ports of rootful Podman containers.
	"conmon": {Runtime: "Podman"},
}

// HelperOf reports whether p is a known forwarding helper. A nil p, an owner
// that is not visible, is not.
func HelperOf(p *proc.Process) (Helper, bool) {
	if p == nil {
		return Helper{}, false
	}
	if h, ok := helpers[p.Name]; ok {
		return h, true
	}
	// Linux truncates the process name, so the executable is checked too.
	if len(p.Cmdline) > 0 {
		if h, ok := helpers[path.Base(p.Cmdline[0])]; ok {
			return h, true
		}
	}
	// Lima forwards through an SSH control master that renames itself to
	// "ssh: <instance directory>/ssh.sock [mux]".
	title := strings.Join(p.Cmdline, " ")
	if strings.HasPrefix(title, "ssh: ") && strings.Contains(title, "lima/") && strings.Contains(title, "/ssh.sock [mux]") {
		return Helper{Runtime: limaRuntime, vm: true}, true
	}
	return Helper{}, false
}

// guard explains forwarding helpers and takes away the way to stop them.
type guard struct {
	describe detect.Detector
}

// GuardHelpers returns a Detector that matches only forwarding helpers. It
// explains them like describe does, but without a Terminator. It belongs in
// front of every detector that would stop a helper or its service.
func GuardHelpers(describe detect.Detector) detect.Detector {
	return guard{describe: describe}
}

// Detect implements detect.Detector.
func (g guard) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	if _, ok := HelperOf(p); !ok {
		return nil, false
	}
	e, ok := g.describe.Detect(ctx, s, p)
	if !ok {
		return nil, false
	}
	e.Terminator = nil
	return e, true
}
