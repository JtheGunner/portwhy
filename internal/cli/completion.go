package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/JtheGunner/portwhy/internal/portspec"
	"github.com/JtheGunner/portwhy/internal/socket"
	"github.com/JtheGunner/portwhy/internal/textutil"
)

// completeSources suggests the --source values. The flag is comma-separated, so
// the part after the last comma is completed and sources already chosen before
// it are not offered again. The list is static: completing it dynamically would
// run socket detection on every Tab press.
func completeSources(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	chosenPart, current := "", toComplete
	if i := strings.LastIndex(toComplete, ","); i >= 0 {
		chosenPart, current = toComplete[:i+1], toComplete[i+1:]
	}
	chosen := strings.Split(strings.ToLower(chosenPart), ",")

	var suggestions []string
	for _, s := range knownSources {
		name := string(s)
		if slices.Contains(chosen, name) || !strings.HasPrefix(name, strings.ToLower(current)) {
			continue
		}
		suggestions = append(suggestions, chosenPart+name)
	}
	return suggestions, cobra.ShellCompDirectiveNoFileComp
}

const (
	// completionTimeout keeps a Tab press from hanging on a slow port query.
	completionTimeout = time.Second
	// firstHighPort is where Linux starts to hand out ephemeral ports. Ports
	// from here on are only suggested once a digit is typed.
	firstHighPort = 32768
)

// completePortsAndFlags suggests the busy ports and, on an empty word, the
// flags; cobra itself only lists flags after a "-". After "--" every word is a
// port argument, so no flag is offered. File names are never suggested.
func completePortsAndFlags(d Deps) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		suggestions := portSuggestions(cmd.Context(), d, args, toComplete)
		if toComplete == "" && !afterDoubleDash(d.CommandLine) {
			suggestions = append(suggestions, flagSuggestions(cmd)...)
		}
		return suggestions, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder
	}
}

// afterDoubleDash reports whether "--" precedes the word being completed, the
// last one of commandLine. cmd.ArgsLenAtDash cannot tell: cobra parses the
// flags once with a "--" of its own, and that position is never reset.
func afterDoubleDash(commandLine []string) bool {
	return len(commandLine) > 0 && slices.Contains(commandLine[:len(commandLine)-1], "--")
}

// portSuggestions lists the listening ports that start with toComplete and are
// not among args. Without any input only TCP ports below firstHighPort are
// listed. It reads the sockets only, without detecting causes, and suggests
// nothing when they cannot be read.
func portSuggestions(ctx context.Context, d Deps, args []string, toComplete string) []string {
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()

	start := time.Now()
	sockets, err := d.Sockets.Sockets(ctx)
	// A failed query only shows as missing ports, so record it for the shells'
	// completion debug file (BASH_COMP_DEBUG_FILE).
	cobra.CompDebugln(fmt.Sprintf("port query took %s, %d sockets, error: %v",
		time.Since(start).Round(time.Millisecond), len(sockets), err), false)
	if err != nil && !errors.Is(err, socket.ErrRestricted) {
		return nil
	}

	given := givenPorts(args)
	holders := make(map[uint16][]int)
	var pids []int
	for _, s := range sockets {
		hidden := toComplete == "" && (s.Protocol != socket.TCP || s.Port >= firstHighPort)
		if s.State != socket.Listen || hidden || given[s.Port] ||
			!strings.HasPrefix(strconv.Itoa(int(s.Port)), toComplete) {
			continue
		}
		holders[s.Port] = append(holders[s.Port], s.PID)
		if s.PID > 0 && !slices.Contains(pids, s.PID) {
			pids = append(pids, s.PID)
		}
	}

	var names map[int]string
	if d.Names != nil {
		names = d.Names.Names(ctx, pids)
	}
	var suggestions []string
	for _, port := range slices.Sorted(maps.Keys(holders)) {
		number := strconv.Itoa(int(port))
		suggestion := number
		for _, pid := range holders[port] {
			if name := textutil.Clean(names[pid]); name != "" {
				// The port keeps descriptions unique, so zsh does not merge
				// equally named entries into one wide row.
				suggestion += "\t" + name + " (:" + number + ")"
				break
			}
		}
		suggestions = append(suggestions, suggestion)
	}
	return suggestions
}

// givenPorts returns the ports that args already name, ranges included.
// Arguments that are not ports are ignored.
func givenPorts(args []string) map[uint16]bool {
	given := make(map[uint16]bool)
	for _, arg := range args {
		ports, err := portspec.Parse([]string{arg})
		if err != nil {
			continue
		}
		for _, port := range ports {
			given[port] = true
		}
	}
	return given
}

// flagSuggestions lists the long flags that can still be added. A flag already
// given is left out unless it is repeatable.
func flagSuggestions(cmd *cobra.Command) []string {
	var suggestions []string
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		_, repeatable := f.Value.(pflag.SliceValue)
		if f.Hidden || f.Deprecated != "" || (f.Changed && !repeatable) {
			return
		}
		suggestions = append(suggestions, "--"+f.Name+"\t"+f.Usage)
	})
	return suggestions
}
