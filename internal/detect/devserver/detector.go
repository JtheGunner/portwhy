// Package devserver recognises development servers from their command line and
// working directory, and names the project and Git branch they run from. It
// only reads files; it never runs git or anything from the project.
package devserver

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/socket"
	"github.com/JtheGunner/portwhy/internal/textutil"
)

type detector struct {
	process detect.Detector
	files   FileSystem
	home    string
}

// New returns a detector for development servers. The explanation of process,
// normally the generic detector, supplies the process facts and the way to stop
// it. A repository in home does not count as a project.
func New(process detect.Detector, files FileSystem, home string) detect.Detector {
	return detector{process: process, files: files, home: canonicalDir(home)}
}

// canonicalDir spells dir the way the working directory of a process is
// reported: clean and with symlinks resolved. A directory that cannot be
// resolved is only cleaned.
func canonicalDir(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return filepath.Clean(dir)
}

// Detect implements detect.Detector.
func (d detector) Detect(ctx context.Context, s socket.Socket, p *proc.Process) (*detect.Explanation, bool) {
	if p == nil {
		return nil, false
	}
	m, ok := matchCommandLine(p.Cmdline)
	if !ok || (m.needsRailsMarkers && !d.isRailsApp(p.Cwd)) {
		return nil, false
	}
	if m.projectRouter != "" && !d.isArtisanRouter(p.Cwd, m.projectRouter) {
		return nil, false
	}
	e, ok := d.process.Detect(ctx, s, p)
	if !ok {
		return nil, false
	}

	project, inRepository := d.projectDir(p.Cwd, m)
	e.Title, e.TitleNamesCause = m.name, true
	e.Details = append(e.Details, detect.Detail{Key: "Framework", Value: m.name})
	if project == "" {
		return e, true
	}
	e.Title = fmt.Sprintf("%s \"%s\"", m.name, textutil.Clean(filepath.Base(project)))
	e.Details = append(e.Details, detect.Detail{Key: "Project", Value: textutil.Clean(project)})
	if inRepository {
		if branch := d.branch(project); branch != "" {
			e.Details = append(e.Details, detect.Detail{Key: "Branch", Value: textutil.Clean(branch)})
		}
	}
	return e, true
}
