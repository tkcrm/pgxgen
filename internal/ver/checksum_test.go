package ver

import (
	"archive/tar"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func TestUpdateReleaseAssets(t *testing.T) {
	name := testReleaseName() + ".tar.gz"
	for _, tc := range []struct {
		name   string
		assets []string
		want   string
	}{
		{"missing checksum file", []string{name, "checksums.txt.sig"}, "checksums.txt not found"},
		{"duplicate checksum file", []string{name, "checksums.txt", "checksums.txt"}, "duplicate release asset checksums.txt"},
		{"duplicate archive", []string{name, name, "checksums.txt"}, "duplicate release asset " + name},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := func(w http.ResponseWriter, r *http.Request) {
				entries := make([]string, 0, len(tc.assets))
				for _, asset := range tc.assets {
					entries = append(entries, fmt.Sprintf(`{"name":%q,"browser_download_url":"http://%s/archive"}`, asset, r.Host))
				}
				_, _ = fmt.Fprintf(w, `{"tag_name":"v1.0.0","assets":[%s]}`, strings.Join(entries, ","))
			}
			f := newUpdateFixture(t, metadata, serveBody(archiveFixture(t, tar.TypeReg)))
			err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
			require.ErrorContains(t, err, tc.want)
			require.Zero(t, f.downloads.Load())
			f.checkFiles(t, "old")
		})
	}
}

func TestUpdateChecksums(t *testing.T) {
	archive := archiveFixture(t, tar.TypeReg)
	name := testReleaseName() + ".tar.gz"
	good := fmt.Sprintf("%x  %s", sha256.Sum256(archive), name)
	bad := strings.Repeat("0", 64) + "  " + name
	for _, tc := range []struct {
		name string
		list string
		want string
	}{
		{"missing entry", good + ".sig", "no checksum"},
		{"wrong version", strings.Replace(good, "v1.0.0", "v1.0.1", 1), "no checksum"},
		{"empty", "", "malformed"},
		{"invalid hex", "z" + good[1:], "malformed"},
		{"wrong separator", strings.Replace(good, "  ", " ", 1), "malformed"},
		{"extra malformed", good + "\n" + bad[1:], "malformed"},
		{"null byte", good + "\x00", "malformed"},
		{"duplicate", good + "\n" + good, "duplicate checksum"},
		{"conflicting", bad + "\n" + good, "duplicate checksum"},
		{"mismatch", bad, "SHA-256 mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseFixture(t, testReleaseName(), nil, serveBody(archive), serveBody([]byte(tc.list)))
			// If the archive reached extraction, its size check would fail.
			f.client.extraction.bytes = 1
			err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "checksums.txt")
			require.ErrorContains(t, err, name)
			f.checkFiles(t, "old")
		})
	}
}

func TestUpdateReleasePlatforms(t *testing.T) {
	for _, platform := range []struct{ os, arch, binary string }{
		{"linux", "amd64", "pgxgen"},
		{"linux", "arm64", "pgxgen"},
		{"darwin", "amd64", "pgxgen"},
		{"darwin", "arm64", "pgxgen"},
		{"windows", "amd64", "pgxgen.exe"},
	} {
		dir := "pgxgen_v1.0.0_" + platform.os + "_" + platform.arch
		t.Run(dir, func(t *testing.T) {
			body := archiveFixtureFor(t, dir, platform.binary, tar.TypeReg)
			list := fmt.Sprintf("%x  %s.tar.gz.sig\n%x  %s.tar.gz", sha256.Sum256(nil), dir, sha256.Sum256(body), dir)
			f := newReleaseFixture(t, dir, nil, serveBody(body), serveBody([]byte(list)))
			f.client.platform, f.client.arch = platform.os, platform.arch
			require.NoError(t, f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0"))
			f.checkFiles(t, "new")
		})
	}
}
