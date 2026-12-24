package codegen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/config"
)

func TestSQLiteNullableKeyClient(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a generated module")
	}
	for _, mode := range []string{"default", "pointers"} {
		t.Run(mode, func(t *testing.T) {
			dir, o := sqliteKeysProject(t, "shared", "id TEXT PRIMARY KEY, note TEXT NOT NULL", "", "find: {}", func(s *config.SchemaConfig) {
				s.Models.EmitPointersForNull = mode == "pointers"
			})
			_, err := o.Generate(t.Context(), codegen.GenerateOpts{})
			require.NoError(t, err)
			data, err := os.ReadFile("testdata/sqlite_nullable_test.go")
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "store", "sqlite_nullable_test.go"), data, 0o600))
			cmd := exec.CommandContext(t.Context(), "go", "test", "-mod=readonly", "-count=1", "./store")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "MODEL_MODE="+mode)
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}
