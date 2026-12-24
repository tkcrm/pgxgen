package sqlparser

import (
	"slices"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
	"github.com/tkcrm/pgxgen/internal/sqlparser/pgtypes"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func postgresNonPublicObject(stmt *pg.RawStmt) bool {
	var schema string
	switch n := stmt.GetStmt().GetNode().(type) {
	case *pg.Node_CreateSchemaStmt:
		schema = n.CreateSchemaStmt.Schemaname
	case *pg.Node_CreateStmt:
		schema = n.CreateStmt.Relation.GetSchemaname()
	case *pg.Node_CreateEnumStmt:
		schema, _ = pgParseTypeName(n.CreateEnumStmt.TypeName)
	case *pg.Node_ViewStmt:
		schema = n.ViewStmt.View.GetSchemaname()
	}
	return schema != "" && schema != postgresDefaultSchema
}

// Keep the original database type key for model overrides. Only the SQL
// deparser needs the implicit public schema on declarations and casts.
func (p *postgresParser) sourceTypeName(t *pg.TypeName) string {
	if name, ok := p.implicitEnums[t]; ok {
		return name
	}
	return pgTypeName(t)
}

func (p *postgresParser) qualifyPostgresEnums(stmt *pg.Node, enums []*catalog.Enum) error {
	switch stmt.Node.(type) {
	case *pg.Node_CreateStmt, *pg.Node_AlterTableStmt, *pg.Node_IndexStmt, *pg.Node_ViewStmt:
	default:
		return nil
	}
	return protorange.Range(stmt.ProtoReflect(), func(path protopath.Values) error {
		msg, ok := path.Index(-1).Value.Interface().(protoreflect.Message)
		if !ok {
			return nil
		}
		t, ok := msg.Interface().(*pg.TypeName)
		if !ok || len(t.Names) != 1 {
			return nil
		}
		name := pgStringVal(t.Names[0])
		if !slices.ContainsFunc(enums, func(e *catalog.Enum) bool { return e.Name == name }) {
			return nil
		}
		// CREATE TABLE and ADD COLUMN treat unqualified serial as a
		// shorthand. Casts and ALTER COLUMN TYPE use normal type lookup.
		if typ, _ := postgresSerialType(name); typ != "" {
			if parent, ok := path.Index(-2).Value.Interface().(protoreflect.Message); ok {
				if col, ok := parent.Interface().(*pg.ColumnDef); ok && col.Colname != "" {
					return nil
				}
			}
		}
		// pg_catalog is implicitly searched before public. Oliphant keeps
		// unqualified text as one name even if public.text also exists.
		if p.builtinType(name) {
			return nil
		}
		if p.implicitEnums == nil {
			p.implicitEnums = make(map[*pg.TypeName]string)
		}
		p.implicitEnums[t] = name
		schema := pg.MakeStrNode(postgresDefaultSchema)
		t.Names = []*pg.Node{schema, t.Names[0]}
		return nil
	})
}

func (p *postgresParser) builtinType(name string) bool {
	if p.builtins == nil {
		p.builtins = make(map[string]bool)
	}
	if _, seen := p.builtins[name]; !seen {
		p.builtins[name] = pgtypes.IsBuiltin(name)
	}
	return p.builtins[name]
}

func (p *postgresParser) setColumnType(col *catalog.Column, typ *pg.TypeName) {
	schema, name := pgParseTypeName(typ.Names)
	// Only bind a bare name to a public enum already present when the
	// column was defined. A later CREATE TYPE cannot change its meaning.
	if builtin, known := p.builtins[name]; schema == "" && known && !builtin {
		schema = postgresDefaultSchema
	}
	col.TypeRef = catalog.TypeRef{Schema: schema, Name: name}
	col.Type = p.sourceTypeName(typ)
	col.FullType = deparseTypeName(typ)
	col.ArrayDims = len(typ.ArrayBounds)
	col.IsArray = col.ArrayDims > 0
}

// PostgreSQL recognizes these exact spellings only in column definitions.
func postgresSerialType(name string) (typ, full string) {
	switch name {
	case "serial2", "smallserial":
		return "int2", "smallint"
	case "serial4", "serial":
		return "int4", "int"
	case "serial8", "bigserial":
		return "int8", "bigint"
	}
	return "", ""
}
