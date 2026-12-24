//go:build darwin || linux

package scripts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	archiveDir = "pgxgen_v0.6.0_linux_amd64"
	member     = archiveDir + "/pgxgen"
	oldFile    = "old pgxgen"
	newFile    = "new pgxgen"
)

type fixture struct {
	root, work, bin, tmp, stubs string
}

func setup(t *testing.T) fixture {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("the shell installer requires jq")
	}
	f := fixture{root: t.TempDir()}
	f.work = filepath.Join(f.root, "working directory")
	f.bin = filepath.Join(f.root, "install dir")
	f.tmp = filepath.Join(f.root, "temp dir")
	f.stubs = filepath.Join(f.root, "stubs")
	for _, path := range []string{f.bin, f.tmp, f.stubs, filepath.Join(f.work, archiveDir)} {
		require.NoError(t, os.MkdirAll(path, 0o700))
	}
	for _, path := range []string{"pgxgen", archiveDir + ".tar.gz", archiveDir + "/unrelated"} {
		require.NoError(t, os.WriteFile(filepath.Join(f.work, path), []byte("keep"), 0o600))
	}
	script, err := os.ReadFile("install.sh")
	require.NoError(t, err)
	// Even the installer's fallback path must stay inside the fixture.
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "install.sh"), []byte(strings.ReplaceAll(string(script), "/usr/local/bin", "$FIXTURE/no-fallback")), 0o600))
	f.stub(t, "uname", `if [[ ${1-} == -m ]]; then echo x86_64; else echo Linux; fi`)
	f.stub(t, "sudo", `echo "unexpected sudo invocation" >&2
exit 1`)
	f.stub(t, "curl", `[[ " $* " == *" --fail "* ]] || exit 2
out=
while (($#)); do
    case "$1" in
        -o|--output) out=$2; shift ;;
        https://api.github.com/repos/tkcrm/pgxgen/releases/latest) input="$FIXTURE/release.json" ;;
        https://github.com/tkcrm/pgxgen/releases/download/v0.6.0/pgxgen_v0.6.0_*.tar.gz) input="$FIXTURE/archive" ;;
        https://github.com/tkcrm/pgxgen/releases/download/v0.6.0/checksums.txt) input="$FIXTURE/checksums.txt" ;;
    esac
    shift
done
cat "$input" > "$out"`)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "release.json"), []byte(`{
    "tag_name": "v0.6.0",
    "assets": [
        {"name":"checksums.txt","browser_download_url":"https://github.com/tkcrm/pgxgen/releases/download/v0.6.0/checksums.txt"},
        {"name":"pgxgen_v0.6.0_linux_amd64.tar.gz.sig","browser_download_url":"https://example.invalid/wrong"},
        {"name":"pgxgen_v0.6.0_linux_amd64.tar.gz","browser_download_url":"https://github.com/tkcrm/pgxgen/releases/download/v0.6.0/pgxgen_v0.6.0_linux_amd64.tar.gz"}
    ]
}`), 0o600))
	return f
}

func (f fixture) stub(t *testing.T, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(f.stubs, name), []byte("#!/bin/bash\nset -eu\n"+body+"\n"), 0o700))
}

func (f fixture) archive(t *testing.T, entries ...tar.Header) {
	t.Helper()
	file, err := os.Create(filepath.Join(f.root, "archive"))
	require.NoError(t, err)
	gz, err := gzip.NewWriterLevel(file, gzip.NoCompression)
	require.NoError(t, err)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		require.NoError(t, tw.WriteHeader(&entry))
		if entry.Size != 0 {
			_, err = tw.Write([]byte(newFile))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, file.Close())
	f.publishChecksums(t)
}

func (f fixture) publishChecksums(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, "archive"))
	require.NoError(t, err)
	list := fmt.Sprintf("%x  %s.tar.gz.sig\n%x  %s.tar.gz\n", sha256.Sum256(nil), archiveDir, sha256.Sum256(data), archiveDir)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "checksums.txt"), []byte(list), 0o600))
}

func (f fixture) execute(t *testing.T, wantErr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", filepath.Join(f.root, "install.sh"))
	cmd.Dir = f.work
	cmd.Env = []string{
		"FIXTURE=" + f.root, "PGXGEN_INSTALL_DIR=" + f.bin, "TMPDIR=" + f.tmp,
		"PATH=" + f.stubs + ":" + os.Getenv("PATH"),
	}
	output, err := cmd.CombinedOutput()
	require.NoError(t, ctx.Err())
	for _, path := range []string{"pgxgen", archiveDir + ".tar.gz", archiveDir + "/unrelated"} {
		assertFile(t, filepath.Join(f.work, path), "keep")
	}
	if wantErr != "" {
		require.Error(t, err, "%s", output)
		require.Contains(t, string(output), wantErr)
	} else {
		require.NoError(t, err, "%s", output)
	}
}

func (f fixture) run(t *testing.T, wantErr string) {
	t.Helper()
	f.execute(t, wantErr)
	names, err := os.ReadDir(f.tmp)
	require.NoError(t, err)
	require.Empty(t, names)
	names, err = os.ReadDir(f.bin)
	require.NoError(t, err)
	require.Len(t, names, 1)
	require.Equal(t, "pgxgen", names[0].Name())
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(data))
}

func regularFile(name string) tar.Header {
	return tar.Header{Name: name, Mode: 0o755, Size: int64(len(newFile))}
}

func TestInstall(t *testing.T) {
	for _, name := range []string{"fresh", "upgrade"} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			target := filepath.Join(f.bin, "pgxgen")
			if name == "upgrade" {
				require.NoError(t, os.WriteFile(target, []byte(oldFile), 0o755))
			}
			f.archive(t, regularFile(archiveDir+"/README.md"), regularFile(member))
			f.run(t, "")
			assertFile(t, target, newFile)
			stat, err := os.Lstat(target)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o755), stat.Mode())
		})
	}
}

func TestInstallFailures(t *testing.T) {
	binary := regularFile(member)
	for _, test := range []struct {
		name             string
		entries          []tar.Header
		stub, body, want string
	}{
		{name: "missing", entries: []tar.Header{regularFile("other/pgxgen")}, want: "cannot list"},
		{name: "nested", entries: []tar.Header{regularFile(member + "/not " + member)}, want: "expected one regular file"},
		{name: "not executable", entries: []tar.Header{{Name: member, Mode: 0o644, Size: int64(len(newFile))}}, want: "not executable"},
		{name: "failed work dir", stub: "mktemp", body: `echo "$PGXGEN_INSTALL_DIR"; exit 1`, want: "cannot create temporary directory"},
		{name: "failed reservation", stub: "mktemp", body: `if [[ $1 == -d ]]; then exec /usr/bin/mktemp "$@"; fi
echo "$PGXGEN_INSTALL_DIR/pgxgen"; exit 1`, want: "cannot stage"},
		{name: "duplicate", entries: []tar.Header{binary, binary}, want: "expected one regular file"},
		{name: "empty", entries: []tar.Header{{Name: member, Mode: 0o755}}, want: "empty binary"},
		{name: "link", entries: []tar.Header{{Name: member, Typeflag: tar.TypeSymlink, Linkname: "other"}}, want: "expected one regular file"},
		{name: "hardlink", entries: []tar.Header{regularFile("other"), {Name: member, Typeflag: tar.TypeLink, Linkname: "other"}}, want: "expected one regular file"},
		{name: "directory", entries: []tar.Header{{Name: member + "/", Typeflag: tar.TypeDir}}, want: "expected one regular file"},
		{name: "http failure", stub: "curl", body: `exit 22`, want: "download failed"},
		{name: "extract", stub: "tar", body: `if [[ $1 == -x* ]]; then echo partial; exit 2; fi
exec /usr/bin/tar "$@"`, want: "cannot extract"},
		{name: "stage", stub: "install", body: `echo partial > "$4"; exit 1`, want: "cannot prepare"},
		{name: "replacement", stub: "mv", body: `[[ $2 == "$PGXGEN_INSTALL_DIR"/.pgxgen.* && -x $2 && -f $3 ]] || exit 2
echo "replacement failed" >&2; exit 1`, want: "replacement failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := setup(t)
			target := filepath.Join(f.bin, "pgxgen")
			require.NoError(t, os.WriteFile(target, []byte(oldFile), 0o755))
			before, err := os.Stat(target)
			require.NoError(t, err)
			if test.stub != "" {
				f.stub(t, test.stub, test.body)
				f.archive(t, binary)
			} else {
				f.archive(t, test.entries...)
			}
			f.run(t, test.want)
			assertFile(t, target, oldFile)
			after, err := os.Stat(target)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
			require.Equal(t, before.Mode(), after.Mode())
		})
	}
}

func TestInstallRefusesSymlink(t *testing.T) {
	f := setup(t)
	f.archive(t, regularFile(member))
	original := filepath.Join(f.root, "original")
	require.NoError(t, os.WriteFile(original, []byte(oldFile), 0o755))
	target := filepath.Join(f.bin, "pgxgen")
	require.NoError(t, os.Symlink(original, target))
	f.run(t, "refusing to replace")
	assertFile(t, original, oldFile)
	dest, err := os.Readlink(target)
	require.NoError(t, err)
	require.Equal(t, original, dest)
}

func TestInstallPrivilegedReservationFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires a directory the test process cannot write to")
	}
	f := setup(t)
	f.archive(t, regularFile(member))
	target := filepath.Join(f.bin, "pgxgen")
	require.NoError(t, os.WriteFile(target, []byte(oldFile), 0o755))
	require.NoError(t, os.Chmod(f.bin, 0o555))
	t.Cleanup(func() { require.NoError(t, os.Chmod(f.bin, 0o700)) })

	// Never execute a privileged command. A failing mktemp may have
	// printed a path that the installer has no right to remove.
	f.stub(t, "sudo", `echo "$1" >> "$FIXTURE/calls"
echo "$PGXGEN_INSTALL_DIR/pgxgen"
exit 1`)
	f.run(t, "cannot stage")
	assertFile(t, filepath.Join(f.root, "calls"), "mktemp\n")
	assertFile(t, target, oldFile)
}

func TestInstallRejectsCorruptPayload(t *testing.T) {
	f := setup(t)
	f.archive(t, regularFile(member))
	target := filepath.Join(f.bin, "pgxgen")
	require.NoError(t, os.WriteFile(target, []byte(oldFile), 0o755))
	// A stored gzip block allows damage to just the payload, preserving
	// the tar headers and compressed stream but invalidating the gzip CRC.
	archive := filepath.Join(f.root, "archive")
	payload, err := os.ReadFile(archive)
	require.NoError(t, err)
	start := bytes.Index(payload, []byte(newFile))
	require.NotEqual(t, -1, start)
	clear(payload[start : start+len(newFile)])
	require.NoError(t, os.WriteFile(archive, payload, 0o600))
	f.publishChecksums(t) // Test gzip integrity even for a matching checksum.
	f.run(t, "invalid gzip")
	assertFile(t, target, oldFile)
}

func TestInstallCleanupPreservesReplacements(t *testing.T) {
	f := setup(t)
	f.archive(t, regularFile(member))
	target := filepath.Join(f.bin, "pgxgen")
	require.NoError(t, os.WriteFile(target, []byte(oldFile), 0o755))
	f.stub(t, "install", `work=${3%/*}
mv "$work" "$FIXTURE/moved-work"
mkdir "$work"
echo keep > "$work/my-file"
mv "$4" "$FIXTURE/moved-stage"
echo keep > "$4"
exit 1`)
	f.execute(t, "cannot prepare")
	assertFile(t, target, oldFile)
	for _, pattern := range []string{filepath.Join(f.tmp, "*", "my-file"), filepath.Join(f.bin, ".pgxgen.*")} {
		paths, err := filepath.Glob(pattern)
		require.NoError(t, err)
		require.Len(t, paths, 1)
		assertFile(t, paths[0], "keep\n")
	}
}

func TestInstallDestinationBecomesDirectory(t *testing.T) {
	f := setup(t)
	f.archive(t, regularFile(member))
	f.stub(t, "mv", `mkdir "$3"
echo keep > "$3/other"
exec /bin/mv "$@"`)
	f.run(t, "cannot replace")
	target := filepath.Join(f.bin, "pgxgen")
	assertFile(t, filepath.Join(target, "other"), "keep\n")
	entries, err := os.ReadDir(target)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestInstallCleanupPreservesOtherFiles(t *testing.T) {
	f := setup(t)
	f.archive(t, regularFile(member))
	f.stub(t, "install", `mv "$3" "$FIXTURE/moved-file"
echo keep > "$3"
echo keep > "${3%/*}/other"
exit 1`)
	f.execute(t, "cannot prepare")
	dirs, err := os.ReadDir(f.tmp)
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	work := filepath.Join(f.tmp, dirs[0].Name())
	assertFile(t, filepath.Join(work, "pgxgen"), "keep\n")
	assertFile(t, filepath.Join(work, "other"), "keep\n")
	require.NoFileExists(t, filepath.Join(work, "release.json"))
	require.NoFileExists(t, filepath.Join(work, "checksums.txt"))
	require.NoFileExists(t, filepath.Join(work, "release.tar.gz"))
	entries, err := os.ReadDir(f.bin)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestInstallChecksumFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"missing asset", "checksums.txt"},
		{"duplicate asset", "checksums.txt"},
		{"download", "download failed"},
		{"wrong name", "checksums.txt"},
		{"empty", "checksums.txt"},
		{"malformed", "checksums.txt"},
		{"extra malformed", "checksums.txt"},
		{"null byte", "checksums.txt"},
		{"duplicate", "checksums.txt"},
		{"conflicting", "checksums.txt"},
		{"mismatch", "SHA-256 mismatch"},
		{"excessive", "checksums.txt is too large"},
		{"tool error", "cannot calculate SHA-256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.archive(t, regularFile(member))
			target := filepath.Join(f.bin, "pgxgen")
			require.NoError(t, os.WriteFile(target, []byte(oldFile), 0o755))
			for _, tool := range []string{"gzip", "tar"} {
				f.stub(t, tool, `touch "$FIXTURE/extracted"; exit 1`)
			}
			sumPath := filepath.Join(f.root, "checksums.txt")
			sums, err := os.ReadFile(sumPath)
			require.NoError(t, err)
			good := strings.Split(string(sums), "\n")[1]
			bad := strings.Repeat("0", 64) + "  " + archiveDir + ".tar.gz"
			list := good
			switch tc.name {
			case "missing asset", "duplicate asset":
				path := filepath.Join(f.root, "release.json")
				meta, err := os.ReadFile(path)
				require.NoError(t, err)
				if tc.name == "duplicate asset" {
					meta = bytes.ReplaceAll(meta, []byte(archiveDir+".tar.gz.sig"), []byte("checksums.txt"))
				} else {
					meta = bytes.ReplaceAll(meta, []byte("checksums.txt"), []byte("checksums.txt.sig"))
				}
				require.NoError(t, os.WriteFile(path, meta, 0o600))
			case "download":
				require.NoError(t, os.Remove(sumPath))
			case "wrong name":
				list += ".sig"
			case "empty":
				list = ""
			case "malformed":
				list = "z" + good[1:]
			case "null byte":
				list += "\x00"
			case "extra malformed":
				list += "\n" + bad[1:]
			case "duplicate":
				list += "\n" + good
			case "conflicting":
				list += "\n" + bad
			case "mismatch":
				list = bad
			case "excessive":
				list += strings.Repeat("\n", 65536)
			case "tool error":
				f.stub(t, "sha256sum", "exit 1")
			}
			if tc.name != "download" {
				require.NoError(t, os.WriteFile(sumPath, []byte(list), 0o600))
			}
			f.run(t, tc.want)
			require.NoFileExists(t, filepath.Join(f.root, "extracted"))
			assertFile(t, target, oldFile)
		})
	}
}

func TestInstallPlatforms(t *testing.T) {
	for _, tc := range []struct{ system, arch, suffix string }{
		{"Linux", "aarch64", "linux_arm64"},
		{"Darwin", "arm64", "darwin_arm64"},
		{"Darwin", "x86_64", "darwin_amd64"},
	} {
		t.Run(tc.suffix, func(t *testing.T) {
			f := setup(t)
			dir := "pgxgen_v0.6.0_" + tc.suffix
			f.stub(t, "uname", fmt.Sprintf(`if [[ ${1-} == -m ]]; then echo %s; else echo %s; fi`, tc.arch, tc.system))
			f.archive(t, regularFile(dir+"/pgxgen"))
			for _, name := range []string{"checksums.txt", "release.json"} {
				path := filepath.Join(f.root, name)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				data = bytes.ReplaceAll(data, []byte(archiveDir), []byte(dir))
				require.NoError(t, os.WriteFile(path, data, 0o600))
			}
			f.run(t, "")
			assertFile(t, filepath.Join(f.bin, "pgxgen"), newFile)
		})
	}
}
