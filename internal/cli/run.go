package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/detect/docker"
	"github.com/JtheGunner/portwhy/internal/kill"
	"github.com/JtheGunner/portwhy/internal/portspec"
	"github.com/JtheGunner/portwhy/internal/render"
	"github.com/JtheGunner/portwhy/internal/report"
	"github.com/JtheGunner/portwhy/internal/socket"
	"github.com/JtheGunner/portwhy/internal/textutil"
)

// Exit codes. When several apply, the highest precedence wins:
// 130 > 2 > 3 > 0 > 1.
const (
	exitBusy        = 0
	exitAllFree     = 1
	exitError       = 2
	exitKillFailure = 3
	// exitInterrupted follows the shell convention of 128 + SIGINT.
	exitInterrupted = 130
)

const interruptedMessage = "portwhy: interrupted; no further signals sent"

const stdoutRedirectedDetail = "stdout is redirected so the explanation is not on screen; run without redirection or use --yes"

// Flags are the command line options.
type Flags struct {
	JSON bool
	// Plain prints one tab-separated line per socket for grep and awk.
	Plain   bool
	NoColor bool
	Kill    bool
	Yes     bool
	Force   bool
	DryRun  bool
	Wide    bool
	// Expanded switches the overview of all ports to the airy layout.
	Expanded bool
	// Source limits the listing, and with Kill the stop, to ports whose owner
	// is one of these sources (docker, podman, systemd, launchd, process).
	Source []string
}

// Run explains the given port arguments and returns the process exit code.
func Run(ctx context.Context, d Deps, args []string, flags Flags) int {
	ports, err := portspec.Parse(args)
	if err != nil {
		return fail(d, err)
	}
	if flags.Plain && flags.JSON {
		return fail(d, errors.New("--plain and --json cannot be combined"))
	}
	if flags.Yes && !flags.Kill {
		return fail(d, errors.New("--yes requires --kill"))
	}
	if flags.Force && !flags.Kill {
		return fail(d, errors.New("--force requires --kill"))
	}
	if flags.DryRun && !flags.Kill {
		return fail(d, errors.New("--dry-run requires --kill"))
	}

	svc := report.Service{Sockets: d.Sockets, Procs: d.Procs, Detector: d.Detector}
	reports, err := svc.Explain(ctx, ports)
	restricted := errors.Is(err, socket.ErrRestricted)
	if err != nil && !restricted {
		return fail(d, err)
	}
	var warnings []string
	if restricted {
		reports, warnings = dropUnknown(reports, args)
	}
	incomplete := len(warnings) > 0
	available := report.CountSources(reports)
	sources, err := parseSources(flags.Source, available)
	if err != nil {
		return fail(d, err)
	}
	unfiltered := reports
	reports = report.FilterBySource(reports, sources)
	reports = visibleReports(reports, args)
	notes := hiddenNotes(unfiltered, reports, args, sources, incomplete)
	// Before rendering, so the output shows the commands --kill will run.
	reports = withKillOptions(reports, kill.Options{Force: flags.Force})

	if err := write(d, reports, notes, args, flags, sources, available, incomplete); err != nil {
		return fail(d, err)
	}
	for _, warning := range warnings {
		if _, err := fmt.Fprintln(d.Stderr, warning); err != nil {
			return fail(d, err)
		}
	}
	if flags.Kill {
		failed, interrupted := stopAll(ctx, d, reports, flags)
		if interrupted {
			return exitInterrupted
		}
		if failed && !incomplete {
			return exitKillFailure
		}
	}
	if incomplete {
		return exitError
	}
	// Requested ports are free only if nothing listens on them, whatever
	// --source shows. A run without port arguments requests none, so it follows
	// the filtered result.
	occupancy := reports
	if len(args) > 0 {
		occupancy = unfiltered
	}
	if anyBusy(occupancy) {
		return exitBusy
	}
	return exitAllFree
}

const restrictedReason = "macOS hides sockets of other processes when portwhy is started this way (for example from node or a Go program); run it directly from a shell"

// dropUnknown removes the reports without findings from a restricted result,
// because nothing shows that these ports are free. The warnings say what is
// missing; there are none if every requested port was named and found.
func dropUnknown(reports []report.PortReport, args []string) ([]report.PortReport, []string) {
	explicit := explicitPorts(args)
	known := make([]report.PortReport, 0, len(reports))
	found := make(map[uint16]bool, len(reports))
	for _, r := range reports {
		if len(r.Findings) > 0 {
			known = append(known, r)
			found[r.Port] = true
		}
	}

	var warnings []string
	for _, port := range slices.Sorted(maps.Keys(explicit)) {
		if !found[port] {
			warnings = append(warnings, fmt.Sprintf("portwhy: cannot tell whether :%d is free: %s", port, restrictedReason))
		}
	}
	if len(args) == 0 || slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "-") }) {
		warnings = append(warnings, "portwhy: this list is incomplete: "+restrictedReason)
	}
	return known, warnings
}

// withKillOptions returns a copy of reports whose terminators are configured
// with o. The reports passed in are not modified.
func withKillOptions(reports []report.PortReport, o kill.Options) []report.PortReport {
	out := slices.Clone(reports)
	for i := range out {
		out[i].Findings = slices.Clone(out[i].Findings)
		for j, f := range out[i].Findings {
			if t := f.Explanation.Terminator; t != nil {
				out[i].Findings[j].Explanation.Terminator = kill.Configure(t, o)
			}
		}
	}
	return out
}

// stopAll stops the cause of every busy port and reports whether any attempt
// failed. A cause that holds several ports is asked about and stopped once, and
// every port is then judged on its own. Prompts and messages go to stderr so
// JSON on stdout stays intact.
// A declined prompt is the user's choice and not a failure. Once ctx is
// cancelled (Ctrl-C) nothing further is asked or stopped, and interrupted is
// true.
func stopAll(ctx context.Context, d Deps, reports []report.PortReport, flags Flags) (failed, interrupted bool) {
	// A prompt without the explanation on screen would be confirmed blindly.
	promptable := d.StdinIsTTY && d.StderrIsTTY
	explanationHidden := promptable && !d.IsTTY
	opts := kill.Options{
		Yes:         flags.Yes,
		Force:       flags.Force,
		DryRun:      flags.DryRun,
		Interactive: promptable && !explanationHidden,
		In:          d.Stdin,
		Out:         d.Stderr,
	}
	check := portFree(d.Sockets, d.Trace)
	// outcomes holds the result of the one stop attempt per command.
	outcomes := make(map[string]error)
	ropts := textOptions(d, nil, flags, nil)
	ropts.Colors = render.NewColors(d.StderrIsTTY, flags.NoColor)
	counts := map[render.KillOutcome]int{}
	line := func(o render.KillOutcome, port uint16, detail string) {
		counts[o]++
		_, _ = fmt.Fprintln(d.Stderr, render.KillLine(o, port, detail, ropts))
	}
	// Deferred calls run last-in, first-out: the interrupt message below
	// precedes the Result box.
	defer func() {
		if !flags.DryRun && len(counts) > 0 {
			_, _ = fmt.Fprintln(d.Stderr, render.KillSummary(counts, ropts))
		}
	}()
	defer func() {
		// Read at the end so it also covers Ctrl-C during the last stop.
		if ctx.Err() != nil {
			interrupted = true
			_, _ = fmt.Fprintln(d.Stderr, interruptedMessage)
		}
	}()

	for n, r := range reports {
		// With several holders the port stays busy until the last one is
		// stopped, and a failed stop does not matter once the port is free, so
		// failures are judged only after all of them.
		var failures []string
		var stillBusy error
		freed := false
		// seen holds what was already handled or reported for this port.
		seen := make(map[string]bool)
		// A master comes before its workers: stopping it usually ends them,
		// while a stopped worker may be started again.
		for i, f := range report.ParentsFirst(r.Findings) {
			if i > 0 && !flags.DryRun && portIsFree(ctx, check, r.Port) {
				// An earlier stop already freed the port; the remaining findings
				// belong to processes that are gone.
				break
			}
			if ctx.Err() != nil {
				return failed, true
			}
			if f.Blocked != "" {
				// Several findings share one reason; it is reported once.
				key := "blocked:" + f.Blocked
				if seen[key] {
					continue
				}
				seen[key] = true
				reason := textutil.Clean(f.Blocked)
				if flags.DryRun {
					_, _ = fmt.Fprintln(d.Stderr, render.KillLine(render.KillFailed, r.Port, reason, ropts))
					continue
				}
				failures = append(failures, reason)
				continue
			}
			if f.Explanation.Terminator == nil {
				hint := noStopHint(f)
				// Several holders of a port share a hint; it is said once.
				key := "hint:" + hint
				if seen[key] {
					continue
				}
				seen[key] = true
				if flags.DryRun {
					_, _ = fmt.Fprintln(d.Stderr, render.KillLine(render.KillFailed, r.Port, hint, ropts))
					continue
				}
				failures = append(failures, hint)
				continue
			}
			t := f.Explanation.Terminator
			key := causeKey(t)
			if seen[key] {
				continue
			}
			seen[key] = true

			err, attempted := outcomes[key]
			if !attempted {
				o := opts
				// Earlier ports are already dealt with.
				o.Ports = portsStoppedBy(reports[n:], key)
				stopped := time.Now()
				err = kill.Run(ctx, t, r.Port, o, nil)
				outcomes[key] = err
				tracef(d.Trace, "%s stop %s took=%s err=%v",
					stopped.Format(traceTimeLayout), key, time.Since(stopped).Round(time.Millisecond), err)
			}
			if err == nil && !flags.DryRun {
				err = kill.Verify(ctx, r.Port, opts, check)
			}
			if err != nil && ctx.Err() != nil {
				// Aborted, not failed: the port gets no status line.
				return failed, true
			}
			switch {
			case err == nil:
				if !flags.DryRun {
					line(render.KillStopped, r.Port, "")
					freed = true
				}
			case errors.Is(err, kill.ErrDeclined):
				line(render.KillDeclined, r.Port, "")
			case errors.Is(err, kill.ErrNotInteractive) && explanationHidden:
				// Every holder of the port meets this; it is said once.
				if !slices.Contains(failures, stdoutRedirectedDetail) {
					failures = append(failures, stdoutRedirectedDetail)
				}
			case errors.Is(err, kill.ErrStillBusy):
				stillBusy = err
			default:
				failures = append(failures, err.Error())
			}
		}
		// The port is checked even after a successful stop, because something
		// may have taken it again since.
		if stillBusy == nil && len(failures) == 0 {
			continue
		}
		free := portIsFree(ctx, check, r.Port)
		switch {
		case ctx.Err() != nil:
			return failed, true
		case free:
			// The port counts as a whole: it is free, so nothing failed. The
			// errors are still shown.
			for _, failure := range failures {
				_, _ = fmt.Fprintf(d.Stderr, "portwhy: :%d is free, although one stop failed: %s\n", r.Port, textutil.Clean(failure))
			}
			if !freed {
				line(render.KillStopped, r.Port, "")
			}
		default:
			if stillBusy != nil {
				failures = append(failures, stillBusy.Error())
			}
			for _, failure := range failures {
				line(render.KillFailed, r.Port, failure)
			}
			failed = true
		}
	}
	return failed, false
}

// noStopHint says why a finding has no Terminator.
func noStopHint(f report.Finding) string {
	if _, ok := docker.HelperOf(f.Process); ok {
		return "not stopping it: stopping a port forwarding helper can take down the whole container environment"
	}
	return "cannot stop it: the owning process is not visible; try again with sudo"
}

// causeKey identifies what t stops. The description does, unless t says that
// equal descriptions can mean different things.
func causeKey(t kill.Terminator) string {
	if c, ok := t.(interface{ CauseID() string }); ok {
		return c.CauseID()
	}
	return t.Describe()
}

// portsStoppedBy returns the ports held by the cause with this key.
func portsStoppedBy(reports []report.PortReport, cause string) []uint16 {
	var ports []uint16
	for _, r := range reports {
		if slices.ContainsFunc(r.Findings, func(f report.Finding) bool {
			t := f.Explanation.Terminator
			return f.Blocked == "" && t != nil && causeKey(t) == cause
		}) {
			ports = append(ports, r.Port)
		}
	}
	return ports
}

// portIsFree reports whether the port is verifiably free. A failing check
// counts as busy so a stop is never skipped on doubt.
func portIsFree(ctx context.Context, check kill.PortChecker, port uint16) bool {
	free, err := check(ctx, port)
	return err == nil && free
}

// portFree returns a kill.PortChecker that treats any listening socket on the
// port, including one whose owner is not visible, as busy. With a trace writer
// every check leaves one line: when it ran, whether the socket list ("sockets")
// or the system probe ("probe") decided, how long it took and what it found.
func portFree(c socket.Collector, trace io.Writer) kill.PortChecker {
	return func(ctx context.Context, port uint16) (free bool, err error) {
		started, via := time.Now(), "sockets"
		defer func() {
			detail := ""
			if err != nil {
				detail = fmt.Sprintf(" err=%v", err)
			}
			tracef(trace, "%s port %d free=%v via=%s took=%s%s",
				started.Format(traceTimeLayout), port, free, via, time.Since(started).Round(time.Millisecond), detail)
		}()
		sockets, err := c.Sockets(ctx)
		prober, canProbe := c.(socket.PortProber)
		restricted := errors.Is(err, socket.ErrRestricted) && canProbe
		if err != nil && !restricted {
			return false, err
		}
		for _, s := range sockets {
			if s.Port == port && s.State == socket.Listen {
				return false, nil
			}
		}
		if restricted {
			// The holder may be hidden, so only the system can say "free".
			via = "probe"
			return prober.ProbeFree(port)
		}
		return true, nil
	}
}

// write renders the reports, followed by the notes about ports hidden by
// --source. For JSON and plain output the notes go to stderr, so stdout stays
// parseable.
func write(d Deps, reports []report.PortReport, notes, args []string, flags Flags, sources []detect.Source, available []report.SourceCount, incomplete bool) error {
	noteOut := d.Stdout
	var err error
	switch {
	case flags.JSON:
		noteOut, err = d.Stderr, render.JSON(d.Stdout, reports)
	case flags.Plain:
		noteOut, err = d.Stderr, render.Plain(d.Stdout, reports)
	case len(reports) > 0:
		err = render.Text(d.Stdout, reports, textOptions(d, args, flags, available))
	case len(notes) == 0 && !incomplete:
		_, err = fmt.Fprintln(d.Stdout, noBusyPortsMessage(sources))
	}
	if err != nil {
		return err
	}
	for _, note := range notes {
		if _, err := fmt.Fprintln(noteOut, note); err != nil {
			return err
		}
	}
	return nil
}

// hiddenNotes describes the requested ports that are busy but missing from
// shown because --source filtered them out: one line per port named on its own,
// plus one summary line for the other hidden ports if nothing at all is shown.
// It returns nothing without port arguments.
func hiddenNotes(unfiltered, shown []report.PortReport, args []string, sources []detect.Source, incomplete bool) []string {
	if len(args) == 0 {
		return nil
	}
	isShown := make(map[uint16]bool, len(shown))
	for _, r := range shown {
		isShown[r.Port] = true
	}
	explicit := explicitPorts(args)
	var notes []string
	hasUnnoted := false
	for _, r := range unfiltered {
		if len(r.Findings) == 0 || isShown[r.Port] {
			continue
		}
		if !explicit[r.Port] {
			hasUnnoted = true
			continue
		}
		notes = append(notes, fmt.Sprintf(":%d is busy, but not held by %s.", r.Port, sourceNames(sources)))
	}
	if hasUnnoted && len(shown) == 0 && !incomplete {
		notes = append(notes, fmt.Sprintf("No busy ports from %s; busy ports held by other sources are hidden.", sourceNames(sources)))
	}
	return notes
}

// textOptions are the text layout settings for this run. available are the
// sources found before the --source filter; only the overview of all ports
// names them, as the hint how to filter.
func textOptions(d Deps, args []string, flags Flags, available []report.SourceCount) render.Options {
	opts := render.Options{
		Colors:   render.NewColors(d.IsTTY, flags.NoColor),
		Width:    d.Width,
		Wide:     flags.Wide,
		Overview: overviewMode(args, flags.Kill),
		ASCII:    d.ASCII,
		Expanded: flags.Expanded,
	}
	if len(args) == 0 {
		opts.Sources = available
	}
	return opts
}

// overviewMode reports whether the text output is the grouped overview: for
// no arguments or only ranges. A named port, and every --kill run, gets the
// detailed blocks so the user sees exactly what would be stopped.
func overviewMode(args []string, kill bool) bool {
	if kill {
		return false
	}
	for _, arg := range args {
		if !strings.Contains(arg, "-") {
			return false
		}
	}
	return true
}

func noBusyPortsMessage(sources []detect.Source) string {
	if len(sources) == 0 {
		return "No busy ports."
	}
	return "No busy ports from " + sourceNames(sources) + "."
}

func sourceNames(sources []detect.Source) string {
	names := make([]string, len(sources))
	for i, s := range sources {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}

// knownSources are the values --source accepts. A known source that is not
// currently listening is valid and simply matches nothing.
var knownSources = []detect.Source{
	detect.SourceDocker, detect.SourcePodman, detect.SourceSystemd, detect.SourceLaunchd, detect.SourceProcess,
}

// parseSources validates the --source values, case-insensitively and without
// duplicates. An unknown value is an error that names the sources found now.
func parseSources(values []string, available []report.SourceCount) ([]detect.Source, error) {
	var out []detect.Source
	for _, v := range values {
		s := detect.Source(strings.ToLower(strings.TrimSpace(v)))
		if !slices.Contains(knownSources, s) {
			return nil, fmt.Errorf("unknown source %q; available now: %s", v, availableNames(available))
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

func availableNames(available []report.SourceCount) string {
	if len(available) == 0 {
		return "none"
	}
	names := make([]string, len(available))
	for i, c := range available {
		names[i] = string(c.Source)
	}
	return strings.Join(names, ", ")
}

// visibleReports hides free ports unless they were requested as a single port.
// Ranges and list mode (no arguments) only show busy ports.
func visibleReports(reports []report.PortReport, args []string) []report.PortReport {
	explicit := explicitPorts(args)
	out := make([]report.PortReport, 0, len(reports))
	for _, r := range reports {
		if len(r.Findings) > 0 || explicit[r.Port] {
			out = append(out, r)
		}
	}
	return out
}

// explicitPorts returns the ports named as single ports (not part of a range).
// The arguments are already validated by portspec.Parse.
func explicitPorts(args []string) map[uint16]bool {
	explicit := make(map[uint16]bool)
	for _, arg := range args {
		if strings.Contains(arg, "-") {
			continue
		}
		ports, err := portspec.Parse([]string{arg})
		if err != nil || len(ports) != 1 {
			continue
		}
		explicit[ports[0]] = true
	}
	return explicit
}

func anyBusy(reports []report.PortReport) bool {
	for _, r := range reports {
		if len(r.Findings) > 0 {
			return true
		}
	}
	return false
}

func fail(d Deps, err error) int {
	_, _ = fmt.Fprintln(d.Stderr, "portwhy:", err)
	return exitError
}
