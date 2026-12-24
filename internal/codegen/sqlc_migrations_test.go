package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestSQLCMigrationInputs(t *testing.T) {
	const create = "CREATE TABLE users (id INTEGER PRIMARY KEY);"
	const add = "ALTER TABLE users ADD COLUMN name TEXT;"
	for _, tc := range []struct {
		name, source, want string
		files              map[string]string
	}{
		{"literal directory", "data[x]", "id, name", map[string]string{
			"data[x]/001.sql": create + add,
			"datax/001.sql":   create + "ALTER TABLE users ADD COLUMN email TEXT;",
		}},
		{"literal file", "data/schema[1].sql", "id, name", map[string]string{
			"data/schema[1].sql": create + add,
			"data/schema1.sql":   create + "ALTER TABLE users ADD COLUMN email TEXT;",
		}},
		{"uppercase", "data", "id, name", map[string]string{"data/001.SQL": create + add}},
		{"literal wildcard", "data/*?.SQL", "id, name", map[string]string{
			"data/*?.SQL": create + add,
			"data/01.SQL": create + "ALTER TABLE users ADD COLUMN email TEXT;",
		}},
		{"explicit down suffix", "data/init.down", "id, name", map[string]string{"data/init.down": create + add}},
		{"explicit down file", "data/001.down.sql", "id, name", map[string]string{"data/001.down.sql": create + add}},
		{"ordered plain", "data", "id, name, note", map[string]string{
			"data/.first.SQL": create, "data/10.sql": add,
			"data/2.sql":      "ALTER TABLE users ADD COLUMN note TEXT;",
			"data/3.DOWN.SQL": "DROP TABLE users;",
		}},
		{"mixed", "data[", "id, name, note", map[string]string{
			"data[/001.SQL": create,
			"data[/002.sql": "-- +goose Up\n" + add + "\n-- +goose Down\nDROP TABLE users;",
			"data[/003.sql": "ALTER TABLE users ADD COLUMN note TEXT;",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "literal wildcard" && filepath.Separator != '/' {
				t.Skip("literal * and ? are not valid filenames on Windows")
			}
			root, path := setupTestProject(t)
			cfg := newTestConfig(true)
			s := &cfg.Schemas[0]
			s.SchemaDir = tc.source
			s.Sqlc.KeepGeneratedConfig = true
			for name, sql := range tc.files {
				file := filepath.Join(root, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
				require.NoError(t, os.WriteFile(file, []byte(sql), 0o600))
			}
			q := filepath.Join(root, filepath.Dir(usersSQL))
			require.NoError(t, os.MkdirAll(q, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(q, "list.sql"), []byte("-- name: ListUsers :many\nSELECT * FROM users;"), 0o600))
			o := NewOrchestrator(logger.New(), cfg, path)
			require.NoError(t, o.Validate())
			_, err := o.Generate(t.Context(), GenerateOpts{})
			require.NoError(t, err)
			b, err := os.ReadFile(filepath.Join(root, filepath.Dir(usersGo), "list.sql.go"))
			require.NoError(t, err)
			require.Contains(t, string(b), "SELECT "+tc.want+" FROM users")
			scratch := filepath.Join(t.TempDir(), "temp[")
			require.NoError(t, os.Mkdir(scratch, 0o700))
			for _, env := range []string{"TMPDIR", "TEMP", "TMP"} {
				t.Setenv(env, scratch)
			}
			drift, err := o.Check(t.Context())
			require.NoError(t, err)
			require.Empty(t, drift)
			entries, err := os.ReadDir(filepath.Join(root, ".pgxgen"))
			require.NoError(t, err)
			require.Len(t, entries, 1)
			snapshot, err := os.ReadFile(filepath.Join(root, ".pgxgen", entries[0].Name()))
			require.NoError(t, err)
			require.Contains(t, string(snapshot), filepath.Join("..", tc.source))
			require.NotContains(t, string(snapshot), "stage-")
		})
	}
}

func TestSQLCMigrationPlanFrozen(t *testing.T) {
	root, path := setupTestProject(t)
	o := NewOrchestrator(logger.New(), newTestConfig(true), path)
	plan, err := o.prepare(t.Context(), GenerateOpts{})
	require.NoError(t, err)
	late := filepath.Join(root, "sql", "migrations", "002.sql")
	require.NoError(t, os.WriteFile(late, []byte("DROP TABLE users;"), 0o600))
	_, err = o.render(t.Context(), plan)
	require.NoError(t, err)
	_, err = o.renderReadOnly(t.Context(), plan)
	require.NoError(t, err)

	original := filepath.Join(root, "sql", "migrations", "001_init.sql")
	require.NoError(t, os.Rename(original, original+".old"))
	require.NoError(t, os.Mkdir(original, 0o700))
	_, err = o.render(t.Context(), plan)
	require.ErrorContains(t, err, "regular schema file")
	require.NoDirExists(t, filepath.Join(root, ".pgxgen"))
}
