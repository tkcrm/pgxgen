package ver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/pkg/logger"
)

func testBinaryName() string {
	if runtime.GOOS == "windows" {
		return "pgxgen.exe"
	}
	return "pgxgen"
}

func testReleaseName() string { return "pgxgen_v1.0.0_" + runtime.GOOS + "_" + runtime.GOARCH }

func archiveFixture(t *testing.T, kinds ...byte) []byte {
	t.Helper()
	return archiveFixtureFor(t, testReleaseName(), testBinaryName(), kinds...)
}

func archiveFixtureFor(t *testing.T, dirName, binaryName string, kinds ...byte) []byte {
	t.Helper()
	var body bytes.Buffer
	gz := gzip.NewWriter(&body)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: dirName + "/README.md", Size: 3}))
	_, err := tw.Write([]byte("doc"))
	require.NoError(t, err)
	for _, kind := range kinds {
		h := &tar.Header{Name: dirName + "/" + binaryName, Typeflag: kind}
		if kind == tar.TypeReg {
			h.Size = 3
		}
		if kind == tar.TypeSymlink {
			h.Linkname = "../../other"
		}
		require.NoError(t, tw.WriteHeader(h))
		if h.Size > 0 {
			_, err = tw.Write([]byte("new"))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return body.Bytes()
}

type updateFixture struct {
	client    *releaseClient
	exe       string
	downloads atomic.Int32
}

func newUpdateFixture(t *testing.T, metadata, archive http.HandlerFunc) *updateFixture {
	t.Helper()
	return newReleaseFixture(t, testReleaseName(), metadata, archive, nil)
}

func serveChecksums(dir string, archive []byte) http.HandlerFunc {
	return serveBody(fmt.Appendf(nil, "%x  %s.tar.gz\n", sha256.Sum256(archive), dir))
}

func newReleaseFixture(t *testing.T, dirName string, metadata, archive, checksums http.HandlerFunc) *updateFixture {
	t.Helper()
	dir := t.TempDir()
	f := &updateFixture{client: newReleaseClient(), exe: filepath.Join(dir, testBinaryName())}
	require.NoError(t, os.WriteFile(f.exe, []byte("old"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".pgxgen-update-unrelated"), []byte("keep"), 0o600))
	mux := http.NewServeMux()
	server := httptest.NewTestServer(t, mux)
	f.client.client = server.Client()
	f.client.latestURL = server.URL + "/latest"
	f.client.executable = func() (string, error) { return f.exe, nil }
	if metadata == nil {
		metadata = func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"tag_name":"v1.0.0","assets":[
				{"name":"%s.tar.gz","browser_download_url":"%s/archive"},
				{"name":"checksums.txt","browser_download_url":"%s/checksums"}
			]}`, dirName, server.URL, server.URL)
		}
	}
	if checksums == nil {
		checksums = serveChecksums(dirName, archiveFixture(t, tar.TypeReg))
	}
	mux.HandleFunc("/latest", metadata)
	mux.HandleFunc("/checksums", checksums)
	mux.HandleFunc("/archive", func(w http.ResponseWriter, r *http.Request) {
		f.downloads.Add(1)
		if archive == nil {
			t.Error("unexpected download")
			return
		}
		archive(w, r)
	})
	return f
}

func (f *updateFixture) checkFiles(t *testing.T, want string) {
	t.Helper()
	data, err := os.ReadFile(f.exe)
	require.NoError(t, err)
	require.Equal(t, want, string(data))
	entries, err := os.ReadDir(filepath.Dir(f.exe))
	require.NoError(t, err)
	require.Len(t, entries, 2)
	other, err := os.ReadFile(filepath.Join(filepath.Dir(f.exe), ".pgxgen-update-unrelated"))
	require.NoError(t, err)
	require.Equal(t, "keep", string(other))
}

func serveBody(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }
}

func TestCheckAndUpdateVersion(t *testing.T) {
	for _, tc := range []struct {
		current, want string
		downloads     int32
	}{
		{"v0.9.0", "new", 1}, {"v1.0.0", "old", 0}, {"v1.1.0", "old", 0},
	} {
		t.Run(tc.current, func(t *testing.T) {
			f := newUpdateFixture(t, nil, serveBody(archiveFixture(t, tar.TypeReg)))
			require.NoError(t, f.client.checkAndUpdateVersion(t.Context(), logger.New(), tc.current))
			require.Equal(t, tc.downloads, f.downloads.Load())
			f.checkFiles(t, tc.want)
		})
	}
}

func TestUpdateResponseFailures(t *testing.T) {
	status := func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	}
	valid := archiveFixture(t, tar.TypeReg)
	short := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(valid)+10))
		_, _ = w.Write(valid)
	}
	for _, tc := range []struct {
		name              string
		metadata, archive http.HandlerFunc
		body              []byte
		want              string
	}{
		{"metadata status", status, nil, nil, "503 Service Unavailable"},
		{"malformed metadata", serveBody([]byte(`{"tag_name":`)), nil, nil, "decode latest release"},
		{"invalid version", serveBody([]byte(`{"tag_name":"bad"}`)), nil, nil, "invalid version"},
		{"missing asset", serveBody([]byte(`{"tag_name":"v1.0.0"}`)), nil, nil, "not found"},
		{"archive status", nil, status, nil, "503 Service Unavailable"},
		{"incomplete transfer", nil, short, nil, "unexpected EOF"},
		{"trailing garbage", nil, nil, append(bytes.Clone(valid), 1), "unexpected data"},
		{"truncated gzip footer", nil, nil, valid[:len(valid)-2], "unexpected EOF"},
		{"missing binary", nil, nil, archiveFixture(t), "not found"},
		{"duplicate binary", nil, nil, archiveFixture(t, tar.TypeReg, tar.TypeReg), "duplicate"},
		{"linked binary", nil, nil, archiveFixture(t, tar.TypeSymlink), "regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var checksums http.HandlerFunc
			if tc.body != nil {
				// Valid digest, malformed tarball. Reach the extraction checks.
				tc.archive = serveBody(tc.body)
				checksums = serveChecksums(testReleaseName(), tc.body)
			}
			f := newReleaseFixture(t, testReleaseName(), tc.metadata, tc.archive, checksums)
			err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
			require.ErrorContains(t, err, tc.want)
			f.checkFiles(t, "old")
		})
	}
}

func TestUpdateLimits(t *testing.T) {
	valid := archiveFixture(t, tar.TypeReg)
	chunked := func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		serveBody(valid)(w, r)
	}
	for _, tc := range []struct {
		name      string
		configure func(*releaseClient)
		want      string
	}{
		{"metadata", func(c *releaseClient) { c.metadata.bytes = 10 }, "exceeds 10 bytes"},
		{"checksums", func(c *releaseClient) { c.checksums.bytes = 12 }, "exceeds 12 bytes"},
		{"archive", func(c *releaseClient) { c.archive.bytes = 12 }, "exceeds 12 bytes"},
		{"expanded", func(c *releaseClient) { c.extraction.bytes = 2048 }, "expanded archive exceeds"},
		{"extraction timeout", func(c *releaseClient) { c.extraction.timeout = 0 }, "deadline exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpdateFixture(t, nil, chunked)
			tc.configure(f.client)
			err := f.client.checkAndUpdateVersion(t.Context(), logger.New(), "v0.9.0")
			require.ErrorContains(t, err, tc.want)
			f.checkFiles(t, "old")
		})
	}
}

func TestUpdateStalledBodies(t *testing.T) {
	for _, target := range []string{"metadata", "archive", "checksums"} {
		for _, stop := range []string{"deadline", "cancel"} {
			t.Run(target+"/"+stop, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				closed := make(chan struct{})
				stall := func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, strings.Repeat("a", 64))
					w.(http.Flusher).Flush()
					if stop == "cancel" {
						cancel()
					}
					select {
					case <-r.Context().Done():
						close(closed)
					case <-time.After(3 * time.Second):
						t.Error("request body was not closed")
					}
				}
				var metadata, archive, checksums http.HandlerFunc
				switch target {
				case "metadata":
					metadata = stall
				case "checksums":
					checksums = stall
				case "archive":
					archive = stall
				}
				f := newReleaseFixture(t, testReleaseName(), metadata, archive, checksums)
				f.client.checksums.timeout = 300 * time.Millisecond
				f.client.metadata.timeout = 300 * time.Millisecond
				f.client.archive.timeout = 300 * time.Millisecond
				err := f.client.checkAndUpdateVersion(ctx, logger.New(), "v0.9.0")
				if stop == "deadline" {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.ErrorIs(t, err, context.Canceled)
				}
				select {
				case <-closed:
				case <-time.After(2 * time.Second):
					t.Fatal("server request was not canceled")
				}
				f.checkFiles(t, "old")
			})
		}
	}
}
