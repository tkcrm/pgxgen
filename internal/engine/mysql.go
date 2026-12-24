package engine

import "fmt"

type mysql struct{}

func (e *mysql) Name() string                  { return "mysql" }
func (e *mysql) ParamPlaceholder(_ int) string { return "?" }
func (e *mysql) TimestampFunc() string         { return "NOW()" }
func (e *mysql) SupportsReturning() bool       { return false }

func (e *mysql) CheckBatchCreate(sqlPackage string) error {
	if sqlPackage == SQLOnly {
		return nil
	}
	return fmt.Errorf("MySQL :copyfrom requires sql_driver github.com/go-sql-driver/mysql, unavailable in pgxgen (sqlc.defaults.sql_package %q). Use pgxgen generate crud for SQL only", sqlPackage)
}
