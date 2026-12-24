package sqlc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	return g.RunPrepared(ctx, prepared)
}

// RunPrepared runs sqlc using the settings resolved during preflight.
func (g *Generator) RunPrepared(ctx context.Context, prepared *PreparedConfig) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, schema := prepared.cfg, prepared.schema
	if len(cfg.SQL) == 0 {
		g.logger.Info("no sqlc entries to generate, skipping sqlc")
		return nil
	}

	pgxgenDir := filepath.Join(g.configDir, ".pgxgen")
	if err := prepareQueries(pgxgenDir, cfg.SQL); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal sqlc config: %w", err)
	}

	err = os.Mkdir(pgxgenDir, 0o755)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create .pgxgen dir: %w", err)
	}
	if err == nil {
		// Only remove our own directory, and only if it is still empty.
		defer func() { _ = os.Remove(pgxgenDir) }()
	}

	path, err := writeTemporary(pgxgenDir, "sqlc-run-*.yaml", data)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, removeTemporary(path)) }()
	if schema.Sqlc != nil && schema.Sqlc.KeepGeneratedConfig {
		snapshot := filepath.Join(pgxgenDir, snapshotName(schema.Name, data))
		if err := keepSnapshot(snapshot, data); err != nil {
			return err
		}
		g.logger.Infof("sqlc config saved to %s", snapshot)
	}

	if err := g.invoke(ctx, path); err != nil {
		return err
	}
	g.logger.Info("sqlc generate completed successfully")
	return nil
}

func writeTemporary(dir, pattern string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("create temporary sqlc config: %w", err)
	}
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", errors.Join(fmt.Errorf("write temporary sqlc config: %w", err), removeTemporary(tmp.Name()))
	}
	return tmp.Name(), nil
}

func removeTemporary(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove temporary sqlc config: %w", err)
	}
	return nil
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
	defer func() { result = errors.Join(result, removeTemporary(tmp)) }()
	if err := os.Link(tmp, path); err == nil {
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
