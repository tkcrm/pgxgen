package sqlc

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/sqlfmt/lexer"
)

// sqlc merges queries with identical basenames into one .sql.go file.
// Different spellings of the same Go filename cannot coexist in a package.
type queryFilenames map[string]string

func (names queryFilenames) add(file string) error {
	base := filepath.Base(file)
	if strings.HasPrefix(base, "_") {
		return fmt.Errorf("query file %q would generate %q, which Go ignores. Use a query filename without a leading underscore", file, base+".go")
	}
	// Use the smallest rune in each SimpleFold cycle, matching Go's
	// strings.EqualFold comparison without a pairwise scan.
	key := strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, base)
	if prev, ok := names[key]; ok && filepath.Base(prev) != base {
		return fmt.Errorf("query files %q and %q generate Go filenames that differ only in case. Rename one file or use separate packages", prev, file)
	}
	names[key] = file
	return nil
}

// sqlc reports only the second declaration and exits the process on a
// duplicate. Check each package's query namespace before invoking it.
func prepareQueries(configDir string, entries []sqlcSQLEntry) error {
	return resolveQueries(context.Background(), configDir, entries, nil, nil)
}

// The snapshot retains project paths. The private sqlc invocation receives
// explicit paths to the same queries, including freshly rendered files.
func resolveQueries(ctx context.Context, configDir string, entries []sqlcSQLEntry, overlay QueryOverlay, stage *sqlcStage) error {
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return err
	}
	owners := make(map[string]string)
	for i := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := &entries[i]
		files := entry.selected
		var filenames queryFilenames
		if files == nil {
			// Standalone generators have no SelectQueries preflight.
			filenames = make(queryFilenames)
			files, err = overlay.files(dir, entry.Queries)
		}
		if err != nil {
			return fmt.Errorf("resolve queries for %q: %w", entry.Gen.Go.Out, err)
		}
		out := entry.Gen.Go.Out
		names := make(map[string]string)
		var unique queryPaths
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			key, err := outputpath.Resolve("", file)
			if err != nil {
				return err
			}
			query, generated := overlay[key]
			if !generated && entry.plannedOnly[file] {
				continue
			}
			if previous, found := owners[key]; found {
				if previous != out {
					return fmt.Errorf("query file %q has conflicting destinations %q and %q", file, previous, out)
				}
				continue
			}
			if filenames != nil {
				if err := filenames.add(file); err != nil {
					return err
				}
			}
			owners[key] = out
			rel, err := filepath.Rel(dir, file)
			if err != nil {
				if stage == nil {
					return err
				}
				// Staged inputs may be on another volume. Keep the
				// absolute path in the snapshot and copy the input.
				rel = file
			}
			unique = append(unique, rel)
			data := query.Content
			if !generated {
				data, err = readQueryFile(file)
				if err != nil {
					return fmt.Errorf("read query file: %w", err)
				}
			}
			if stage != nil {
				if stage.checkDir != "" {
					// Preserve handwritten input names for sqlc diagnostics.
					if rel, err = filepath.Rel(stage.checkDir, file); err != nil {
						rel = file
					}
				}
				if err := stage.addQuery(i, rel, data, generated); err != nil {
					return err
				}
			}
			for j, name := range queryNames(string(data), lexer.Dialect(entry.Engine)) {
				origin := fmt.Sprintf("%q at %s (query %d)", name, file, j+1)
				constant := queryConstant(name, entry.Gen.Go.EmitExportedQueries)
				if other, exists := names[constant]; exists {
					return fmt.Errorf("conflicting queries for %q: %s and %s both generate %q", out, other, origin, constant)
				}
				names[constant] = origin
			}
		}
		if len(unique) == 0 && len(entry.plannedOnly) > 0 {
			return fmt.Errorf("no SQL queries for %q after rendering templates", out)
		}
		// Use explicit paths in the snapshot when filtering stale files
		// or deduplicating overlapping directories and globs.
		if entry.filtered || len(unique) != len(files) {
			entry.Queries = unique
		}
	}
	return nil
}

// A handwritten query can be replaced between selection and rendering.
// Do not block the watcher on an input such as a named pipe.
func readQueryFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular query file at %q", path)
	}
	return os.ReadFile(path)
}

// QueryFiles applies sqlc's non-recursive discovery and case-sensitive exclusions.
func QueryFiles(dir, source string) ([]string, error) {
	return QueryOverlay(nil).files(dir, queryPaths{source})
}

// QueryOverlay maps resolved output paths to the SQL rendered in this run.
type QueryOverlay map[string]File

func (overlay QueryOverlay) files(dir string, paths queryPaths) ([]string, error) {
	var files []string
	add := func(path string, mode os.FileMode) error {
		if !strings.HasPrefix(filepath.Base(path), ".") && strings.HasSuffix(path, ".sql") && !strings.HasSuffix(path, ".down.sql") {
			if mode&os.ModeSymlink != 0 {
				info, err := os.Stat(path)
				if err != nil {
					return err
				}
				mode = info.Mode()
			}
			if !mode.IsRegular() {
				return fmt.Errorf("expected a regular query file at %q", path)
			}
			files = append(files, path)
		}
		return nil
	}
	for _, source := range paths {
		start := len(files)
		pattern := resolveDir(dir, source)
		planned, err := overlay.match(pattern, true)
		if err != nil {
			return nil, err
		}
		matches := []string{pattern}
		if strings.ContainsAny(pattern, "*?[]") {
			var err error
			matches, err = filepath.Glob(pattern)
			if err != nil {
				return nil, err
			}
		}
		for _, path := range matches {
			info, err := os.Stat(path)
			if errors.Is(err, os.ErrNotExist) && len(planned) != 0 {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				if err := add(path, info.Mode()); err != nil {
					return nil, err
				}
				continue
			}
			listing, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			for _, item := range listing {
				if !item.IsDir() {
					if err := add(filepath.Join(path, item.Name()), item.Type()); err != nil {
						return nil, err
					}
				}
			}
		}
		for _, path := range planned {
			if err := add(path, 0); err != nil {
				return nil, err
			}
		}
		slices.Sort(files[start:])
	}
	return files, nil
}

// Resolve wildcard directory components before comparing physical paths.
// For queries/*/*.sql, queries/alias may point outside queries. Glob on
// the full pattern alone cannot discover a file we have not written yet.
type queryPattern struct {
	logical, physical string
}

func queryPatterns(pattern string) ([]queryPattern, error) {
	absolute, err := filepath.Abs(pattern)
	if err != nil {
		return nil, err
	}
	var patterns []queryPattern
	add := func(path string) error {
		resolved, err := outputpath.Resolve("", path)
		if err != nil {
			return err
		}
		patterns = append(patterns, queryPattern{path, resolved})
		return nil
	}
	if err := add(absolute); err != nil {
		return nil, err
	}
	for dir := absolute; strings.ContainsAny(dir, "*?[]"); dir = filepath.Dir(dir) {
		if !strings.ContainsAny(filepath.Base(dir), "*?[]") {
			continue
		}
		matches, err := filepath.Glob(dir)
		if err != nil {
			return nil, err
		}
		for _, match := range matches {
			info, err := os.Stat(match)
			if err != nil || !info.IsDir() {
				continue
			}
			suffix := strings.TrimPrefix(absolute, dir)
			if err := add(filepath.Join(match, suffix)); err != nil {
				return nil, err
			}
		}
	}
	return patterns, nil
}

func (p queryPattern) matches(path, logical string) (bool, error) {
	if ok, err := filepath.Match(p.logical, logical); ok || err != nil {
		return ok, err
	}
	if ok, err := filepath.Match(p.physical, path); ok || err != nil {
		return ok, err
	}
	// A directory registered as Q can also be addressed as q on a
	// case-insensitive volume. Check its identity even for a future file.
	if !strings.ContainsAny(p.physical, "*?[]") && sameFile(p.physical, path) {
		return true, nil
	}
	dir := filepath.Dir(p.physical)
	if strings.ContainsAny(dir, "*?[]") {
		return false, nil
	}
	ok, err := filepath.Match(filepath.Base(p.physical), filepath.Base(path))
	return ok && sameFile(dir, filepath.Dir(path)), err
}

func sameFile(a, b string) bool {
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

// Existing files retain their spelling, including symlinks, and read
// their new contents through the resolved key in resolveQueries.
func (overlay QueryOverlay) match(pattern string, missingOnly bool) ([]string, error) {
	if len(overlay) == 0 {
		return nil, nil
	}
	patterns, err := queryPatterns(pattern)
	if err != nil {
		return nil, err
	}
	var found []string
	for path, query := range overlay {
		file, err := filepath.Abs(query.Path)
		if err != nil {
			return nil, err
		}
		for _, p := range patterns {
			ok, err := p.matches(path, file)
			if err == nil && !ok {
				ok, err = p.matches(filepath.Dir(path), filepath.Dir(file))
			}
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			if !missingOnly {
				found = append(found, path)
				break
			}
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				if p.physical == filepath.Dir(path) {
					file = filepath.Join(p.logical, filepath.Base(path))
				} else if filepath.Dir(p.physical) == filepath.Dir(path) {
					file = filepath.Join(filepath.Dir(p.logical), filepath.Base(path))
				}
				found = append(found, file)
			} else if err != nil {
				return nil, err
			}
			break
		}
	}
	return found, nil
}

// sqlc emits a package-level constant for each query. Its default name
// lowercases only the first rune and escapes reserved identifiers.
func queryConstant(name string, exported bool) string {
	runes := []rune(name)
	if exported {
		runes[0] = unicode.ToTitle(runes[0])
		return string(runes)
	}
	runes[0] = unicode.ToLower(runes[0])
	key := string(runes)
	if token.Lookup(key).IsKeyword() || key == "q" || key == "any" {
		return key + "_"
	}
	return key
}

func queryNames(sql string, dialect lexer.Dialect) []string {
	statements, err := lexer.Statements(sql, dialect)
	if err != nil {
		// Defer SQL syntax diagnostics to sqlc.
		return nil
	}
	var names []string
	for _, stmt := range statements {
		if name, _ := annotation(stmt, dialect); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// sqlc reads annotations one line at a time, starting at the first column.
// Words from separate lines of a block comment cannot form a declaration.
func annotation(stmt string, dialect lexer.Dialect) (string, string) {
	for line := range strings.SplitSeq(stmt, "\n") {
		hash := dialect == lexer.DialectMySQL && strings.HasPrefix(line, "# name: ")
		if !hash && !strings.HasPrefix(line, "-- name: ") && !strings.HasPrefix(line, "/* name: ") {
			continue
		}
		fields := strings.Split(strings.TrimSpace(line), " ")
		if fields[0] == "/*" {
			fields = fields[:len(fields)-1]
		}
		if len(fields) != 4 {
			continue
		}
		command := strings.TrimSpace(fields[3])
		if strings.HasPrefix(command, ":") {
			return fields[2], command
		}
	}
	return "", ""
}

// UsesCopyFrom checks a rendered custom batch template, where the author
// can replace the built-in :copyfrom annotation with an ordinary :exec.
func UsesCopyFrom(sql, engine string) bool {
	dialect := lexer.Dialect(engine)
	statements, err := lexer.Statements(sql, dialect)
	if err != nil {
		// Leave SQL syntax errors to sqlc, but still check the leading annotation.
		statements = []string{sql}
	}
	for _, stmt := range statements {
		if _, cmd := annotation(stmt, dialect); cmd == ":copyfrom" {
			return true
		}
	}
	return false
}
