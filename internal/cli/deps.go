package cli

import (
	"io"
	"os"
	"runtime"
	"slices"

	"golang.org/x/term"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/detect/devserver"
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
	// Stdin. Prompts need both and StderrIsTTY: the prompt goes to Stderr,
	// the explanation it asks about to Stdout.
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
	// Trace receives one line per port check and per stop while --kill runs;
	// nil writes nothing. DefaultDeps fills it from PORTWHY_TRACE.
	Trace io.Writer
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

// newDetector builds the detector chain for the daemon sockets on this
// machine, the platform detectors, development servers and the fallback.
func newDetector(fallback detect.Detector, platform ...detect.Detector) detect.Detector {
	// A missing home directory drops the per-user socket candidates and lets a
	// repository in home count as a project.
	home, _ := os.UserHomeDir()
	env := docker.SocketEnv{GOOS: runtime.GOOS, Getenv: os.Getenv, UID: os.Getuid(), Home: home}
	apis := map[docker.Engine][]docker.API{}
	for _, e := range docker.FindEndpoints(env, docker.IsSocket, docker.ResolvePath) {
		apis[e.Engine] = append(apis[e.Engine], docker.NewClient(e.Path))
	}
	containers := docker.New(docker.DockerEngine, apis[docker.DockerEngine]...).With(docker.PodmanEngine, apis[docker.PodmanEngine]...)
	return chainDetectors([]detect.Detector{containers}, home, fallback, platform...)
}

// chainDetectors orders the detectors: containers first (Docker, then Podman),
// because under Docker Desktop, Colima, OrbStack and Podman Machine the
// listening process is a VM helper that says nothing about the container; then
// the guard that keeps such a helper from being stopped; then the platform
// detectors, development servers and the fallback.
func chainDetectors(containers []detect.Detector, home string, fallback detect.Detector, platform ...detect.Detector) detect.Detector {
	chain := append(slices.Clone(containers), docker.GuardHelpers(fallback))
	chain = append(chain, platform...)
	// A development server is a plain process that fallback describes further.
	chain = append(chain, devserver.New(fallback, devserver.OSFileSystem{}, home))
	return detect.Chain(append(chain, fallback)...)
}
