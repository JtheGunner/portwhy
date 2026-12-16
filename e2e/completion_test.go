//go:build e2e

package e2e

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// bashCompletionPaths are the usual places of the bash-completion package,
// which the generated bash script needs.
var bashCompletionPaths = []string{
	"/usr/share/bash-completion/bash_completion",
	"/opt/homebrew/share/bash-completion/bash_completion",
	"/usr/local/share/bash-completion/bash_completion",
}

// completionDrivers load the script in $SCRIPT and print the candidates for the
// command line "portwhy <word>". zsh can only complete inside its line editor,
// so there _describe, which would display the candidates, prints them instead.
var completionDrivers = map[string]struct {
	args   []string
	script string
}{
	"bash": {[]string{"--norc", "--noprofile", "-c"}, `
source "$BASH_COMPLETION"
type _get_comp_words_by_ref >/dev/null 2>&1 || exit 3
source "$SCRIPT"
compopt() { :; }
COMP_WORDS=(portwhy "$WORD"); COMP_CWORD=1; COMP_LINE="portwhy $WORD"
COMP_POINT=${#COMP_LINE}; COMP_TYPE=63
__start_portwhy portwhy "$WORD" portwhy
printf '%s\n' "${COMPREPLY[@]}"`},
	"zsh": {[]string{"-f", "-c"}, `
compdef() { :; }
_describe() {
	while [[ $1 == -* ]]; do shift; done
	print -rl -- "${(@P)2}"
}
source "$SCRIPT"
words=(portwhy "$WORD"); CURRENT=2
_portwhy`},
	"fish": {[]string{"--no-config", "-c"}, `
source $SCRIPT
complete -C "portwhy $WORD"`},
}

// listenBelow32768 starts a listener on a port that an empty word suggests.
func listenBelow32768(t *testing.T) int {
	t.Helper()
	for port := 23000; port < 23100; port++ {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			continue
		}
		_ = l.Close()
		got, _ := startListenerOn(t, port)
		return got
	}
	t.Fatal("no free port between 23000 and 23099")
	return 0
}

// TestE2E_CompletionInShells presses Tab, as far as a script can, in every
// installed shell.
func TestE2E_CompletionInShells(t *testing.T) {
	port := strconv.Itoa(listenBelow32768(t))

	for name, driver := range completionDrivers {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is not installed", name)
			}
			env := append(os.Environ(), "PATH="+filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
			if name == "bash" {
				found := ""
				for _, path := range bashCompletionPaths {
					if _, err := os.Stat(path); err == nil {
						found = path
						break
					}
				}
				if found == "" {
					t.Skip("bash-completion is not installed")
				}
				env = append(env, "BASH_COMPLETION="+found)
			}
			script, stderr, code := portwhy(t, "completion", name)
			if code != 0 {
				t.Fatalf("completion %s: exit code %d: %s", name, code, stderr)
			}
			// The completion records its port query here, which tells why
			// ports are missing when this test fails.
			debug := filepath.Join(t.TempDir(), "debug")
			env = append(env, "BASH_COMP_DEBUG_FILE="+debug)
			t.Cleanup(func() {
				if !t.Failed() {
					return
				}
				log, err := os.ReadFile(debug)
				t.Logf("completion debug file (read error: %v):\n%s", err, log)
			})

			path := filepath.Join(t.TempDir(), "completion")
			if err := os.WriteFile(path, []byte(script), 0o644); err != nil {
				t.Fatal(err)
			}

			complete := func(word string) string {
				cmd := exec.Command(shell, append(driver.args, driver.script)...)
				cmd.Env = append(env, "SCRIPT="+path, "WORD="+word)
				out, err := cmd.CombinedOutput()
				var exit *exec.ExitError
				// bash-completion 2 refuses the bash 3.2 that macOS ships.
				if name == "bash" && errors.As(err, &exit) && exit.ExitCode() == 3 {
					t.Skip("bash-completion does not load in this bash")
				}
				if err != nil {
					t.Fatalf("complete %q in %s: %v\n%s", word, name, err, out)
				}
				return string(out)
			}

			empty := complete("")
			for _, want := range []string{port, "--expanded", "--kill"} {
				if !strings.Contains(empty, want) {
					t.Errorf("Tab on an empty word: %q missing in\n%s", want, empty)
				}
			}
			if typed := complete(port[:3]); !strings.Contains(typed, port) || strings.Contains(typed, "--kill") {
				t.Errorf("Tab after %q: want the port and no flags, got\n%s", port[:3], typed)
			}
		})
	}
}
