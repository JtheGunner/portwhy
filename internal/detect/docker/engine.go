package docker

import (
	"context"
	"strings"

	"github.com/JtheGunner/portwhy/internal/detect"
)

// Engine is the container engine behind a socket, as far as explanations and
// stop commands care.
type Engine struct {
	Source  detect.Source
	Title   string // names the engine in a title, e.g. "Docker"
	Command string // names it in the stop command, e.g. "docker"
}

// The engines that serve the Docker Engine API.
var (
	DockerEngine = Engine{Source: detect.SourceDocker, Title: "Docker", Command: "docker"}
	PodmanEngine = Engine{Source: detect.SourcePodman, Title: "Podman", Command: "podman"}
)

// engine returns the engine behind the socket. Either engine can sit behind any
// socket path (docker.sock and DOCKER_HOST may lead to Podman), so the daemon is
// asked once. When it does not tell, the engine implied by how the socket was
// found stays.
func (d *Detector) engine(ctx context.Context) Engine {
	d.identify.Do(func() {
		v, err := d.api.Version(ctx)
		if err != nil || len(v.Components) == 0 {
			return
		}
		d.kind = DockerEngine
		for _, c := range v.Components {
			if strings.HasPrefix(c.Name, "Podman") {
				d.kind = PodmanEngine
			}
		}
	})
	return d.kind
}
