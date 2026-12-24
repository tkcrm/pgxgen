package sqlc

import (
	"context"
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
	root   outputpath.Directory
	config sqlcConfig
	files  []File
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

func (s *sqlcStage) open(dir string) error {
	root, err := os.MkdirTemp(dir, "stage-")
	if err != nil {
		return fmt.Errorf("create sqlc stage: %w", err)
	}
	s.root, err = outputpath.RecordDirectory(root)
	return err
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
// A literal glob character would be reinterpreted by sqlc, so isolate that
// name in a one-file directory and supply the directory as an input.
func (s *sqlcStage) addQuery(i int, path string, data []byte, generated bool) error {
	entry := &s.config.SQL[i]
	if generated || strings.ContainsAny(path, "*?[]") {
		dir := filepath.Join("queries", strconv.Itoa(i), strconv.Itoa(len(entry.Queries)))
		if err := os.MkdirAll(filepath.Join(s.root.Path, dir), 0o700); err != nil {
			return err
		}
		base := filepath.Base(path)
		if err := os.WriteFile(filepath.Join(s.root.Path, dir, base), data, 0o600); err != nil {
			return err
		}
		path = filepath.Join(filepath.Base(s.root.Path), dir)
		if !strings.ContainsAny(base, "*?[]") {
			path = filepath.Join(path, base)
		}
	}
	entry.Queries = append(entry.Queries, path)
	return nil
}

func (s *sqlcStage) collect(ctx context.Context, cfg sqlcConfig) error {
	if err := s.root.Check(); err != nil {
		return err
	}
	for i, entry := range cfg.SQL {
		output := filepath.Join(s.root.Path, "out", strconv.Itoa(i))
		dest := resolveDir(filepath.Dir(s.root.Path), entry.Gen.Go.Out)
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
