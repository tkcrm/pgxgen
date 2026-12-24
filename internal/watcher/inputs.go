package watcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

// A directory may be both a migrations directory and the parent of
// individual files specified by other schemas. Register it only once.
type watchInputs map[string]*watchDirectory

type watchDirectory struct {
	migrations bool
	files      map[string]bool
	links      map[string]string
}

func resolveInputs(configPath string, schemas []config.SchemaConfig) (watchInputs, error) {
	inputs := make(watchInputs)
	for _, schema := range schemas {
		if err := inputs.add(filepath.Dir(configPath), schema.SchemaDir); err != nil {
			return nil, fmt.Errorf("watch schema %q, schema_dir %q: %w", schema.Name, schema.SchemaDir, err)
		}
	}
	if len(inputs) == 0 {
		return nil, errors.New("no schema files or directories to watch")
	}
	return inputs, nil
}

func (inputs watchInputs) directory(dir string) *watchDirectory {
	if inputs[dir] == nil {
		inputs[dir] = &watchDirectory{files: make(map[string]bool), links: make(map[string]string)}
	}
	return inputs[dir]
}

func (inputs watchInputs) add(configDir, path string) error {
	if path == "" {
		return errors.New("empty path")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(configDir, path)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if info.IsDir() {
		inputs.directory(resolved).migrations = true
		return nil
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular file or directory")
	}
	// Watch the parent so an editor can replace the file atomically.
	// For a symlink, watch both the target and the configured entry.
	inputs.directory(filepath.Dir(resolved)).files[filepath.Base(resolved)] = true
	if resolved != path {
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return err
		}
		if link := filepath.Join(dir, filepath.Base(path)); link != resolved {
			inputs.directory(dir).files[filepath.Base(path)] = true
			inputs.directory(dir).links[link] = resolved
		}
	}
	return nil
}

func (inputs watchInputs) relevant(event fsnotify.Event) bool {
	if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
		return false
	}
	dir := inputs[filepath.Dir(event.Name)]
	if dir == nil {
		return false
	}
	name := filepath.Base(event.Name)
	return dir.files[name] || dir.migrations && sqlparser.IsMigrationFile(name)
}

func (inputs watchInputs) hasLinks() bool {
	for _, dir := range inputs {
		if len(dir.links) != 0 {
			return true
		}
	}
	return false
}

func (inputs watchInputs) changedLink() string {
	for _, dir := range inputs {
		for link := range dir.links {
			if inputs.replaced(link) {
				return link
			}
		}
	}
	return ""
}

func (inputs watchInputs) replaced(path string) bool {
	dir := inputs[filepath.Dir(path)]
	if dir == nil || !dir.files[filepath.Base(path)] {
		return false
	}
	target := dir.links[path]
	if target == "" {
		target = path
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && resolved != target
}
