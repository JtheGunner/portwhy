package docker

import (
	"context"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

func TestHelperOf(t *testing.T) {
	named := func(name string, cmdline ...string) *proc.Process {
		return &proc.Process{PID: 700, Name: name, Cmdline: cmdline}
	}
	const lima = "Lima (Colima, Rancher Desktop)"
	tests := []struct {
		name    string
		p       *proc.Process
		runtime string
	}{
		{"Docker Desktop", named("com.docker.backend"), "Docker Desktop"},
		{"truncated name", named("com.docker.back", "/opt/docker-desktop/bin/com.docker.backend"), "Docker Desktop"},
		{"VPNKit", named("vpnkit"), "Docker Desktop"},
		{"OrbStack", named("OrbStack Helper"), "OrbStack"},
		{"Lima", named("limactl"), lima},
		{"Lima ssh mux", named("ssh", "ssh: /home/dev/.lima/default/ssh.sock [mux]"), lima},
		{"docker-proxy", named("docker-proxy"), "Docker"},
		{"rootlesskit", named("rootlesskit"), "rootless Docker"},
		{"slirp4netns", named("slirp4netns"), "rootless Docker or Podman"},
		{"rootlessport", named("rootlessport"), "rootless Podman"},
		{"pasta", named("pasta"), "rootless Podman"},
		{"pasta with AVX2", named("pasta.avx2"), "rootless Podman"},
		{"conmon", named("conmon"), "Podman"},
		{"local server", named("postgres", "postgres"), ""},
		{"own ssh tunnel", named("ssh", "ssh", "-L", "5432:db:5432", "host"), ""},
		{"not visible", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := HelperOf(tt.p)

			if ok != (tt.runtime != "") || got.Runtime != tt.runtime {
				t.Errorf("HelperOf() = %+v, %v, want runtime %q", got, ok, tt.runtime)
			}
		})
	}
}

type stoppable struct{}

func (stoppable) Detect(context.Context, socket.Socket, *proc.Process) (*detect.Explanation, bool) {
	return &detect.Explanation{Source: detect.SourceProcess, Title: "x", Terminator: &terminator{}}, true
}

func TestGuardHelpers(t *testing.T) {
	guard := GuardHelpers(stoppable{})
	sk := listener(5432, socket.TCP, "127.0.0.1")

	got, ok := guard.Detect(context.Background(), sk, &proc.Process{PID: 700, Name: "com.docker.backend"})
	if !ok || got.Terminator != nil || got.Title != "x" {
		t.Errorf("Detect(helper) = %+v, %v, want the description without a Terminator", got, ok)
	}

	for name, p := range map[string]*proc.Process{"other process": {PID: 1, Name: "node"}, "not visible": nil} {
		if _, ok := guard.Detect(context.Background(), sk, p); ok {
			t.Errorf("Detect(%s) matched, want it left to the next detector", name)
		}
	}
}
