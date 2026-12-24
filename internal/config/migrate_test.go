package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestMigrateV1ToV2(t *testing.T) {
	const (
		sqlc   = "sqlc: [{schema_dir: migrations}]\n"
		models = "generate: {models: [{schema_dir: db, engine: sqlite, output_dir: models, package_name: models}]}\n"
	)
	for _, tc := range []struct {
		name, data string
		engines    []string
	}{
		{"sqlc", "version: 1\n" + sqlc, []string{"postgresql"}},
		{"models", "version: \"1\"\n" + models, []string{"sqlite"}},
		{"legacy sqlc", sqlc, []string{"postgresql"}},
		{"legacy models", models, []string{"sqlite"}},
		{"combined", sqlc + models, []string{"postgresql", "sqlite"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "pgxgen.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tc.data), 0o600))
			output, err := config.MigrateV1ToV2(path, "")
			require.NoError(t, err)
			v2 := filepath.Join(dir, "converted.yaml")
			require.NoError(t, os.WriteFile(v2, output, 0o600))
			cfg, err := config.LoadV2Config(v2)
			require.NoError(t, err)
			require.Len(t, cfg.Schemas, len(tc.engines))
			for i, engine := range tc.engines {
				require.Equal(t, engine, cfg.Schemas[i].Engine)
			}
		})
	}
}
