package sqlparser

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func (p *postgresParser) declarePrimaryKey(table *catalog.Table, key *catalog.PrimaryKey, index string) {
	if index != "" {
		// USING INDEX adopts an existing unique index, preserving its key order.
		// An absent or non-column index cannot safely identify a row.
		key.Name = cmp.Or(key.Name, index)
		key.Unresolved = fmt.Sprintf("cannot resolve PRIMARY KEY USING INDEX %q", index)
		for i, idx := range table.Indexes {
			if idx.Name != index {
				continue
			}
			if idx.IsUnique && len(idx.Columns) > 0 && len(idx.Expressions) == 0 && idx.Where == "" {
				key.Columns = slices.Clone(idx.Columns)
				key.Unresolved = ""
				table.Indexes = slices.Delete(table.Indexes, i, i+1)
			}
			break
		}
	}
	if key.Name == "" {
		// A later table rename does not rename the constraint or its backing index.
		if p.implicitKeyTables == nil {
			p.implicitKeyTables = make(map[*catalog.PrimaryKey]string)
		}
		p.implicitKeyTables[key] = table.Name
	}
	table.DeclarePrimaryKey(key)
}

func (p *postgresParser) primaryKeyMatches(key *catalog.PrimaryKey, name string) bool {
	if key == nil {
		return false
	}
	if key.Name != "" {
		return key.Name == name
	}
	original := p.implicitKeyTables[key]
	if name == original+"_pkey" {
		return true
	}
	// PostgreSQL may shorten long names and append a number on collisions.
	// If this could be the implicit key, do not infer a stale predicate.
	prefix, ok := strings.CutSuffix(strings.TrimRight(name, "0123456789"), "_pkey")
	const maxNameBytes = 63
	truncated := len(original)+len(name)-len(prefix) > maxNameBytes && strings.HasPrefix(original, prefix)
	if ok && (original == prefix || truncated) {
		key.Unresolved = fmt.Sprintf("cannot identify implicit PRIMARY KEY after change to %q", name)
	}
	return false
}

// ALTER INDEX also changes the name of its owning primary key constraint.
func (p *postgresParser) renameKeyIndex(cat *catalog.Catalog, schema, oldName, newName string) {
	for _, s := range cat.Schemas {
		if s.Name != schema {
			continue
		}
		for _, table := range s.Tables {
			if p.primaryKeyMatches(table.PrimaryKey, oldName) {
				table.PrimaryKey.Name = newName
				return
			}
			for _, idx := range table.Indexes {
				if idx.Name == oldName {
					idx.Name = newName
					return
				}
			}
		}
	}
}

// The catalog does not replay schema moves or drops. A new object can
// subsequently reuse an old name without inheriting its primary key.
func (p *postgresParser) invalidateSchemaKeys(cat *catalog.Catalog, name, operation string) {
	for _, schema := range cat.Schemas {
		if schema.Name == name {
			for _, table := range schema.Tables {
				p.invalidateTableKey(table, operation)
			}
		}
	}
}

func (p *postgresParser) invalidateTableKey(table *catalog.Table, operation string) {
	table.KeyScopeError = "cannot verify the key after " + operation
	// A subsequent DROP by the old name need not drop the original child.
	for _, parent := range p.parents[table] {
		parent.KeyScopeError = inheritedKeyError
	}
}

func (p *postgresParser) relationTable(cat *catalog.Catalog, relation *pg.RangeVar) *catalog.Table {
	return p.findTable(cat, cmp.Or(relation.GetSchemaname(), cat.DefaultSchema), relation.GetRelname())
}

const inheritedKeyError = "INHERIT includes child rows outside the parent's primary key"

func (p *postgresParser) createInheritance(cat *catalog.Catalog, child *catalog.Table, stmt *pg.CreateStmt) {
	if stmt.GetPartbound() != nil { // Declarative partitions enforce the parent's primary key.
		return
	}
	for _, relation := range stmt.GetInhRelations() {
		p.inherit(cat, child, relation.GetRangeVar(), true)
	}
}

func (p *postgresParser) inherit(cat *catalog.Catalog, child *catalog.Table, relation *pg.RangeVar, add bool) {
	parent := p.relationTable(cat, relation)
	if parent == nil {
		return
	}
	if child == nil || child.KeyScopeError != "" {
		// An untracked or ambiguous child cannot prove a later detachment.
		if add {
			parent.KeyScopeError = inheritedKeyError
		}
		return
	}
	if p.parents == nil {
		p.parents = make(map[*catalog.Table][]*catalog.Table)
	}
	if add {
		p.parents[child] = append(p.parents[child], parent)
	} else {
		p.parents[child] = slices.DeleteFunc(p.parents[child], func(t *catalog.Table) bool { return t == parent })
	}
}

// Resolve live children only after table drops, renames and key replacements.
func (p *postgresParser) checkInheritedKeys(cat *catalog.Catalog) {
	for _, schema := range cat.Schemas {
		for _, child := range schema.Tables {
			for _, parent := range p.parents[child] {
				parent.KeyScopeError = inheritedKeyError
			}
		}
	}
}
