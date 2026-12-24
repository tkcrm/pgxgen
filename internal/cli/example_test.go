package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"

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
			var output bytes.Buffer
			app := NewApp("test")
			app.Writer = &output
			require.NoError(t, app.Run(t.Context(), []string{"pgxgen", "example", "--engine", tc.engine}))
			require.NoError(t, os.WriteFile(path, output.Bytes(), 0o644))
			cfg, err := config.LoadV2Config(path)
			require.NoError(t, err)
			require.Len(t, cfg.Schemas, 1)
			s := cfg.Schemas[0]
			require.Equal(t, tc.driver, s.Models.SqlPackage)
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

func TestExampleUnsupportedEngine(t *testing.T) {
	var output bytes.Buffer
	app := NewApp("test")
	app.Writer = &output
	err := app.Run(t.Context(), []string{"pgxgen", "example", "--engine", "unknown"})
	require.ErrorContains(t, err, "unsupported engine")
	require.Empty(t, output.String())
}

func TestInitConfigPathsAndDrivers(t *testing.T) {
	for _, tc := range []struct{ engine, driver string }{
		{"postgresql", "pgx/v5"},
		{"mysql", "database/sql"},
		{"sqlite", "database/sql"},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pgxgen.yaml")
			app := NewApp("test")
			app.Reader = bytes.NewBufferString(tc.engine + "\nsql #1\nqueries: prod\n[store]\ny\ny\n")
			app.Writer = &bytes.Buffer{}
			require.NoError(t, app.Run(t.Context(), []string{"pgxgen", "--config", path, "init"}))

			cfg, err := config.LoadV2Config(path)
			require.NoError(t, err)
			require.Len(t, cfg.Schemas, 1)
			s := cfg.Schemas[0]
			require.Equal(t, tc.engine, s.Engine)
			require.Equal(t, "sql #1", s.SchemaDir)
			require.Equal(t, "queries: prod", s.Defaults.QueriesDirPrefix)
			require.Equal(t, "[store]", s.Defaults.OutputDirPrefix)
			require.Equal(t, tc.driver, s.Models.SqlPackage)
			require.Equal(t, tc.driver, s.Sqlc.Defaults.SqlPackage)
		})
	}
}

func TestInitStopsOnPromptError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgxgen.yaml")
	run := func(reader io.Reader, writer io.Writer) error {
		app := NewApp("test")
		app.Reader, app.Writer = reader, writer
		return app.Run(t.Context(), []string{"pgxgen", "--config", path, "init"})
	}
	require.ErrorIs(t, run(iotest.ErrReader(io.ErrUnexpectedEOF), io.Discard), io.ErrUnexpectedEOF)
	r, w := io.Pipe()
	require.NoError(t, r.Close())
	require.ErrorIs(t, run(&bytes.Buffer{}, w), io.ErrClosedPipe)
	require.NoFileExists(t, path)
}
