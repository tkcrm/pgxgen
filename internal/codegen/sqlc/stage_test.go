package sqlc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestRenderPreservesReplacements(t *testing.T) {
	for _, target := range []string{"directory", "stage", "config"} {
		t.Run(target, func(t *testing.T) {
			root, s := sqlcProject(t, "id")
			g := NewGenerator(logger.New(), root)
			cfg, err := Prepare(root, s, false)
			require.NoError(t, err)
			var user string
			g.invoke = func(_ context.Context, path string) error {
				switch target {
				case "config":
					user = path
				case "directory":
					user = filepath.Dir(path)
				case "stage":
					dirs, err := filepath.Glob(filepath.Join(filepath.Dir(path), "stage-*"))
					require.NoError(t, err)
					require.Len(t, dirs, 1)
					user = dirs[0]
				}
				require.NoError(t, os.Rename(user, user+".moved"))
				if target == "stage" {
					require.NoError(t, os.Mkdir(user, 0o700))
					user = filepath.Join(user, "mine")
				}
				require.NoError(t, os.WriteFile(user, []byte("mine"), 0o600))
				return os.ErrPermission
			}
			_, err = g.Render(t.Context(), cfg, nil)
			require.ErrorIs(t, err, os.ErrPermission)
			content, err := os.ReadFile(user)
			require.NoError(t, err)
			require.Equal(t, "mine", string(content))
		})
	}
}
