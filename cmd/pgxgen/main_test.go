package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Re-enter the real main in a child so os.Exit, stdout and stderr are
// observed as a caller would see them. The child cannot fetch a release.
func TestMain(m *testing.M) {
	if reply := os.Getenv("PGXGEN_TEST_CLI_REPLY"); reply != "" {
		http.DefaultTransport = releaseReply(reply)
		version = "v1.2.3"
		main()
		return
	}
	os.Exit(m.Run())
}

type releaseReply string

func (reply releaseReply) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.URL.Path != "/repos/tkcrm/pgxgen/releases/latest" {
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	}
	w := httptest.NewRecorder()
	switch reply {
	case "current":
		_, _ = io.WriteString(w, `{"tag_name":"v1.2.3"}`)
	case "unavailable":
		http.Error(w, "fixture response body", http.StatusServiceUnavailable)
	case "blocked":
		<-req.Context().Done()
		return nil, req.Context().Err()
	default:
		return nil, errors.New("unexpected release lookup")
	}
	return w.Result(), nil
}

type command struct {
	dir         string
	reply       string
	interruptAt string
}

func (c command) run(t *testing.T, wantCode int, args ...string) (string, string) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = c.dir
	if c.reply == "" {
		c.reply = "offline"
	}
	cmd.Env = append(os.Environ(), "PGXGEN_TEST_CLI_REPLY="+c.reply)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	// Synchronize interrupts with a readiness message, without a sleep.
	var out strings.Builder
	reader := bufio.NewReader(stdout)
	for {
		line, err := reader.ReadString('\n')
		out.WriteString(line)
		if c.interruptAt != "" && strings.Contains(line, c.interruptAt) {
			require.NoError(t, cmd.Process.Signal(os.Interrupt))
			c.interruptAt = ""
		}
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	err = cmd.Wait()
	require.NoError(t, ctx.Err())
	require.Empty(t, c.interruptAt, "command stopped before interrupt: %s", stderr.String())
	if wantCode == 0 {
		require.NoError(t, err, "%s", stderr.String())
	} else {
		require.Error(t, err)
		require.True(t, strings.HasPrefix(stderr.String(), "error: "), "%s", stderr.String())
	}
	require.Equal(t, wantCode, cmd.ProcessState.ExitCode(), "%s", stderr.String())
	return out.String(), stderr.String()
}

func project(t *testing.T) command {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	require.NoError(t, os.WriteFile(path, []byte("keep"), 0o600))
	t.Cleanup(func() { require.Equal(t, "keep", read(t, path)) })
	return command{dir: dir}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func TestMigrationRetry(t *testing.T) {
	c := project(t)
	path := filepath.Join(c.dir, "pgxgen.yaml")
	const original = "# keep this comment\r\nversion: \"1\"\r\nsqlc: [{schema_dir: migrations}]\r\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))
	preview, diagnostics := c.run(t, 0, "migrate")
	require.Empty(t, diagnostics)
	require.True(t, strings.HasPrefix(preview, `version: "2"`), "%s", preview)
	require.Equal(t, original, read(t, path))
	require.NoFileExists(t, path+".v1.bak")

	stdout, stderr := c.run(t, 0, "migrate", "--in-place")
	require.Empty(t, stdout)
	require.Contains(t, stderr, "pgxgen.yaml.v1.bak")
	require.Equal(t, preview, read(t, path))
	require.Equal(t, original, read(t, path+".v1.bak"))

	stdout, stderr = c.run(t, 1, "migrate", "--in-place")
	require.Empty(t, stdout)
	require.Contains(t, stderr, `cannot migrate config version "2"`)
	require.Equal(t, preview, read(t, path))
	require.Equal(t, original, read(t, path+".v1.bak"))

	// An edited v1 file restored by the user must not overwrite the backup.
	const restored = original + "# local edits\n"
	require.NoError(t, os.WriteFile(path, []byte(restored), 0o600))
	stdout, stderr = c.run(t, 1, "migrate", "--in-place")
	require.Empty(t, stdout)
	require.Contains(t, stderr, "create v1 backup")
	require.Equal(t, restored, read(t, path))
	require.Equal(t, original, read(t, path+".v1.bak"))
}

func TestFormatCheckAndWrite(t *testing.T) {
	c := project(t)
	path := filepath.Join(c.dir, "query.sql")
	require.NoError(t, os.WriteFile(path, []byte("select 1;"), 0o600))
	stdout, stderr := c.run(t, 1, "fmt", "--check", ".")
	require.Contains(t, stdout, "query.sql")
	require.Contains(t, stderr, "1 file(s) not formatted")
	require.Equal(t, "select 1;", read(t, path))
	stdout, stderr = c.run(t, 0, "fmt", "--yes", ".")
	require.Contains(t, stdout, "formatted query.sql")
	require.Empty(t, stderr)
	require.Equal(t, "SELECT\n  1;\n", read(t, path))
	stdout, stderr = c.run(t, 0, "fmt", "--check", ".")
	require.Contains(t, stdout, "all files are formatted")
	require.Empty(t, stderr)
}

func TestFormatReadFailure(t *testing.T) {
	c := project(t)
	path := filepath.Join(c.dir, "query.sql")
	require.NoError(t, os.WriteFile(path, []byte("select 1;"), 0o600))
	link := filepath.Join(c.dir, "missing.sql")
	if err := os.Symlink("nowhere", link); err != nil {
		t.Skipf("cannot create broken symlink: %v", err)
	}
	for _, flag := range []string{"--check", "--yes"} {
		stdout, stderr := c.run(t, 1, "fmt", flag, ".")
		require.Contains(t, stderr, "read missing.sql")
		require.Contains(t, stdout, "query.sql")
		require.NotContains(t, stdout, "all files are formatted")
		require.Equal(t, "select 1;", read(t, path))
		require.NoFileExists(t, filepath.Join(c.dir, "nowhere"))
	}
}

func TestUpdate(t *testing.T) {
	c := project(t)
	c.reply = "current"
	stdout, stderr := c.run(t, 0, "update")
	require.Contains(t, stdout, "no update needed")
	require.Empty(t, stderr)
	c.reply = "unavailable"
	stdout, stderr = c.run(t, 1, "update")
	require.Contains(t, stdout, "Checking for new version")
	require.NotContains(t, stdout, "Update complete")
	require.Contains(t, stderr, "HTTP 503 Service Unavailable")
	require.NotContains(t, stderr+stdout, "fixture response body")
}

func TestWatchUnavailableSchema(t *testing.T) {
	c := project(t)
	require.NoError(t, os.WriteFile(filepath.Join(c.dir, "pgxgen.yaml"), []byte(`version: "2"
schemas: [{name: main, engine: sqlite, schema_dir: missing.sql}]
`), 0o600))
	stdout, stderr := c.run(t, 1, "watch")
	require.NotContains(t, stdout, "watching for changes")
	require.Contains(t, stderr, "missing.sql")
}
