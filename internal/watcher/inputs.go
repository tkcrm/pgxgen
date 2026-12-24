package watcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"
	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

// A directory may be both a migrations directory and the parent of
// individual files specified by other schemas. Register it only once.
type watchInputs map[string]*watchDirectory

type inputKind uint8

const (
	schemaFile inputKind = iota + 1
	configFile
)

type watchDirectory struct {
	migrations bool
	roots      map[string]os.FileInfo // configured schema directories sharing this watch
	files      map[string]inputKind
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
	if err := inputs.addConfig(configPath); err != nil {
		return nil, fmt.Errorf("watch config %q: %w", configPath, err)
	}
	return inputs, nil
}

func (inputs watchInputs) addConfig(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// Keep watching the configured entry even while an editor removes it.
	resolved, err := outputpath.Resolve("", path)
	if err != nil {
		return err
	}
	return inputs.addFile(path, resolved, configFile)
}

func (inputs watchInputs) isConfig(path string) bool {
	dir := inputs[filepath.Dir(path)]
	return dir != nil && dir.files[filepath.Base(path)] == configFile
}

func (inputs watchInputs) directory(dir string) *watchDirectory {
	if inputs[dir] == nil {
		inputs[dir] = &watchDirectory{files: make(map[string]inputKind), links: make(map[string]string)}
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
		dir := inputs.directory(resolved)
		dir.migrations = true
		dir.trackRoot(path, info)
		return nil
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular file or directory")
	}
	return inputs.addFile(path, resolved, schemaFile)
}

func (dir *watchDirectory) trackRoot(path string, info os.FileInfo) {
	if dir.roots == nil {
		dir.roots = make(map[string]os.FileInfo)
	}
	dir.roots[path] = info
}

func (inputs watchInputs) addFile(path, resolved string, kind inputKind) error {
	// Watch the parent so an editor can replace the file atomically.
	// For a symlink, watch both the target and the configured entry.
	inputs.directory(filepath.Dir(resolved)).files[filepath.Base(resolved)] = kind
	if resolved != path {
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return err
		}
		if link := filepath.Join(dir, filepath.Base(path)); link != resolved {
			inputs.directory(dir).files[filepath.Base(path)] = kind
			inputs.directory(dir).links[link] = resolved
		}
	}
	return nil
}

// kqueue reports the spelling of the directory entry, which may differ
// from the command-line path on a case-insensitive volume. A case fold
// alone would incorrectly accept a distinct sibling on other volumes.
func (inputs watchInputs) eventPath(event fsnotify.Event) string {
	if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
		return ""
	}
	// Native watches can disappear on rename even if the original
	// directory returns under its old name before the next poll.
	if moved := inputs[event.Name]; moved != nil && event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		for root := range moved.roots {
			moved.roots[root] = nil
		}
	}
	parent, name := filepath.Split(event.Name)
	dir := inputs[filepath.Clean(parent)]
	if dir == nil {
		return ""
	}
	if dir.files[name] != 0 {
		return event.Name
	}
	for entry := range dir.files {
		if !strings.EqualFold(entry, name) {
			continue
		}
		path := filepath.Join(parent, entry)
		if sameEntry(path, event.Name) {
			return path
		}
	}
	if dir.migrations && sqlparser.IsMigrationFile(name) {
		return event.Name
	}
	return ""
}

func sameEntry(left, right string) bool {
	a, err := os.Lstat(left)
	if err != nil {
		return false
	}
	b, err := os.Lstat(right)
	return err == nil && os.SameFile(a, b)
}

// A temporary error in an old schema must not prevent us from following
// the new config link, even if the next YAML itself still needs a fix.
func (inputs watchInputs) withConfig(path string) (watchInputs, error) {
	next := make(watchInputs)
	for parent, dir := range inputs {
		for root := range dir.roots {
			// Directory replacements can complete at different times. Keep
			// polling unavailable roots without installing a native watch.
			if err := next.add("", root); err != nil {
				next.directory(parent).trackRoot(root, nil)
			}
		}
		// A moved schema directory can no longer be registered. Keep
		// its siblings and let the next valid config supply its new path.
		if info, err := os.Stat(parent); err != nil || !info.IsDir() {
			continue
		}
		for name, kind := range dir.files {
			if kind != schemaFile {
				continue
			}
			next.directory(parent).files[name] = schemaFile
			link := filepath.Join(parent, name)
			if target := dir.links[link]; target != "" {
				if resolved, err := filepath.EvalSymlinks(link); err == nil {
					target = resolved
				}
				next.directory(parent).links[link] = target
			}
		}
	}
	return next, next.addConfig(path)
}

func (inputs watchInputs) needsPoll() bool {
	for _, dir := range inputs {
		if len(dir.links) != 0 || len(dir.roots) != 0 {
			return true
		}
	}
	return false
}

func (inputs watchInputs) changedPath() string {
	for _, dir := range inputs {
		// Watches follow inodes. A link can move to another directory, or
		// a new directory can take the old one's place at the same path.
		for path, previous := range dir.roots {
			info, err := os.Stat(path)
			if err != nil || !info.IsDir() {
				dir.roots[path] = nil
				continue
			}
			if previous == nil || !os.SameFile(previous, info) {
				return path
			}
		}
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
	if dir == nil || dir.files[filepath.Base(path)] == 0 {
		return false
	}
	target := dir.links[path]
	if target == "" {
		target = path
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && resolved != target
}
