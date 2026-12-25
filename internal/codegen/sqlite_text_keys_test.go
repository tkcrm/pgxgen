package codegen_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/codegen"
)

func TestSQLiteTextKeyClient(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a generated module")
	}
	for _, models := range []string{"local", "shared"} {
		t.Run(models, func(t *testing.T) {
			dir, o := sqliteKeysProject(t, models, "id TEXT NOT NULL PRIMARY KEY, name TEXT NOT NULL",
				"infer_primary_key: true", "get: {}, delete: {}")
			_, err := o.Generate(t.Context(), codegen.GenerateOpts{})
			require.NoError(t, err)
			testSQLiteKeyClient(t, dir, "sqlite_text_keys_test.go")
		})
	}
}
