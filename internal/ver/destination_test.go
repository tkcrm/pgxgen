package ver

import (
	"archive/tar"
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestUpdateDestination(t *testing.T) {
	for _, name := range []string{"renamed", "symlink"} {
		t.Run(name, func(t *testing.T) {
			f := newUpdateFixture(t, nil, serveBody(archiveFixture(t, tar.TypeReg)))
			neighbor := f.exe
			root := filepath.Dir(neighbor)
			target := filepath.Join(root, "renamed tool")
			require.NoError(t, os.WriteFile(target, []byte("previous"), 0o755))
			f.exe = target
			if name == "symlink" {
				f.exe = filepath.Join(root, "launcher")
				require.NoError(t, os.Symlink(filepath.Base(target), f.exe))
			}
			require.NoError(t, f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0"))
			checkContents(t, neighbor, "old")
			checkContents(t, target, "new")
			if name == "symlink" {
				dest, err := os.Readlink(f.exe)
				require.NoError(t, err)
				require.Equal(t, filepath.Base(target), dest)
			}
		})
	}
}

func TestIsHomebrewInstall(t *testing.T) {
	tests := []struct {
		name string
		exe  string
		want bool
	}{
		{name: "apple silicon cellar", exe: "/opt/homebrew/Cellar/pgxgen/0.5.12/bin/pgxgen", want: true},
		{name: "intel cellar", exe: "/usr/local/Cellar/pgxgen/0.5.12/bin/pgxgen", want: true},
		{name: "linuxbrew cellar", exe: "/home/linuxbrew/.linuxbrew/Cellar/pgxgen/0.5.12/bin/pgxgen", want: true},
		{name: "go install", exe: "/Users/me/go/bin/pgxgen", want: false},
		{name: "install script", exe: "/usr/local/bin/pgxgen", want: false},
		{name: "another formula", exe: "/opt/homebrew/Cellar/other/1.0/bin/pgxgen", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isHomebrewInstall(tt.exe))
		})
	}
}

type captureUpdates struct {
	logger.Logger
	lines bytes.Buffer
}

func (l *captureUpdates) Infof(format string, args ...any) { fmt.Fprintf(&l.lines, format, args...) }

func TestUpdateWindowsArchive(t *testing.T) {
	const dirName = "pgxgen_v1.0.0_windows_amd64"
	for _, member := range []string{"pgxgen.exe", "renamed.exe", "pgxgen"} {
		t.Run(member, func(t *testing.T) {
			metadata := func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprintf(w, `{"tag_name":"v1.0.0","assets":[{"name":"%s.tar.gz","browser_download_url":"http://%s/archive"}]}`, dirName, r.Host)
			}
			f := newUpdateFixture(t, metadata, serveBody(archiveFixtureFor(t, dirName, member, tar.TypeReg)))
			f.client.platform = "windows"
			f.client.arch = "amd64"
			neighbor := f.exe
			f.exe = filepath.Join(filepath.Dir(neighbor), "renamed.exe")
			require.NoError(t, os.WriteFile(f.exe, []byte("previous"), 0o755))
			log := &captureUpdates{Logger: logger.New()}
			err := f.client.checkAndUpdateVersion(t.Context(), log, "v0.9.0")
			want := "previous"
			if member == "pgxgen.exe" {
				require.NoError(t, err)
				want = "new"
			} else {
				require.ErrorContains(t, err, dirName+"/pgxgen.exe")
			}
			require.Contains(t, log.lines.String(), filepath.Base(f.exe))
			checkContents(t, neighbor, "old")
			checkContents(t, f.exe, want)
		})
	}
}

func checkContents(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(data))
}

func TestUpdateReplacementFailure(t *testing.T) {
	f := newUpdateFixture(t, nil, serveBody(archiveFixture(t, tar.TypeReg)))
	neighbor := f.exe
	dir := filepath.Join(filepath.Dir(neighbor), "install dir")
	require.NoError(t, os.Mkdir(dir, 0o755))
	name := "my command"
	if runtime.GOOS != "windows" {
		name += `\local`
	}
	target := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(target, []byte("working version"), 0o755))
	before, err := os.Stat(target)
	require.NoError(t, err)
	resolved, err := filepath.EvalSymlinks(target)
	require.NoError(t, err)
	f.exe = filepath.Join(filepath.Dir(neighbor), "pgxgen-local")
	require.NoError(t, os.Symlink(target, f.exe))
	f.client.rename = func(src, dst string) error {
		require.Equal(t, resolved, dst)
		require.Equal(t, filepath.Dir(dst), filepath.Dir(filepath.Dir(src)))
		checkContents(t, src, "new")
		checkContents(t, dst, "working version")
		return os.ErrPermission
	}
	err = f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
	require.ErrorIs(t, err, os.ErrPermission)
	require.ErrorContains(t, err, strconv.Quote(resolved))
	after, err := os.Stat(target)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
	require.Equal(t, before.Mode(), after.Mode())
	checkContents(t, neighbor, "old")
	checkContents(t, f.exe, "working version")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestUpdateGuardBeforeHTTP(t *testing.T) {
	for _, name := range []string{"symlink", "direct", "broken", "directory", "lookup error"} {
		t.Run(name, func(t *testing.T) {
			f := newUpdateFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected release request") }, nil)
			root := filepath.Dir(f.exe)
			cellar := filepath.Join(root, "Cellar", "pgxgen", "0.5.12", "bin", testBinaryName())
			require.NoError(t, os.MkdirAll(filepath.Dir(cellar), 0o755))
			require.NoError(t, os.WriteFile(cellar, []byte("brew"), 0o755))
			want := "brew upgrade pgxgen"
			switch name {
			case "symlink":
				f.exe = filepath.Join(root, "bin", "tool")
				require.NoError(t, os.Mkdir(filepath.Dir(f.exe), 0o755))
				require.NoError(t, os.Symlink(cellar, f.exe))
			case "direct":
				f.exe = cellar
			case "broken":
				f.exe = filepath.Join(root, "dangling")
				require.NoError(t, os.Symlink("missing", f.exe))
				want = "resolve executable"
			case "directory":
				f.exe = root
				want = "regular file"
			case "lookup error":
				f.client.executable = func() (string, error) { return "", os.ErrNotExist }
				want = "get executable path"
			}
			require.ErrorContains(t, f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0"), want)
			checkContents(t, cellar, "brew")
		})
	}
}

func TestUpdateDestinationChanged(t *testing.T) {
	for _, name := range []string{"link", "file"} {
		t.Run(name, func(t *testing.T) {
			archive := archiveFixture(t, tar.TypeReg)
			root := t.TempDir()
			target := filepath.Join(root, "renamed")
			other := filepath.Join(root, "other")
			saved := filepath.Join(root, "saved")
			link := filepath.Join(root, "launcher")
			require.NoError(t, os.WriteFile(target, []byte("original"), 0o755))
			require.NoError(t, os.WriteFile(other, []byte("user"), 0o755))
			require.NoError(t, os.Symlink(target, link))
			replace := func() error {
				if name == "link" {
					if err := os.Rename(link, saved); err != nil {
						return err
					}
					return os.Symlink(other, link)
				}
				if err := os.Rename(target, saved); err != nil {
					return err
				}
				return os.WriteFile(target, []byte("original"), 0o755)
			}
			f := newUpdateFixture(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				if err := replace(); err != nil {
					t.Error(err)
					return
				}
				_, _ = w.Write(archive)
			})
			f.exe = link
			err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
			require.ErrorContains(t, err, "changed during update")
			checkContents(t, target, "original")
			checkContents(t, other, "user")
			checkContents(t, saved, "original")
		})
	}
}

func TestUpdateStageReplaced(t *testing.T) {
	f := newUpdateFixture(t, nil, serveBody(archiveFixture(t, tar.TypeReg)))
	var keep string
	f.client.rename = func(src, dst string) error {
		stage := filepath.Dir(src)
		require.NoError(t, os.Rename(stage, stage+"-moved"))
		require.NoError(t, os.Mkdir(stage, 0o700))
		keep = filepath.Join(stage, "keep")
		require.NoError(t, os.WriteFile(keep, []byte("unrelated"), 0o600))
		return os.ErrPermission
	}
	err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
	require.ErrorIs(t, err, os.ErrPermission)
	checkContents(t, f.exe, "old")
	checkContents(t, keep, "unrelated")
}

func TestUpdateStageCleanup(t *testing.T) {
	for _, name := range []string{"unrelated", "binary", "archive", "symlink", "overwritten"} {
		t.Run(name, func(t *testing.T) {
			f := newUpdateFixture(t, nil, serveBody(archiveFixture(t, tar.TypeReg)))
			var keep string
			contents := "user data"
			f.client.rename = func(src, dst string) error {
				stage := filepath.Dir(src)
				keep = filepath.Join(stage, "keep")
				switch name {
				case "binary", "symlink", "overwritten":
					keep = src
				case "archive":
					keep = filepath.Join(stage, "release.tar.gz")
				}
				if name != "unrelated" && name != "overwritten" {
					require.NoError(t, os.Rename(keep, filepath.Join(filepath.Dir(dst), "moved")))
				}
				switch name {
				case "symlink":
					require.NoError(t, os.Symlink(dst, keep))
				case "overwritten":
					// Keep the inode, permissions and size of "new".
					contents = "own"
					require.NoError(t, os.WriteFile(keep, []byte(contents), 0o600))
					past := time.Unix(1_600_000_000, 0)
					require.NoError(t, os.Chtimes(keep, past, past))
				default:
					require.NoError(t, os.WriteFile(keep, []byte(contents), 0o600))
				}
				return os.ErrPermission
			}
			err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
			require.ErrorIs(t, err, os.ErrPermission)
			checkContents(t, f.exe, "old")
			if name == "symlink" {
				_, err = os.Readlink(keep)
				require.NoError(t, err)
			} else {
				checkContents(t, keep, contents)
			}
			entries, err := os.ReadDir(filepath.Dir(keep))
			require.NoError(t, err)
			require.Len(t, entries, 1)
		})
	}
}
