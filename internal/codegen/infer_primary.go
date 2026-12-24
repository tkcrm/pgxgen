package codegen

import (
	"context"
	"fmt"
	"maps"

	"github.com/tkcrm/pgxgen/internal/codegen/crud"
	"github.com/tkcrm/pgxgen/internal/config"
)

// Resolve once per plan so a later watch run observes dropped or renamed keys.
// A single inferred column follows the same immutable-key rules as a list.
func (o *Orchestrator) resolvePrimaryKeys(ctx context.Context, in *schemaInput) error {
	var tables map[string]config.TableConfig
	for _, settings := range in.tables {
		if !settings.InferPrimaryKey {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		key := settings.Key
		var cols []string
		source, err := in.catalog.UniqueTable(key)
		if err == nil {
			cols, err = source.PrimaryKeyColumns()
		}
		if err != nil {
			return fmt.Errorf("tables.%s.infer_primary_key: %w. Specify primary_column or primary_columns, or set infer_primary_key: false and configure filters", key, err)
		}
		if in.schema.Engine == "sqlite" {
			for _, col := range source.Columns {
				if !col.IsPrimary {
					continue
				}
				if err := crud.ValidateSQLiteNumericKey(col); err != nil {
					return fmt.Errorf("tables.%s.infer_primary_key: %w", key, err)
				}
			}
		}
		if tables == nil {
			tables = maps.Clone(in.schema.Tables)
		}
		table := tables[key]
		table.PrimaryColumns = cols
		tables[key] = table
		o.logger.Infof("schema %q: table %q: inferred primary_columns %q", in.schema.Name, key, cols)
	}
	if tables != nil {
		resolved := *in.schema
		resolved.Tables = tables
		in.schema = &resolved
	}
	return nil
}
