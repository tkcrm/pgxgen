package catalog

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrNoPrimaryKey distinguishes an absent declaration from an unsafe one.
var ErrNoPrimaryKey = errors.New("no declared primary key")

// DeclarePrimaryKey preserves the parser's normal replay while recording a
// conflict for consumers that need a reliable key. DROP clears the old key.
func (t *Table) DeclarePrimaryKey(key *PrimaryKey) {
	if t.PrimaryKey != nil {
		key.Unresolved = "multiple PRIMARY KEY declarations"
	}
	t.PrimaryKey = key
}

// PrimaryKeyColumns resolves only declared, unambiguous keys. Unlike FindTable,
// a bare name cannot select the first of several tables for a write predicate.
func (c *Catalog) PrimaryKeyColumns(name string) ([]string, error) {
	table, err := c.UniqueTable(name)
	if err != nil {
		return nil, err
	}
	return table.PrimaryKeyColumns()
}

// UniqueTable rejects ambiguous bare names when a decision depends on
// looking up one specific table, including key inference and explain.
func (c *Catalog) UniqueTable(name string) (*Table, error) {
	schema, table, qualified := strings.CutLast(name, ".")
	if !qualified {
		table = name
	}
	var match *Table
	for _, s := range c.Schemas {
		if qualified && s.Name != schema {
			continue
		}
		for _, t := range s.Tables {
			if t.Name != table {
				continue
			}
			if match != nil {
				return nil, fmt.Errorf("ambiguous table %q: specify a unique schema-qualified table name", name)
			}
			match = t
		}
	}
	if match == nil {
		return nil, fmt.Errorf("table %q not found", name)
	}
	return match, nil
}

// PrimaryKeyColumns returns a fresh list in declaration order, using the same
// spellings as CRUD. A nil key and an unreliable declaration are distinct.
func (t *Table) PrimaryKeyColumns() ([]string, error) {
	name := t.Name
	if t.Schema != "" {
		name = t.Schema + "." + name
	}
	if t.KeyScopeError != "" {
		return nil, fmt.Errorf("table %q: %s", name, t.KeyScopeError)
	}
	key := t.PrimaryKey
	if key == nil {
		return nil, fmt.Errorf("table %q: %w", name, ErrNoPrimaryKey)
	}
	if key.Unresolved != "" {
		return nil, fmt.Errorf("table %q: %s", name, key.Unresolved)
	}
	if len(key.Columns) == 0 {
		return nil, fmt.Errorf("table %q has an unresolved primary key", name)
	}
	columns := make([]string, 0, len(key.Columns))
	for _, column := range key.Columns {
		var found *Column
		for _, col := range t.Columns {
			if col.Name == column {
				if found != nil {
					return nil, fmt.Errorf("table %q has ambiguous key column %q", name, column)
				}
				found = col
			}
		}
		if found == nil || !found.IsPrimary || strings.TrimSpace(column) == "" {
			return nil, fmt.Errorf("table %q has unresolved primary key column %q", name, column)
		}
		original := cmp.Or(found.OriginalName, found.Name)
		if slices.Contains(columns, original) {
			return nil, fmt.Errorf("table %q has duplicate primary key column %q", name, original)
		}
		columns = append(columns, original)
	}
	return columns, nil
}
