package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

type fmtLog struct {
	logger.Logger
	strings.Builder
}

func (l *fmtLog) Info(args ...any)                 { fmt.Fprintln(&l.Builder, args...) }
func (l *fmtLog) Infof(format string, args ...any) { fmt.Fprintf(&l.Builder, format+"\n", args...) }

func runFmt(t *testing.T, target string, flags ...string) (string, error) {
	t.Helper()
	l := &fmtLog{}
	cmd := newFmtCmd(l, func(path string) ([]byte, error) {
		if filepath.Base(path) == "missing.sql" {
			return nil, os.ErrNotExist
		}
		return os.ReadFile(path)
	})
	cmd.Reader = strings.NewReader("n\n")
	cmd.Writer = &l.Builder
	err := cmd.Run(t.Context(), append(append([]string{"fmt"}, flags...), target))
	return l.String(), err
}

func TestFmtReadError(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "missing.sql"), nil, 0o600))

	for _, flags := range [][]string{{"--check"}, {"--dry-run"}, {"--yes"}, nil, {"--check", "--dry-run", "--yes"}} {
		t.Run("fmt "+strings.Join(flags, " "), func(t *testing.T) {
			out, err := runFmt(t, dir, flags...)
			require.ErrorIs(t, err, os.ErrNotExist, "%s", out)
			require.ErrorContains(t, err, "read ")
			require.ErrorContains(t, err, "missing.sql")
			require.NotContains(t, out, "all ")
		})
	}
}

func TestFmtMixedFiles(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"missing.sql": "",
		"a.sql":       "SELECT\n  1;\n",
		"b.sql":       "select 2;",
		"c.sql":       "select 3; VACUUM;",
		"d.sql":       "select 'unfinished",
		"e.sql":       "select 1 -- keep\n;select 2;",
	}
	for file, src := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(src), 0o600))
	}
	for _, flags := range [][]string{{"--check"}, {"--dry-run"}, {"--yes"}, nil, {"--check", "--dry-run", "--yes"}} {
		t.Run("fmt "+strings.Join(flags, " "), func(t *testing.T) {
			out, err := runFmt(t, dir, flags...)
			require.Error(t, err)
			require.NotContains(t, out, "a.sql")
			require.Contains(t, out, "b.sql")
			require.NotContains(t, out, "proceed?")
			require.NotContains(t, out, "all ")
			lines := strings.Split(err.Error(), "\n")
			require.GreaterOrEqual(t, len(lines), 4)
			require.Contains(t, lines[0], "c.sql: unsupported SQL statement 2")
			require.Contains(t, lines[1], "d.sql: cannot tokenize SQL")
			require.Contains(t, lines[2], "e.sql: cannot safely preserve")
			require.Contains(t, lines[3], "read ")
			require.Contains(t, lines[3], "missing.sql")
			for file, src := range files {
				got, err := os.ReadFile(filepath.Join(dir, file))
				require.NoError(t, err)
				require.Equal(t, src, string(got))
			}
		})
	}
}

func TestFmtModes(t *testing.T) {
	for _, tc := range []struct {
		flags        []string
		check, write bool
	}{
		{[]string{"--dry-run", "--yes"}, false, false},
		{[]string{"--check", "--yes"}, true, false},
		{[]string{"--check", "--dry-run", "--yes"}, true, false},
		{[]string{"--yes"}, false, true},
	} {
		t.Run(strings.Join(tc.flags, " "), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "query.sql")
			const formatted = "SELECT\n  1;\n"
			require.NoError(t, os.WriteFile(path, []byte(formatted), 0o600))
			_, err := runFmt(t, dir, tc.flags...)
			require.NoError(t, err)
			const src = "select 1;"
			require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
			out, err := runFmt(t, dir, tc.flags...)
			if tc.check {
				require.ErrorContains(t, err, "1 file(s) not formatted")
			} else {
				require.NoError(t, err)
			}
			require.Contains(t, out, "query.sql")
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			if tc.write {
				require.Equal(t, formatted, string(got))
			} else {
				require.Equal(t, src, string(got))
			}
		})
	}
}

func TestFmtSymlinkDirectory(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sql")
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Mkdir(root, 0o700))
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("cannot create directory symlink: %v", err)
	}
	other := t.TempDir()
	require.NoError(t, os.Symlink(other, filepath.Join(root, "nested")))
	require.NoError(t, os.Symlink(other, filepath.Join(root, "nested.sql")))
	const src = "select 1;"
	for _, path := range []string{filepath.Join(root, "query.sql"), filepath.Join(other, "other.sql")} {
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	}
	out, err := runFmt(t, link, "--check")
	require.ErrorContains(t, err, "1 file(s) not formatted", "%s", out)
	require.Contains(t, out, "query.sql")
	require.NotContains(t, out, "other.sql")
	out, err = runFmt(t, link, "--yes")
	require.NoError(t, err)
	require.Contains(t, out, "query.sql")
	for path, want := range map[string]string{filepath.Join(root, "query.sql"): "SELECT\n  1;\n", filepath.Join(other, "other.sql"): src} {
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}
