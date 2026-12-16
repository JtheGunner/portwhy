package detect

import (
	"strings"
	"time"

	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/textutil"
)

// startTimeLayout is how a start time is written, in local time.
const startTimeLayout = "2006-01-02 15:04"

// OwnerDetails describes who runs p and how it was started: command line, user,
// working directory and parent chain. Facts that could not be read are left
// out. The values are safe to print.
func OwnerDetails(p proc.Process) []Detail {
	var details []Detail
	for _, d := range []Detail{
		{Key: "Command", Value: strings.Join(p.Cmdline, " ")},
		{Key: "User", Value: p.User},
		{Key: "Cwd", Value: p.Cwd},
		{Key: "Started by", Value: ancestorChain(p)},
	} {
		if d.Value != "" {
			details = append(details, Detail{Key: d.Key, Value: textutil.Clean(d.Value)})
		}
	}
	return details
}

// UptimeDetails describes how long something has been running and since when.
// It returns nil when the start time is unknown.
func UptimeDetails(started, now time.Time) []Detail {
	if started.IsZero() {
		return nil
	}
	return []Detail{
		{Key: "Uptime", Value: FormatUptime(now.Sub(started))},
		{Key: "Since", Value: started.Local().Format(startTimeLayout)},
	}
}
