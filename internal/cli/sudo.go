package cli

import "strconv"

// sudoOwner returns the user and group that ran sudo, read from SUDO_UID and
// SUDO_GID. It reports false unless portwhy runs as root (euid 0) and both
// values are plain numbers that name a real user and group, so a stray or
// malformed variable never selects another account, and a root login without
// sudo keeps its own scope.
func sudoOwner(euid int, getenv func(string) string) (uid, gid int, ok bool) {
	if euid != 0 {
		return 0, 0, false
	}
	uid, err := strconv.Atoi(getenv("SUDO_UID"))
	if err != nil || uid <= 0 {
		return 0, 0, false
	}
	gid, err = strconv.Atoi(getenv("SUDO_GID"))
	if err != nil || gid <= 0 {
		return 0, 0, false
	}
	return uid, gid, true
}
