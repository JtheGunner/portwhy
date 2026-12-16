package cli

import (
	"context"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

type claimingDetector struct{}

func (claimingDetector) Detect(context.Context, socket.Socket, *proc.Process) (*detect.Explanation, bool) {
	return &detect.Explanation{Source: detect.SourceSystemd, Title: "unit"}, true
}

func TestNewDetector_DevServersComeBetweenPlatformAndFallback(t *testing.T) {
	// A TCP host leaves the Docker detector out.
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2375")
	p := &proc.Process{PID: 42, Name: "python3", Cmdline: []string{"python3", "-m", "http.server"}}
	sk := socket.Socket{Port: 8000}

	alone, _ := newDetector(detect.Generic()).Detect(context.Background(), sk, p)
	claimed, _ := newDetector(detect.Generic(), claimingDetector{}).Detect(context.Background(), sk, p)

	if alone.Title != "http.server" {
		t.Errorf("Title = %q, want http.server", alone.Title)
	}
	if claimed.Title != "unit" || len(claimed.Details) != 0 {
		t.Errorf("platform finding was changed: %+v", claimed)
	}
}
