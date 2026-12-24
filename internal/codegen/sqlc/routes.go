package sqlc

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tkcrm/pgxgen/internal/codegen/outputpath"
	"github.com/tkcrm/pgxgen/internal/config"
)

type queryRoute struct {
	owner, source, output string
	limit                 *int
	optional              bool
}

// MatchesQuery checks a file against a directory, individual path or glob,
// including paths that will only exist after rendering this run's SQL.
func MatchesQuery(configDir, source, file string) (bool, error) {
	name := filepath.Base(file)
	if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".down.sql") {
		return false, nil
	}
	path := resolveDir(configDir, file)
	key, err := outputpath.Resolve("", path)
	if err != nil {
		return false, err
	}
	files := QueryOverlay{key: {Path: path}}
	matched, err := files.match(resolveDir(configDir, source), false)
	return len(matched) != 0, err
}

// QuerySources returns the configured inputs for handwritten SQL. Keep an
// empty implicit directory for watch, but exclude exact paths inferred from
// custom_queries: those are outputs and cannot select handwritten neighbors.
func QuerySources(dir string, s *config.SchemaConfig) ([]string, error) {
	if s.Sqlc == nil {
		return nil, nil
	}
	routes, err := declaredRoutes(dir, s, s.ResolvedTables())
	if err != nil {
		return nil, err
	}
	sources := make([]string, len(routes))
	for i, route := range routes {
		sources[i] = resolveDir(dir, route.source)
	}
	return sources, nil
}

func declaredRoutes(dir string, s *config.SchemaConfig, tables []config.TableSettings) ([]queryRoute, error) {
	var routes []queryRoute
	for _, table := range tables {
		if table.QueriesDir != "" && table.OutputDir != "" {
			routes = append(routes, queryRoute{
				owner: fmt.Sprintf("table %q", table.Key), source: table.QueriesDir,
				output: table.OutputDir, limit: table.QueryParameterLimit,
			})
		}
	}
	if s.Sqlc == nil {
		return routes, nil
	}
	limit := getDefaults(s).QueryParameterLimit
	for i, pkg := range s.Sqlc.Packages {
		label := fmt.Sprintf("sqlc.packages[%d]", i)
		if strings.TrimSpace(pkg.OutputDir) == "" {
			return nil, fmt.Errorf("%s.output_dir is required", label)
		}
		if len(pkg.Queries) == 0 {
			return nil, fmt.Errorf("%s.queries must include at least one source", label)
		}
		if pkg.QueryParameterLimit != nil && *pkg.QueryParameterLimit < 0 {
			return nil, fmt.Errorf("%s.query_parameter_limit must be nonnegative", label)
		}
		for j, source := range pkg.Queries {
			if strings.TrimSpace(source) == "" {
				return nil, fmt.Errorf("%s.queries[%d] is required", label, j)
			}
			routes = append(routes, queryRoute{
				owner: label, source: source, output: pkg.OutputDir, limit: cmp.Or(pkg.QueryParameterLimit, limit),
			})
		}
	}

	if len(routes) == 0 && s.Defaults != nil && s.Defaults.QueriesDir != "" {
		if strings.TrimSpace(s.Defaults.QueriesDir) == "" || strings.TrimSpace(s.Defaults.OutputDir) == "" {
			return nil, errors.New("defaults.queries_dir requires a fixed defaults.output_dir or explicit sqlc.packages")
		}
		routes = append(routes, queryRoute{
			owner: "defaults", source: s.Defaults.QueriesDir, output: s.Defaults.OutputDir, limit: limit, optional: true,
		})
	}

	// Source discovery and sqlc both glob absolute paths. A metacharacter
	// in the project prefix could silently select an unrelated directory.
	if (len(routes) > 0 || len(s.CustomQueries) > 0) && strings.ContainsAny(dir, "*?[") {
		return nil, fmt.Errorf("sqlc requires a config directory without glob characters (* ? [), got %q", dir)
	}
	return routes, nil
}

func queryRoutes(dir string, s *config.SchemaConfig, tables []config.TableSettings) ([]queryRoute, error) {
	routes, err := declaredRoutes(dir, s, tables)
	if err != nil || s.Sqlc == nil {
		return routes, err
	}
	limit := getDefaults(s).QueryParameterLimit
	// Only declared inputs determine routing. An inferred file must not
	// broaden a glob or make a later custom query's destination ambiguous.
	declared := routes
	for i, q := range s.CustomQueries {
		source := filepath.Join(cmp.Or(q.OutputDir, s.ResolveQueriesDir(q.Table)), q.Filename())
		label := fmt.Sprintf("custom_queries[%d] %q", i, q.Name)
		route, err := customRoute(dir, source, declared)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		if route == nil {
			continue
		}
		if len(declared) == 0 {
			route.limit = limit
			if q.OutputDir == "" && q.Table != "" {
				route.output = s.ResolveOutputDir(config.ParseTableKey(q.Table).GoName())
			} else if s.Defaults != nil {
				route.output = s.Defaults.OutputDir
			}
		}
		if strings.TrimSpace(route.output) == "" {
			return nil, fmt.Errorf("%s: no Go output_dir for %q, configure sqlc.packages", label, source)
		}
		routes = append(routes, queryRoute{owner: label, source: literalPattern(source), output: route.output, limit: route.limit})
	}
	return routes, nil
}

var quoteGlob = strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]")

// Inferred paths name exactly one generated file. filepath.Glob uses
// brackets even on Windows, where a backslash is a directory separator.
func literalPattern(path string) string {
	path = quoteGlob.Replace(path)
	if filepath.Separator != '\\' {
		// A bracket expression also enables Glob for an existing file
		// when the only character that needs quoting is a backslash.
		path = strings.ReplaceAll(path, `\`, `[\\]`)
	}
	return path
}

// A matching source already includes the file. Otherwise add just that
// file to the only package, inheriting its parameter limit.
func customRoute(dir, file string, routes []queryRoute) (*queryRoute, error) {
	var first, matched string
	var only queryRoute
	var multiple bool
	for _, route := range routes {
		out, err := outputpath.Resolve(dir, route.output)
		if err != nil {
			return nil, err
		}
		if first == "" {
			first, only = out, route
		} else if first != out {
			multiple = true
		}
		ok, err := MatchesQuery(dir, route.source, file)
		if err != nil {
			return nil, fmt.Errorf("%s (%q): %w", route.owner, route.source, err)
		}
		if ok {
			if matched != "" && matched != out {
				return nil, fmt.Errorf("%q has conflicting destinations %q and %q", file, matched, out)
			}
			matched = out
		}
	}
	if matched != "" {
		return nil, nil
	}
	if multiple {
		return nil, fmt.Errorf("ambiguous destination for %q, add a matching source to sqlc.packages", file)
	}
	return &only, nil
}

// Prefer the planned path over an existing spelling of the same file.
// Distinct filenames linked to a managed output are checked by cleanup.
func (overlay QueryOverlay) alias(path string) string {
	if _, ok := overlay[path]; !ok {
		for key := range overlay {
			if strings.EqualFold(key, path) && sameFile(key, path) {
				return key
			}
		}
	}
	return path
}

// Resolve covers symlinks. For existing files use identity as well, so
// two hard links participate in the same package ownership check.
type queryFiles map[int64][]queryFile

type queryFile struct {
	path string
	info os.FileInfo
}

func (seen queryFiles) key(path string, info os.FileInfo) string {
	if info == nil {
		return path
	}
	size := info.Size()
	for _, prev := range seen[size] {
		if os.SameFile(prev.info, info) {
			return prev.path
		}
	}
	seen[size] = append(seen[size], queryFile{path, info})
	return path
}
