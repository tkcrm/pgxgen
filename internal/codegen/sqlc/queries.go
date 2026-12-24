package sqlc

import (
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

// sqlc reports only the second declaration and exits the process on a
// duplicate. Check each package's query namespace before invoking it.
func prepareQueries(configDir string, entries []sqlcSQLEntry) error {
	return resolveQueries(configDir, entries, nil, nil)
}

// The snapshot retains project paths. The private sqlc invocation receives
// explicit paths to the same queries, including freshly rendered files.
func resolveQueries(configDir string, entries []sqlcSQLEntry, overlay QueryOverlay, stage *sqlcStage) error {
	dir, err := filepath.Abs(configDir)
	if err != nil {
		return err
	}
	owners := make(map[string]string)
	for i := range entries {
		entry := &entries[i]
		files, err := overlay.files(dir, entry.Queries)
		if err != nil {
			return fmt.Errorf("resolve queries for %q: %w", entry.Gen.Go.Out, err)
		}
		out := entry.Gen.Go.Out
		names := make(map[string]string)
		var unique queryPaths
		for _, file := range files {
			key, err := outputpath.Resolve("", file)
			if err != nil {
				return err
			}
			if previous, found := owners[key]; found {
				if previous != out {
					return fmt.Errorf("query file %q has conflicting destinations %q and %q", file, previous, out)
				}
				continue
			}
			owners[key] = out
			rel, err := filepath.Rel(dir, file)
			if err != nil {
				return err
			}
			unique = append(unique, rel)
			query, generated := overlay[key]
			data := query.Content
			if !generated {
				data, err = os.ReadFile(file)
				if err != nil {
					return fmt.Errorf("read query file: %w", err)
				}
			}
			if stage != nil {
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
		// Keep the original directory form unless expansion would pick up
		// the same file twice (for example, queries/ and queries/*.sql).
		if len(unique) != len(files) {
			entry.Queries = unique
		}
	}
	return nil
}

// Match sqlc's non-recursive discovery and case-sensitive exclusions.
func queryFiles(dir string, paths queryPaths) ([]string, error) {
	return QueryOverlay(nil).files(dir, paths)
}

// QueryOverlay maps resolved output paths to the SQL rendered in this run.
type QueryOverlay map[string]File

func (overlay QueryOverlay) files(dir string, paths queryPaths) ([]string, error) {
	var files []string
	add := func(path string) {
		if !strings.HasPrefix(filepath.Base(path), ".") && strings.HasSuffix(path, ".sql") && !strings.HasSuffix(path, ".down.sql") {
			files = append(files, path)
		}
	}
	for _, source := range paths {
		start := len(files)
		pattern := resolveDir(dir, source)
		planned, err := overlay.match(pattern)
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
				add(path)
				continue
			}
			listing, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			for _, item := range listing {
				if !item.IsDir() {
					add(filepath.Join(path, item.Name()))
				}
			}
		}
		for _, path := range planned {
			add(path)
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
	return filepath.Match(p.physical, path)
}

// Existing files retain their spelling, including symlinks, and read
// their new contents through the resolved key in resolveQueries.
func (overlay QueryOverlay) match(pattern string) ([]string, error) {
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
