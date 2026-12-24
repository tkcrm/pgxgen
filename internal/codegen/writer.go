package codegen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
)

// WriteResults writes generation results to disk.
// If dryRun is true, prints diffs to stdout without writing.
func WriteResults(results []GenerationResult, dryRun bool) error {
	return WriteResultsContext(context.Background(), results, dryRun)
}

func WriteResultsContext(ctx context.Context, results []GenerationResult, dryRun bool) error {
	if !dryRun {
		return applyResults(ctx, results, os.Rename)
	}
	for _, r := range results {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.readErr != nil {
			return r.readErr
		}
		printDiff(r)
	}
	return nil
}

// PrepareResult creates a GenerationResult by comparing new content with existing file.
func PrepareResult(path string, content []byte) GenerationResult {
	result := GenerationResult{Path: path, Content: content, Action: ActionCreate}
	dest, err := outputpath.Resolve("", path)
	if err != nil {
		result.readErr = err
		return result
	}
	result.dest = dest
	info, err := os.Stat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return result
	}
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("output %q is not a regular file", path)
	}
	if err == nil {
		result.Existing, err = os.ReadFile(dest)
	}
	if err != nil {
		result.readErr = err
		return result
	}
	result.original = info
	result.setContent(content)
	return result
}

// Reuse the original snapshot when finalizing staged content.
func (r *GenerationResult) setContent(content []byte) {
	r.Content = content
	if r.original == nil {
		r.Action = ActionCreate
		return
	}
	r.Action = ActionUpdate
	if bytes.Equal(r.Existing, content) {
		r.Action = ActionUnchanged
	}
}

func printDiff(r GenerationResult) {
	switch r.Action {
	case ActionCreate:
		fmt.Printf("+++ %s (new file, %d bytes)\n", r.Path, len(r.Content))
	case ActionUpdate:
		fmt.Printf("~~~ %s (modified, %d → %d bytes)\n", r.Path, len(r.Existing), len(r.Content))
	case ActionDelete:
		fmt.Printf("--- %s (deleted)\n", r.Path)
	}
}
