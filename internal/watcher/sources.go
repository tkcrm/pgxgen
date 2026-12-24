package watcher

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fsnotify/fsnotify"
	sqlcgen "github.com/tkcrm/pgxgen/internal/codegen/sqlc"
	"github.com/tkcrm/pgxgen/internal/config"
)

// Template paths are fixed by the enabled methods. Query sources can
// be individual files, directories or globs that change membership.
type projectSources struct {
	templates, queries []string
	state              *sourceState
	dirty              bool
	writes             map[string]bool
}

// sqlc derives Go filenames from the selected path. Two input names can
// point to the same target, but removing the first changes the output name.
type sourceFile struct {
	entry, target string
	info          os.FileInfo
}

type sourceState struct {
	dirs    map[string]os.FileInfo
	files   map[string]sourceFile
	entries map[string]bool
	roots   map[string]string
	retry   bool
	failed  string
}

func sourcesFor(ctx context.Context, configPath string, cfg *config.V2Config) (*projectSources, error) {
	base, err := filepath.Abs(filepath.Dir(configPath))
	if err != nil {
		return nil, err
	}
	absolute := func(path string) string {
		if filepath.IsAbs(path) {
			return filepath.Clean(path)
		}
		return filepath.Join(base, path)
	}
	queries, templates := make(map[string]bool), make(map[string]bool)
	for i := range cfg.Schemas {
		schema := &cfg.Schemas[i]
		paths, err := sqlcgen.QuerySources(base, schema)
		if err != nil {
			return nil, fmt.Errorf("schema %q: sqlc: %w", schema.Name, err)
		}
		for _, path := range paths {
			queries[path] = true
		}
		if cfg.Templates == nil || cfg.Templates.CrudDir == "" {
			continue
		}
		for _, table := range schema.Tables {
			if table.Crud == nil {
				continue
			}
			for method := range table.Crud.Methods {
				if method == "delete" && table.SoftDelete != nil {
					method = "soft_delete"
				}
				path := filepath.Join(absolute(cfg.Templates.CrudDir), schema.Engine, method+".sql.tmpl")
				templates[path] = true
			}
		}
	}
	if len(templates)+len(queries) == 0 {
		return nil, nil
	}
	s := &projectSources{templates: slices.Sorted(maps.Keys(templates)), queries: slices.Sorted(maps.Keys(queries)), writes: make(map[string]bool)}
	s.state = s.scan(ctx)
	return s, nil
}

// Keep directory names logical to notice when a missing directory appears,
// a directory is replaced, or a symlink starts pointing somewhere else.
func (state *sourceState) directory(dir string) {
	if state.roots[dir] != "" {
		return
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		state.retry = true
		return
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		state.retry = true
		return
	}
	state.roots[dir] = resolved
	state.dirs[resolved] = info
}

func (state *sourceState) file(path string) {
	parent := state.roots[filepath.Dir(path)]
	if parent == "" {
		return
	}
	entry := filepath.Join(parent, filepath.Base(path))
	resolved := entry
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		// A link target can be edited or replaced outside any watched directory.
		state.retry = true
		info, err = os.Stat(path)
		if err == nil {
			resolved, err = filepath.EvalSymlinks(path)
		}
	}
	if err != nil {
		state.retry = true
		state.failed = path
		return
	}
	state.directory(filepath.Dir(resolved))
	state.files[path] = sourceFile{entry, resolved, info}
	state.entries[entry] = true
}

func (s *projectSources) scan(ctx context.Context) *sourceState {
	state := &sourceState{
		dirs:    make(map[string]os.FileInfo),
		files:   make(map[string]sourceFile),
		entries: make(map[string]bool),
		roots:   make(map[string]string),
	}
	for _, file := range s.templates {
		if ctx.Err() != nil {
			return nil
		}
		state.directory(filepath.Dir(file))
		state.file(file)
	}
	for _, source := range s.queries {
		if ctx.Err() != nil {
			return nil
		}
		if strings.ContainsAny(source, "*?[]") {
			// A new wildcard directory need not have a registered parent.
			state.retry = true
		} else if info, err := os.Stat(source); err == nil && info.IsDir() {
			state.directory(source)
		} else {
			state.directory(filepath.Dir(source))
			state.retry = state.retry || err != nil
		}
		files, err := sqlcgen.QueryFiles("", source)
		if err != nil {
			state.retry = true
			if !errors.Is(err, os.ErrNotExist) {
				state.failed = source
			}
			continue
		}
		for _, file := range files {
			if ctx.Err() != nil {
				return nil
			}
			state.directory(filepath.Dir(file))
			state.file(file)
		}
	}
	return state
}

// Native notifications cover active directories. Only rescan when a
// directory changes or an input needs polling. The event loop owns all
// snapshots and watchers, including while a generation is in flight.
func (w *registrations) sourceEvent(event fsnotify.Event) string {
	if s := w.sources; s != nil && s.state.dirs[filepath.Dir(event.Name)] != nil && event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename|fsnotify.Write) != 0 {
		s.dirty = true
		// Some tools preserve the original size and modification time.
		if event.Op&fsnotify.Write != 0 {
			s.writes[event.Name] = true
		}
	}
	return w.inputs.eventPath(event)
}

// A literal path can differ in case from the directory entry reported
// by fsnotify. Check the file identity before accepting a case alias.
func (s *projectSources) wrote(path string) bool {
	if s.writes[path] {
		return true
	}
	for changed := range s.writes {
		if strings.EqualFold(changed, path) && sameEntry(changed, path) {
			return true
		}
	}
	return false
}

func (s *projectSources) needsScan() bool {
	if s.dirty || s.state.retry {
		return true
	}
	for dir, resolved := range s.state.roots {
		prev := s.state.dirs[resolved]
		if info, err := os.Stat(dir); err != nil || !os.SameFile(prev, info) || !info.ModTime().Equal(prev.ModTime()) {
			return true
		}
	}
	return false
}

func (w *registrations) watchDirs(old *sourceState) {
	state := w.sources.state
	if old != nil {
		for dir := range old.dirs {
			if state.dirs[dir] == nil && w.inputs[dir] == nil {
				_ = w.Remove(dir)
			}
		}
	}
	for dir, info := range state.dirs {
		if old == nil {
			if w.inputs[dir] != nil {
				continue
			}
		} else {
			if prev := old.dirs[dir]; prev != nil && os.SameFile(prev, info) {
				continue
			}
			// A directory at this path can have been replaced even when it
			// is shared with the schema or config watcher.
			w.resetDirectory(dir)
		}
		if err := w.Add(dir); err != nil {
			delete(state.dirs, dir) // retry the native registration too
			state.retry = true
		}
	}
}

// kqueue automatically removes a renamed directory but can retain watches
// for its files under the old names. Release stale file descriptors before
// adding a new directory with those same names. Never drop a subdirectory
// watch: it may still be used by a different input.
func (w *registrations) resetDirectory(dir string) {
	if err := w.Remove(dir); err == nil {
		return
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		if !file.IsDir() && file.Type().IsRegular() {
			_ = w.Remove(filepath.Join(dir, file.Name()))
		}
	}
}

// If the same entry also appears through a different directory, it is
// the set of paths selected by a glob that changed. Report the alias so
// a recent write to its target cannot hide a new package conflict.
func (state *sourceState) membership(path string, file sourceFile) string {
	if state.entries[file.entry] {
		return path
	}
	return file.entry
}

func (w *registrations) sourceChanges(ctx context.Context, record func(string)) string {
	s := w.sources
	if s == nil || !s.needsScan() {
		return ""
	}
	prev, next := s.state, s.scan(ctx)
	if next == nil {
		return ""
	}
	s.state, s.dirty = next, false
	w.watchDirs(prev)
	var last string
	add := func(path string) {
		record(path)
		last = path
	}
	for path, old := range prev.files {
		current, ok := next.files[path]
		// Adding or removing a symlink is a change to the set of inputs
		// even when its target was just written by the generator.
		if !ok {
			add(next.membership(path, old))
		} else if old.target != current.target {
			add(path)
		} else if !os.SameFile(old.info, current.info) ||
			!old.info.ModTime().Equal(current.info.ModTime()) || old.info.Size() != current.info.Size() || s.wrote(old.target) {
			add(old.target)
		}
	}
	clear(s.writes)
	for path, file := range next.files {
		if _, ok := prev.files[path]; !ok {
			add(prev.membership(path, file))
		}
	}
	if next.failed != prev.failed {
		if next.failed != "" {
			add(next.failed)
		} else {
			add(prev.failed)
		}
	}
	return last
}
