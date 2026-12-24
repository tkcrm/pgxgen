package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestExampleConfig(t *testing.T) {
	for _, tc := range []struct{ engine, driver string }{
		{"postgresql", "pgx/v5"},
		{"mysql", "database/sql"},
		{"sqlite", "database/sql"},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pgxgen.yaml")
			require.NoError(t, os.WriteFile(path, []byte(exampleConfig(tc.engine)), 0o644))
			cfg, err := config.LoadV2Config(path)
			require.NoError(t, err)
			require.Len(t, cfg.Schemas, 1)
			s := cfg.Schemas[0]
			require.Equal(t, tc.driver, s.Sqlc.Defaults.SqlPackage)
			require.Empty(t, s.Models.PackagePath)
			methods := s.Tables["users"].Crud.Methods
			require.Equal(t, "CURRENT_TIMESTAMP", methods["create"].ColumnValues["created_at"])
			require.Equal(t, "CURRENT_TIMESTAMP", methods["update"].ColumnValues["updated_at"])
			if tc.engine == "mysql" {
				require.Empty(t, methods["create"].Returning)
				require.Empty(t, methods["update"].Returning)
			}
		})
	}
}
