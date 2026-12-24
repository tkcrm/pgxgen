package sqlc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/pkg/logger"
	"gopkg.in/yaml.v3"
)

// Generator handles sqlc config generation and invocation.
type Generator struct {
	logger    logger.Logger
	configDir string
	invoke    func(context.Context, string) error
}

// NewGenerator creates a new sqlc generator.
func NewGenerator(l logger.Logger, configDir string) *Generator {
	return &Generator{
		logger:    l,
		configDir: configDir,
		invoke:    runSQLC,
	}
}

// Run invokes the embedded sqlc generator for one schema.
func (g *Generator) Run(schema *config.SchemaConfig) error {
	return g.RunContext(context.Background(), schema)
}

// RunContext owns a private config for the lifetime of its sqlc process.
func (g *Generator) RunContext(ctx context.Context, schema *config.SchemaConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	prepared, err := Prepare(g.configDir, schema, false)
	if err != nil {
		return err
	}
	return g.run(ctx, prepared, nil, nil)
}

func (g *Generator) run(ctx context.Context, prepared *PreparedConfig, queries QueryOverlay, stage *sqlcStage) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, schema := *prepared.cfg, prepared.schema
	cfg.SQL = slices.Clone(cfg.SQL)
	if len(cfg.SQL) == 0 {
		g.logger.Info("no sqlc entries to generate, skipping sqlc")
		return nil
	}

	projectDir := filepath.Join(g.configDir, ".pgxgen")
	pgxgenDir := projectDir
	if stage != nil && stage.checkDir != "" {
		pgxgenDir = stage.checkDir
	}
	err := os.Mkdir(pgxgenDir, 0o755)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create .pgxgen dir: %w", err)
	}
	if err == nil {
		// Only remove our own directory, and only if it is still empty.
		dir, err := outputpath.RecordDirectory(pgxgenDir)
		if err != nil {
			return err
		}
		defer func() {
			if dir.Check() == nil {
				_ = os.Remove(dir.Path)
			}
		}()
	}

	workspace := stage
	if workspace == nil {
		workspace = &sqlcStage{}
	}
	defer func() { result = errors.Join(result, workspace.cleanup()) }()
	if stage != nil {
		if err := stage.init(pgxgenDir, cfg); err != nil {
			return err
		}
	}
	if err := resolveQueries(ctx, projectDir, cfg.SQL, queries, stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	active := cfg
	if stage != nil {
		active = stage.config
	}
	if err := workspace.prepareSchema(ctx, pgxgenDir, &active, prepared.migrations); err != nil {
		return err
	}
	data, err := yaml.Marshal(active)
	if err != nil {
		return fmt.Errorf("marshal sqlc config: %w", err)
	}
	path, err := writeTemporary(pgxgenDir, "sqlc-run-*.yaml", data)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, path.Remove()) }()
	if workspace.checkDir == "" && schema.Sqlc != nil && schema.Sqlc.KeepGeneratedConfig {
		data, err = yaml.Marshal(cfg)
		if err != nil {
			return fmt.Errorf("marshal sqlc snapshot: %w", err)
		}
		snapshot := filepath.Join(pgxgenDir, snapshotName(schema.Name, data))
		if err := keepSnapshot(snapshot, data); err != nil {
			return err
		}
		g.logger.Infof("sqlc config saved to %s", snapshot)
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := g.invoke(ctx, path.Path); err != nil {
		return err
	}
	if stage != nil {
		if err := stage.collect(ctx, projectDir, cfg); err != nil {
			return err
		}
	}
	g.logger.Info("sqlc generate completed successfully")
	return nil
}

func writeTemporary(dir, pattern string, data []byte) (outputpath.TemporaryFile, error) {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return outputpath.TemporaryFile{}, fmt.Errorf("create temporary sqlc config: %w", err)
	}
	info, err := tmp.Stat()
	if err != nil {
		return outputpath.TemporaryFile{}, errors.Join(err, tmp.Close())
	}
	file := outputpath.TemporaryFile{Path: tmp.Name(), Info: info}
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return outputpath.TemporaryFile{}, errors.Join(fmt.Errorf("write temporary sqlc config: %w", err), file.Remove())
	}
	return file, nil
}

// Include the full schema name in the digest. Sanitized filename prefixes
// can coincide, and two schemas can produce the same YAML.
func snapshotName(schema string, data []byte) string {
	var label strings.Builder
	for _, r := range schema {
		if label.Len() >= 48 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			label.WriteRune(r)
		} else {
			label.WriteByte('_')
		}
	}
	sum := sha256.Sum256(append([]byte(schema+"\x00"), data...))
	return fmt.Sprintf("sqlc-%s-%x.yaml", label.String(), sum[:8])
}

// Publish a separate copy, so editing the snapshot can never change the
// worker's configuration. Link only the complete copy, without replacing
// an existing file or symlink.
func keepSnapshot(path string, data []byte) (result error) {
	tmp, err := writeTemporary(filepath.Dir(path), ".snapshot-*.tmp", data)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, tmp.Remove()) }()
	if err := os.Link(tmp.Path, path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("save sqlc snapshot: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect sqlc snapshot: %w", err)
	}
	if info.Mode().IsRegular() {
		existing, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read sqlc snapshot: %w", err)
		}
		if bytes.Equal(data, existing) {
			return nil
		}
	}
	return fmt.Errorf("refusing to overwrite existing sqlc snapshot %s", path)
}
