package watcher

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen"
	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/sqlparser"
)

// A migration directory can also contain generated SQL. Remember only the
// changes from this invocation, never assume ownership from a filename suffix.
type generatedSQL map[string]sqlChange

type sqlChange struct {
	deleted bool
	size    int64
	sum     [sha256.Size]byte
}

func writtenSQL(results []codegen.GenerationResult) generatedSQL {
	written := make(generatedSQL)
	for _, result := range results {
		if result.Action == codegen.ActionUnchanged || !sqlparser.IsMigrationFile(result.Path) {
			continue
		}
		path, err := outputpath.Resolve("", result.Path)
		if err == nil {
			written[path] = sqlChange{
				deleted: result.Action == codegen.ActionDelete,
				size:    int64(len(result.Content)),
				sum:     sha256.Sum256(result.Content),
			}
		}
	}
	return written
}

// A query directory and an output directory can refer to the same
// directory with different case. Confirm identity on the actual volume.
func (written generatedSQL) lookup(path string) (sqlChange, bool) {
	if change, ok := written[path]; ok {
		return change, true
	}
	for output, change := range written {
		if !strings.EqualFold(output, path) {
			continue
		}
		if change.deleted {
			if filepath.Base(output) == filepath.Base(path) && sameEntry(filepath.Dir(output), filepath.Dir(path)) {
				return change, true
			}
		} else if sameEntry(output, path) {
			return change, true
		}
	}
	return sqlChange{}, false
}

// Prefer the latest change when reporting the reason for a run. If
// that event came from the generator, look for another input in the burst.
func (written generatedSQL) trigger(latest string, changed map[string]bool) string {
	if latest != "" && !written.matches(latest) {
		return latest
	}
	for path := range changed {
		if path != latest && !written.matches(path) {
			return path
		}
	}
	return ""
}

// A manual edit made after generation still needs its own run.
func (written generatedSQL) matches(path string) bool {
	change, ok := written.lookup(path)
	if !ok {
		return false
	}
	info, err := os.Lstat(path)
	if change.deleted {
		return errors.Is(err, os.ErrNotExist)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != change.size {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && sha256.Sum256(data) == change.sum
}
