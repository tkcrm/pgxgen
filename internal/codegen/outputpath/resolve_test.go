package outputpath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	base, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	want := filepath.Join(base, "store", "models", "models.go")
	for _, path := range []string{"store/./models/models.go", filepath.Join(root, "store", "models", "models.go")} {
		got, err := Resolve(root, path)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	require.NoDirExists(t, filepath.Join(root, "store"))
	if err := os.Symlink("store", filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err = Resolve(root, "alias/models/models.go")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.Mkdir(filepath.Join(root, "store"), 0o755))
	got, err := Resolve(root, "alias/models/models.go")
	require.NoError(t, err)
	require.Equal(t, want, got)
}
