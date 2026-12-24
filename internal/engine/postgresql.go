package engine

import "fmt"

type postgresql struct{}

func (e *postgresql) Name() string                      { return "postgresql" }
func (e *postgresql) ParamPlaceholder(index int) string { return fmt.Sprintf("$%d", index) }
func (e *postgresql) TimestampFunc() string             { return "now()" }
func (e *postgresql) SupportsReturning() bool           { return true }

func (e *postgresql) CheckBatchCreate(sqlPackage string) error {
	if sqlPackage == SQLOnly || sqlPackage == "pgx/v4" || sqlPackage == "pgx/v5" {
		return nil
	}
	return fmt.Errorf("PostgreSQL :copyfrom requires sqlc.defaults.sql_package pgx/v4 or pgx/v5 (got %q). Use pgxgen generate crud for SQL only", sqlPackage)
}
