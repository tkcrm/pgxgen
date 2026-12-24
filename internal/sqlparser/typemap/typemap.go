package typemap

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// Options configures Go type generation.
type Options struct {
	SqlPackage          string // "pgx/v5", "pgx/v4", "database/sql"
	EmitPointersForNull bool
	EnumNames           map[*catalog.Enum]string
	DefaultSchema       string // default database schema (e.g. "public" for PostgreSQL)
	// When provided, collect the actual Go types selected for each enum.
	UsedEnumTypes map[*catalog.Enum][]string
}

// TypeMapper maps SQL column types to Go types.
type TypeMapper interface {
	GoType(col *catalog.Column, enums []*catalog.Enum, opts Options) string
}

// NewTypeMapper creates a type mapper for the given database engine.
func NewTypeMapper(engine string) (TypeMapper, error) {
	switch engine {
	case "postgresql", "":
		return &postgresMapper{}, nil
	case "mysql":
		return &mysqlMapper{}, nil
	case "sqlite":
		return &sqliteMapper{}, nil
	default:
		return nil, fmt.Errorf("unsupported engine: %s", engine)
	}
}

func (o Options) enumType(enum *catalog.Enum, notNull bool) string {
	name := o.EnumNames[enum]
	if name == "" {
		schema := cmp.Or(o.DefaultSchema, "public")
		name = naming.Identifier(naming.Qualified(enum.Name, enum.Schema, schema))
	}
	if !notNull {
		name = "Null" + name
	}
	if used := o.UsedEnumTypes; used != nil && !slices.Contains(used[enum], name) {
		used[enum] = append(used[enum], name)
	}
	return name
}

type sqlDriver int

const (
	driverDatabaseSQL sqlDriver = iota
	driverPGXV4
	driverPGXV5
	driverLibPQ
)

func parseDriver(pkg string) sqlDriver {
	switch pkg {
	case "pgx/v4":
		return driverPGXV4
	case "pgx/v5":
		return driverPGXV5
	default:
		return driverDatabaseSQL
	}
}
