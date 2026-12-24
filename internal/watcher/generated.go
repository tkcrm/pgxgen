package watcher

import (
	"crypto/sha256"
	"errors"
	"os"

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

// Check the whole burst after the worker returns. A later manual edit or a
// change to an unrelated migration in the same burst still needs a run.
func (written generatedSQL) matchesAll(changed map[string]bool) bool {
	for path := range changed {
		change, ok := written[path]
		if !ok {
			return false
		}
		info, err := os.Lstat(path)
		if change.deleted && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || change.deleted || !info.Mode().IsRegular() || info.Size() != change.size {
			return false
		}
		data, err := os.ReadFile(path)
		if err != nil || sha256.Sum256(data) != change.sum {
			return false
		}
	}
	return true
}
