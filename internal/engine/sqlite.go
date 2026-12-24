package engine

import "errors"

type sqlite struct{}

func (e *sqlite) Name() string                  { return "sqlite" }
func (e *sqlite) ParamPlaceholder(_ int) string { return "?" }
func (e *sqlite) TimestampFunc() string         { return "datetime('now')" }
func (e *sqlite) SupportsReturning() bool       { return true }

func (e *sqlite) CheckBatchCreate(_ string) error {
	return errors.New("batch_create is not supported for SQLite (sqlc :copyfrom requires pgx or go-sql-driver/mysql)")
}
