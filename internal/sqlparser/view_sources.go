package sqlparser

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// FROM produces one ordered projection for SELECT * and separate ranges
// for alias.*. Only lookups use the map. A self-join contributes one range
// per occurrence, and USING can hide columns from * but not from alias.*.
type viewSources struct {
	engine  string
	columns []*catalog.Column
	byName  map[viewSourceName][]*catalog.Column
	outer   *viewSources
}

type viewSourceName struct{ schema, table string }

func newViewSources(engine string) *viewSources {
	return &viewSources{engine: engine, byName: make(map[viewSourceName][]*catalog.Column)}
}

func (s *viewSources) columnKey(name string) string {
	if s.engine == "mysql" {
		return strings.ToLower(name)
	}
	return s.sourceKey(name)
}

func (s *viewSources) sourceKey(name string) string {
	if s.engine == "sqlite" {
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 'a' - 'A'
			}
			return r
		}, name)
	}
	return name
}

// Copy type information without inheriting constraints, defaults or ownership.
func viewColumn(c *catalog.Column) *catalog.Column {
	return &catalog.Column{
		Name: c.Name, SQLCName: c.SQLCName, Type: c.Type, FullType: c.FullType, TypeRef: c.TypeRef, Length: c.Length,
		IsArray: c.IsArray, ArrayDims: c.ArrayDims, IsUnsigned: c.IsUnsigned, NotNull: c.NotNull,
	}
}

func viewRelation(engine string, cat *catalog.Catalog, schema, name, alias string) *viewSources {
	s := newViewSources(engine)
	schema = s.sourceKey(cmp.Or(schema, cat.DefaultSchema))
	name = s.sourceKey(name)
	var sources []*catalog.Column
	for _, ns := range cat.Schemas {
		if s.sourceKey(ns.Name) != schema {
			continue
		}
		for _, t := range ns.Tables {
			if s.sourceKey(t.Name) == name {
				sources = t.Columns
				break
			}
		}
		for _, v := range ns.Views {
			if s.sourceKey(v.Name) == name {
				sources = v.Columns
				break
			}
		}
		break
	}
	cols := copyViewColumns(sources)
	if alias == "" {
		s.byName[viewSourceName{schema, name}] = cols
	}
	s.byName[viewSourceName{table: s.sourceKey(cmp.Or(alias, name))}] = cols
	s.columns = cols
	return s
}

func (s *viewSources) lookup(schema, table string) []*catalog.Column {
	if table == "" {
		return s.columns
	}
	return s.byName[viewSourceName{s.sourceKey(schema), s.sourceKey(table)}]
}

func (s *viewSources) expand(schema, table string) []*catalog.Column {
	return copyViewColumns(s.lookup(schema, table))
}

func copyViewColumns(cols []*catalog.Column) []*catalog.Column {
	out := make([]*catalog.Column, len(cols))
	for i, col := range cols {
		out[i] = viewColumn(col)
	}
	return out
}

func (s *viewSources) column(schema, table, name string) *catalog.Column {
	cols := s.lookup(schema, table)
	for _, col := range cols {
		if s.columnKey(col.Name) == s.columnKey(name) {
			return viewColumn(col)
		}
	}
	if s.outer != nil && (table == "" || cols == nil) {
		return s.outer.column(schema, table, name)
	}
	return nil
}

// View column aliases are positional after expanding every star.
func viewNames(cols []*catalog.Column, names []string) []*catalog.Column {
	for i, name := range names {
		if i >= len(cols) {
			cols = append(cols, &catalog.Column{Type: "any", FullType: "any"})
		}
		cols[i].Name = name
		cols[i].SQLCName = ""
	}
	return cols
}

// An outer join can null every field in the operand, including fields
// omitted by an inner USING clause that are still visible through alias.*.
func (s *viewSources) makeNullable() {
	for _, col := range s.columns {
		col.NotNull = false
	}
	for _, cols := range s.byName {
		for _, col := range cols {
			col.NotNull = false
		}
	}
}

func (s *viewSources) join(right *viewSources, using []string, natural, nullableLeft, nullableRight bool) {
	if nullableLeft {
		s.makeNullable()
	}
	if nullableRight {
		right.makeNullable()
	}
	maps.Copy(s.byName, right.byName)
	s.columns = s.joinColumns(s.columns, right.columns, using, natural, nullableLeft, nullableRight)
}

func (s *viewSources) joinColumns(left, right []*catalog.Column, using []string, natural, nullableLeft, nullableRight bool) []*catalog.Column {
	rightJoin := nullableLeft && !nullableRight
	if !natural && len(using) == 0 {
		return append(left, right...)
	}
	if natural {
		for _, l := range left {
			if slices.ContainsFunc(right, func(r *catalog.Column) bool { return s.columnKey(l.Name) == s.columnKey(r.Name) }) {
				using = append(using, l.Name)
			}
		}
	}
	shared := make(map[string]bool, len(using))
	for _, name := range using {
		shared[s.columnKey(name)] = true
	}
	// SQLite keeps the left-hand column positions. PostgreSQL lists
	// common columns first in USING order; MySQL uses source order.
	var result []*catalog.Column
	if s.engine == "sqlite" {
		for _, col := range left {
			if nullableLeft && nullableRight && shared[s.columnKey(col.Name)] {
				// SQLite coalesces FULL JOIN keys and reports no declared type.
				col = &catalog.Column{Name: col.Name, SQLCName: col.SQLCName, Type: "any", FullType: "any"}
			} else if rightJoin && shared[s.columnKey(col.Name)] {
				for _, r := range right {
					if s.columnKey(r.Name) == s.columnKey(col.Name) {
						merged := viewColumn(r)
						merged.Name, merged.SQLCName = col.Name, col.SQLCName
						col = merged
						break
					}
				}
			}
			result = append(result, col)
		}
	} else {
		common := left
		if rightJoin {
			common = right
		}
		if s.engine == "mysql" {
			for _, col := range common {
				if shared[s.columnKey(col.Name)] {
					result = append(result, col)
				}
			}
		} else {
			for _, name := range using {
				for _, col := range common {
					if s.columnKey(name) == s.columnKey(col.Name) {
						result = append(result, col)
						break
					}
				}
			}
		}
		for _, col := range left {
			if !shared[s.columnKey(col.Name)] {
				result = append(result, col)
			}
		}
	}
	for _, col := range right {
		if !shared[s.columnKey(col.Name)] {
			result = append(result, col)
		}
	}
	return result
}
