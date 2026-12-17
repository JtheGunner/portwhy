package cli

import (
	"fmt"
	"io"
	"os"
)

// traceEnv names the environment variable that turns on the check trace. Its
// value is a file that every portwhy run appends to.
const traceEnv = "PORTWHY_TRACE"

// openTrace returns the writer for the file named by PORTWHY_TRACE, or nil when
// the variable is unset or the file cannot be opened. The trace only helps to
// find out why a check went wrong, so a failure to write it never stops portwhy;
// it is said once on errOut. The file stays open until the process ends.
func openTrace(getenv func(string) string, errOut io.Writer) io.Writer {
	path := getenv(traceEnv)
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "portwhy: cannot open the %s file: %v\n", traceEnv, err)
		return nil
	}
	return f
}

// tracef writes one line to w; a nil w writes nothing.
func tracef(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, format+"\n", args...)
}

// traceTimeLayout stamps trace lines with the time of day and milliseconds,
// enough to line them up with the output of the test that started portwhy.
const traceTimeLayout = "15:04:05.000"
