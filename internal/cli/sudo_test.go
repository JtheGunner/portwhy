package cli

import "testing"

func TestSudoOwner(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	tests := []struct {
		name     string
		euid     int
		env      map[string]string
		uid, gid int
		ok       bool
	}{
		{"root under sudo", 0, map[string]string{"SUDO_UID": "501", "SUDO_GID": "20"}, 501, 20, true},
		{"not root ignores the variables", 501, map[string]string{"SUDO_UID": "502", "SUDO_GID": "20"}, 0, 0, false},
		{"root login without sudo", 0, map[string]string{}, 0, 0, false},
		{"missing group", 0, map[string]string{"SUDO_UID": "501"}, 0, 0, false},
		{"not a number", 0, map[string]string{"SUDO_UID": "me", "SUDO_GID": "20"}, 0, 0, false},
		{"root as the sudo user", 0, map[string]string{"SUDO_UID": "0", "SUDO_GID": "0"}, 0, 0, false},
		{"negative", 0, map[string]string{"SUDO_UID": "-1", "SUDO_GID": "20"}, 0, 0, false},
		{"trailing text", 0, map[string]string{"SUDO_UID": "501;id", "SUDO_GID": "20"}, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uid, gid, ok := sudoOwner(tt.euid, env(tt.env))
			if uid != tt.uid || gid != tt.gid || ok != tt.ok {
				t.Errorf("sudoOwner = %d, %d, %v, want %d, %d, %v", uid, gid, ok, tt.uid, tt.gid, tt.ok)
			}
		})
	}
}
