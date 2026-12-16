package cli

import (
	"io"
	"os"
	"runtime"

	"golang.org/x/term"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/detect/docker"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
)

// Deps bundles everything Run needs from the outside world, so tests can
// substitute fakes.
type Deps struct {
	Sockets socket.Collector
	Procs   proc.Reader
	// CommandLine holds the arguments portwhy was started with; completion
	// looks for a "--" in them.
	CommandLine []string
	// Names labels the ports that shell completion suggests.
	Names    proc.Namer
	Detector detect.Detector
	Stdout   io.Writer
	Stderr   io.Writer
	Stdin    io.Reader
	// IsTTY reports whether Stdout is a terminal; StdinIsTTY the same for
	// Stdin. Prompts need both.
	IsTTY      bool
	StdinIsTTY bool
	// StderrIsTTY reports whether Stderr is a terminal; the --kill status
	// lines are written there and coloured only for a terminal.
	StderrIsTTY bool
	// Width is the terminal width of Stdout in columns; 0 when Stdout is not a
	// terminal or its size is unknown.
	Width int
	// ASCII selects plain ASCII symbols and line characters instead of
	// Unicode; set from TERM and the locale.
	ASCII bool
	Pid   int
}

// isTerminal reports whether f is attached to a terminal.
func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// terminalWidth returns the width of the terminal f is attached to, or 0 when
// f is not a terminal or its size cannot be read.
func terminalWidth(f *os.File) int {
	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil || width < 0 {
		return 0
	}
	return width
}

// newDetector builds the detector chain: one container detector per engine
// socket (Docker first, then Podman), then the platform detectors in order,
// then fallback. Containers go first because under Docker Desktop, Colima,
// OrbStack and Podman Machine the listening process is a VM helper that says
// nothing about the container.
func newDetector(fallback detect.Detector, platform ...detect.Detector) detect.Detector {
	// A missing home directory only drops the per-user socket candidates.
	home, _ := os.UserHomeDir()
	env := docker.SocketEnv{
		GOOS:          runtime.GOOS,
		DockerHost:    os.Getenv("DOCKER_HOST"),
		ContainerHost: os.Getenv("CONTAINER_HOST"),
		XDGRuntimeDir: os.Getenv("XDG_RUNTIME_DIR"),
		UID:           os.Getuid(),
		Home:          home,
		TmpDir:        os.Getenv("TMPDIR"),
	}
	var chain []detect.Detector
	for _, e := range docker.FindEndpoints(env, docker.IsSocket, docker.ResolvePath) {
		chain = append(chain, docker.New(docker.NewClient(e.Path), e.Engine))
	}
	chain = append(chain, platform...)
	return detect.Chain(append(chain, fallback)...)
}
