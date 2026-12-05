package spec

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DirName is the folder in a repo that holds laight's specs.
const DirName = ".laight"

// ErrNoProject means no .laight folder was found from the current directory up.
var ErrNoProject = errors.New("no .laight/ folder here or above; run `laight init` first")

// Project is a repo with a .laight folder.
type Project struct {
	Root string // the folder that contains .laight
	Dir  string // Root/.laight
}

// FindProject walks up from start to the nearest folder that contains .laight/.
func FindProject(start string) (*Project, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return nil, err
	}
	for {
		if fi, err := os.Stat(filepath.Join(dir, DirName)); err == nil && fi.IsDir() {
			return &Project{Root: dir, Dir: filepath.Join(dir, DirName)}, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, ErrNoProject
		}
		dir = parent
	}
}

// Workflows returns the project's workflow files, sorted.
func (p *Project) Workflows() ([]string, error) {
	var files []string
	for _, pat := range []string{"*.yaml", "*.yml"} {
		m, err := filepath.Glob(filepath.Join(p.Dir, "workflows", pat))
		if err != nil {
			return nil, err
		}
		files = append(files, m...)
	}
	sort.Strings(files)
	return files, nil
}

// WorkflowFile finds a workflow by id, which is its file name without extension (validate
// enforces that), or by path.
func (p *Project) WorkflowFile(name string) (string, error) {
	if strings.ContainsAny(name, `/\`) || strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
		if _, err := os.Stat(name); err != nil {
			return "", err
		}
		return name, nil
	}
	files, err := p.Workflows()
	if err != nil {
		return "", err
	}
	var ids []string
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
		if id == name {
			return f, nil
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return "", fmt.Errorf("no workflow %q: .laight/workflows/ is empty", name)
	}
	return "", fmt.Errorf("no workflow %q (workflows: %s)", name, strings.Join(ids, ", "))
}

// Unread warns about config files this laight doesn't read (#107): .laight/laight.yaml and
// <home>/config.yaml configured the inbox's queue, channels and routing, which are parked
// (#67). Nothing reads them, so a setting in one would be silently ignored; they may come
// back with the inbox. home is laight's state folder; empty skips it. Anything at the path
// but plain absence warns: a broken symlink or an unreadable folder is still not read.
func (p *Project) Unread(home string) []Problem {
	files := []string{filepath.Join(p.Dir, "laight.yaml")}
	if home != "" {
		files = append(files, filepath.Join(home, "config.yaml"))
	}
	var probs []Problem
	for _, f := range files {
		if _, err := os.Lstat(f); !errors.Is(err, fs.ErrNotExist) {
			probs = append(probs, Problem{Severity: Warning, File: f,
				Msg: "not read by this laight: the inbox routing it set up is parked, so nothing in it applies; delete it to silence this warning"})
		}
	}
	return probs
}
