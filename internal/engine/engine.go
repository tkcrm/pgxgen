package engine

import "fmt"

// Engine abstracts database-specific SQL dialect differences.
type Engine interface {
	// Name returns the engine name (postgresql, mysql, sqlite).
	Name() string

	// ParamPlaceholder returns the parameter placeholder for the given index (1-based).
	// PostgreSQL: $1, $2, $3
	// MySQL/SQLite: ?, ?, ?
	ParamPlaceholder(index int) string

	// TimestampFunc returns the current timestamp function.
	// PostgreSQL: now()
	// MySQL: NOW()
	// SQLite: datetime('now')
	TimestampFunc() string

	// SupportsReturning returns true if the engine supports RETURNING clause.
	SupportsReturning() bool

	// CheckBatchCreate checks the built-in :copyfrom operation for SQL-only
	// output or for sqlc's effective Go query package.
	CheckBatchCreate(sqlPackage string) error
}

// SQLOnly skips driver requirements, but still checks dialect support.
// An omitted sqlc.defaults.sql_package resolves to database/sql instead.
const SQLOnly = ""

// New creates an Engine for the given engine name.
func New(name string) (Engine, error) {
	switch name {
	case "postgresql":
		return &postgresql{}, nil
	case "mysql":
		return &mysql{}, nil
	case "sqlite":
		return &sqlite{}, nil
	default:
		return nil, fmt.Errorf("unsupported engine: %s", name)
	}
}
