//go:build unix

package execx

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunnerAs_RunsAsTheGivenUser(t *testing.T) {
	uid, gid := os.Getuid(), os.Getgid()
	r := NewRunnerAs(5*time.Second, uid, gid)

	out, err := r.Run(context.Background(), "id", "-u")

	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != strconv.Itoa(uid) {
		t.Errorf("uid = %q, want %d", got, uid)
	}
}

func TestRunnerAs_CannotGainPrivileges(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may switch to any user")
	}
	r := NewRunnerAs(5*time.Second, 0, 0)

	if _, err := r.Run(context.Background(), "id", "-u"); err == nil {
		t.Fatal("Run as uid 0 succeeded for an unprivileged caller")
	}
}
