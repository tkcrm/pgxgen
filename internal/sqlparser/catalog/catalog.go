package catalog

import "strings"

// Catalog represents the parsed database schema.
type Catalog struct {
	DefaultSchema string
	Schemas       []*Schema
}

// Schema represents a database schema containing tables, views, and types.
type Schema struct {
	Name       string
	Tables     []*Table
	Views      []*View
	Enums      []*Enum
	Extensions []string
}

// Table represents a database table.
type Table struct {
	Name          string
	Schema        string
	Columns       []*Column
	Comment       string
	PrimaryKey    *PrimaryKey
	KeyScopeError string // The table itself cannot guarantee a unique row for key-based queries.
	Indexes       []*Index
	ForeignKeys   []*ForeignKey
	Uniques       []*UniqueConstraint
	Checks        []*CheckConstraint
	WithoutRowID  bool // SQLite table options
	Strict        bool
}

// View represents a database view.
type View struct {
	DependsOn       []*View // referenced views, in stable query traversal order
	Name            string
	Schema          string
	Columns         []*Column
	Comment         string
	Query           string   // the SELECT statement defining the view
	ExplicitColumns []string // names supplied in CREATE VIEW ... (names) AS ...
	SQLCColumns     []string // original names retained by sqlc across SQLite column renames
}

// TypeRef keeps SQL identifier components separate even when names contain dots.
type TypeRef struct {
	Schema, Name string
}

// Column represents a column in a database table.
type Column struct {
	Name         string
	OriginalName string  // original spelling when the dialect normalizes the column name
	SQLCName     string  // sqlc identifier when its normalization differs from Name
	Type         string  // raw SQL type name, e.g. "UUID", "VARCHAR(255)", "TIMESTAMP"
	FullType     string  // full SQL type with modifiers, e.g. "character varying(255)", "uuid"
	TypeRef      TypeRef // resolved PostgreSQL type name before flattening for overrides
	NotNull      bool
	IsArray      bool
	ArrayDims    int
	Comment      string
	Length       *int
	IsUnsigned   bool
	Default      string // raw SQL expression, e.g. "uuid_generate_v4()", "CURRENT_TIMESTAMP"
	IsPrimary    bool

	SerialType        string // Original PostgreSQL serial shorthand while its default remains active.
	AutoIncrement     bool   // MySQL AUTO_INCREMENT or explicit SQLite AUTOINCREMENT.
	RowIDAlias        bool   // SQLite single-column INTEGER PRIMARY KEY, including implicit assignment.
	SQLiteUntyped     bool   // An omitted SQLite type has no affinity, unlike an explicit ANY.
	SQLiteNullableKey bool   // Ordinary rowid tables can have nullable primary key columns.
	PrimaryKeyDesc    bool   // Inline SQLite PRIMARY KEY DESC is not a rowid alias.
	Generated         *GeneratedColumn
	Identity          *Identity // PostgreSQL generated identity, distinct from an ordinary default.
}

// IsNullable reflects SQL storage semantics while preserving NotNull for
// existing model mappings that treat all SQLite primary keys as required.
func (c *Column) IsNullable() bool {
	return c.SQLiteNullableKey || (!c.NotNull && !c.AutoIncrement)
}

// GeneratedColumn is a computed expression evaluated by the database.
type GeneratedColumn struct {
	AfterTypeChange bool // PostgreSQL must replay an ALTER TYPE before adding this column.
	Expression      string
	Stored          bool
}

// Identity describes the current generation mode and its backing sequence.
// Keep TYPE, SET and RESTART clauses in migration order. SET START changes the
// next restart value, not the sequence's current value.
type Identity struct {
	Always       bool
	InitialType  string // Type when the identity was added, before any ALTER TYPE.
	SequenceName []string
	Options      []string
	Changes      []string
}

// PrimaryKey represents a PRIMARY KEY constraint.
type PrimaryKey struct {
	Name       string
	Columns    []string
	Unresolved string // Reason why this declaration cannot be used for inference.
}

// Index represents a database index.
type Index struct {
	Name        string
	Columns     []string
	Expressions map[int]bool   // positions in Columns containing SQL expressions
	Modifiers   map[int]string // optional COLLATE and order by position
	IsUnique    bool
	Where       string // partial index predicate, raw SQL
	IfNotExists bool
}

// ForeignKey represents a FOREIGN KEY constraint.
type ForeignKey struct {
	SQLiteOwner *Column // Inline constraint removed by DROP COLUMN.
	Name        string
	Columns     []string
	RefTable    string
	RefSchema   string
	RefColumns  []string
	OnDelete    string
	OnUpdate    string
}

// UniqueConstraint represents a UNIQUE constraint.
type UniqueConstraint struct {
	Name    string
	Columns []string
}

// CheckConstraint represents a CHECK constraint.
type CheckConstraint struct {
	SQLiteOwner *Column // The declaring column, independent of the expression.
	Name        string
	Expression  string
}

// Enum represents a database enum type.
type Enum struct {
	Name   string
	Schema string
	Values []string
}

// FindTable looks up a table by a pgxgen.yaml table key.
// The name can be bare ("users") or schema-qualified ("iam.users").
// A schema-qualified name matches only that schema; a bare name
// matches the first table with that name in any schema.
func (c *Catalog) FindTable(name string) *Table {
	schemaName, tableName, qualified := strings.CutLast(name, ".")
	if !qualified {
		schemaName, tableName = "", name
	}

	for _, s := range c.Schemas {
		if schemaName != "" && s.Name != schemaName {
			continue
		}
		for _, t := range s.Tables {
			if t.Name == tableName {
				return t
			}
		}
	}
	return nil
}
