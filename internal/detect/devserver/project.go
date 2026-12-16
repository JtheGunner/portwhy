package devserver

import (
	"encoding/hex"
	"path/filepath"
	"strings"
)

const (
	shortHashLength = 7
	// sha1HexLength and sha256HexLength are the lengths of a Git object name.
	sha1HexLength   = 40
	sha256HexLength = 64
)

// projectDir is the nearest directory at or above cwd that holds ".git", home
// and the file system root aside. Without a repository it is cwd itself. It is
// "" when cwd is unknown or the root.
func (d detector) projectDir(cwd string, m match) (dir string, inRepository bool) {
	if !filepath.IsAbs(cwd) {
		return "", false
	}
	cwd = filepath.Clean(cwd)
	for dir := cwd; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if dir == d.home {
			continue
		}
		if _, err := d.files.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
	}
	if m.servesFromPublic && filepath.Base(cwd) == "public" {
		cwd = filepath.Dir(cwd)
	}
	if cwd == filepath.Dir(cwd) {
		return "", false
	}
	return cwd, false
}

// isArtisanRouter reports whether router is the server.php of the Laravel
// application whose public/ folder is cwd.
func (d detector) isArtisanRouter(cwd, router string) bool {
	if !filepath.IsAbs(cwd) || filepath.Base(cwd) != "public" {
		return false
	}
	app := filepath.Dir(cwd)
	if filepath.Clean(router) != filepath.Join(app, "server.php") {
		return false
	}
	info, err := d.files.Stat(filepath.Join(app, "artisan"))
	return err == nil && info.Mode().IsRegular()
}

// isRailsApp reports whether dir holds the files of a Rails application.
func (d detector) isRailsApp(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	for _, marker := range []string{"config/application.rb", "bin/rails"} {
		info, err := d.files.Stat(filepath.Join(dir, marker))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// branch is the branch checked out in the repository at project, the short
// commit hash when HEAD is detached, or "" when it cannot be read.
func (d detector) branch(project string) string {
	gitDir := filepath.Join(project, ".git")
	info, err := d.files.Stat(gitDir)
	if err != nil {
		return ""
	}
	// A linked worktree or submodule has a file that points to its Git folder.
	if !info.IsDir() {
		content, err := d.files.ReadFile(gitDir)
		if err != nil {
			return ""
		}
		target, ok := strings.CutPrefix(strings.TrimSpace(string(content)), "gitdir: ")
		if !ok {
			return ""
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(project, target)
		}
		gitDir = target
	}
	head, err := d.files.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	return parseHead(string(head))
}

// parseHead returns what the content of a HEAD file names, or "".
func parseHead(content string) string {
	head := strings.TrimSpace(content)
	if name, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		// Repositories with the reftable format keep the branch elsewhere.
		if name == ".invalid" {
			return ""
		}
		return name
	}
	if len(head) != sha1HexLength && len(head) != sha256HexLength {
		return ""
	}
	if _, err := hex.DecodeString(head); err != nil {
		return ""
	}
	return head[:shortHashLength]
}
