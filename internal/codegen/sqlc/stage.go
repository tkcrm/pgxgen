package sqlc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
)

// File is one generated output, addressed by its final project path.
type File struct {
	Path    string
	Content []byte
}

type sqlcStage struct {
	checkDir  string // private .pgxgen outside the project for read-only checks
	inputRoot string // sqlc may expand absolute input paths as globs
	root      outputpath.Directory
	config    sqlcConfig
	files     []File
}

// Render runs the normal worker with private query and output paths. Keep
// imports, overrides and the diagnostic snapshot relative to the real project.
func (g *Generator) Render(ctx context.Context, prepared *PreparedConfig, queries QueryOverlay) ([]File, error) {
	stage := &sqlcStage{}
	if err := g.run(ctx, prepared, queries, stage); err != nil {
		return nil, err
	}
	return stage.files, nil
}

// RenderCheck keeps even transient sqlc files outside the project. The
// embedded worker accepts configs only in a directory named .pgxgen.
func (g *Generator) RenderCheck(ctx context.Context, prepared *PreparedConfig, queries QueryOverlay) (files []File, result error) {
	if len(prepared.cfg.SQL) == 0 {
		return nil, ctx.Err()
	}
	root, err := os.Stat(g.configDir)
	if err != nil {
		return nil, err
	}
	parent, err := outputpath.Resolve("", os.TempDir())
	if err != nil {
		return nil, err
	}
	// Relative paths alone miss aliases on case-insensitive volumes.
	for base := parent; ; base = filepath.Dir(base) {
		info, err := os.Stat(base)
		if err != nil {
			return nil, err
		}
		if os.SameFile(root, info) {
			return nil, fmt.Errorf("check requires a temporary directory outside the project, got %q", parent)
		}
		if filepath.Dir(base) == base {
			break
		}
	}
	dir, err := os.MkdirTemp(parent, "pgxgen-check-")
	if err != nil {
		return nil, err
	}
	tmp, err := outputpath.RecordDirectory(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := tmp.Check(); err != nil {
			result = errors.Join(result, err)
			return
		}
		result = errors.Join(result, os.Remove(dir))
	}()
	stage := &sqlcStage{checkDir: filepath.Join(dir, ".pgxgen")}
	if err := g.run(ctx, prepared, queries, stage); err != nil {
		return nil, err
	}
	return stage.files, nil
}

func (s *sqlcStage) open(dir string) error {
	root, err := os.MkdirTemp(dir, "stage-")
	if err != nil {
		return fmt.Errorf("create sqlc stage: %w", err)
	}
	s.root, err = outputpath.RecordDirectory(root)
	if err != nil {
		return err
	}
	s.inputRoot = filepath.Base(root)
	if s.checkDir != "" && strings.ContainsAny(dir, "*?[") {
		// sqlc joins the temporary config directory to every input and
		// passes the absolute path through filepath.Glob. Spell each
		// metacharacter literally in the query and schema input prefix.
		escaped := strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]").Replace(root)
		if filepath.Separator != '\\' {
			escaped = strings.ReplaceAll(escaped, "\\", "\\\\")
		}
		relative, err := filepath.Rel(dir, escaped)
		matches, globErr := filepath.Glob(escaped)
		if err != nil || globErr != nil || len(matches) != 1 || matches[0] != root {
			return fmt.Errorf("sqlc cannot expand temporary path %q safely, choose a TMPDIR without glob characters", dir)
		}
		s.inputRoot = relative
	}
	return nil
}

func (s *sqlcStage) init(dir string, cfg sqlcConfig) error {
	if err := s.open(dir); err != nil {
		return err
	}
	s.config = cfg
	s.config.SQL = slices.Clone(cfg.SQL)
	for i := range s.config.SQL {
		entry := &s.config.SQL[i]
		entry.Queries = nil
		opts := &entry.Gen.Go
		if opts.Package == "" {
			opts.Package = filepath.Base(opts.Out)
		}
		opts.Out = filepath.Join(filepath.Base(s.root.Path), "out", strconv.Itoa(i))
	}
	return nil
}

// Leave handwritten inputs at their original paths for sqlc diagnostics.
// Copy inputs from other volumes and isolate literal glob characters in
// one-file directories so sqlc does not re-interpret them as patterns.
func (s *sqlcStage) addQuery(i int, path string, data []byte, generated bool) error {
	entry := &s.config.SQL[i]
	if generated || filepath.IsAbs(path) || strings.ContainsAny(path, "*?[]") {
		dir := filepath.Join("queries", strconv.Itoa(i), strconv.Itoa(len(entry.Queries)))
		if err := os.MkdirAll(filepath.Join(s.root.Path, dir), 0o700); err != nil {
			return err
		}
		base := filepath.Base(path)
		if err := os.WriteFile(filepath.Join(s.root.Path, dir, base), data, 0o600); err != nil {
			return err
		}
		path = filepath.Join(s.inputRoot, dir)
		if !strings.ContainsAny(base, "*?[]\\") {
			path = filepath.Join(path, base)
		}
	}
	entry.Queries = append(entry.Queries, path)
	return nil
}

func (s *sqlcStage) collect(ctx context.Context, projectDir string, cfg sqlcConfig) error {
	if err := s.root.Check(); err != nil {
		return err
	}
	for i, entry := range cfg.SQL {
		output := filepath.Join(s.root.Path, "out", strconv.Itoa(i))
		dest := resolveDir(projectDir, entry.Gen.Go.Out)
		entries, err := os.ReadDir(output)
		if err != nil {
			return fmt.Errorf("read sqlc output for %q: %w", dest, err)
		}
		for _, item := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !item.Type().IsRegular() || !strings.HasSuffix(item.Name(), ".go") {
				return fmt.Errorf("unexpected sqlc output %q", item.Name())
			}
			data, err := os.ReadFile(filepath.Join(output, item.Name()))
			if err != nil {
				return err
			}
			s.files = append(s.files, File{Path: filepath.Join(dest, item.Name()), Content: data})
		}
	}
	return nil
}

func (s *sqlcStage) cleanup() error {
	if s.root.Path == "" {
		return nil
	}
	if err := s.root.Check(); err != nil {
		return err
	}
	return os.RemoveAll(s.root.Path)
}
