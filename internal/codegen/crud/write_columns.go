package crud

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/tkcrm/pgxgen/internal/config"
)

// Resolve the write set in catalog order before any placeholders are allocated.
// Callers already normalized MySQL option names to the schema spelling.
func (g *Generator) writeColumns(data *TemplateData, id identifiers, method string, table config.TableConfig, defaults *config.CrudDefaultsConfig, keys, skip []string, values map[string]string) ([]string, error) {
	infer, skipDefaults := table.WriteColumnOptions(defaults)
	insert := method == "create" || method == "batch_create"
	if !infer && (!insert || !skipDefaults) {
		return filterColumns(id.columns, skip), nil
	}
	if g.table == nil {
		return nil, errors.New("write column inference requires a catalog table")
	}
	if method == "batch_create" && len(values) > 0 {
		return nil, errors.New("batch_create cannot apply column_values with write column inference, use skip_columns")
	}

	var columns []string
	for _, col := range g.table.Columns {
		name := cmp.Or(col.OriginalName, col.Name)
		_, override := values[name]
		if slices.Contains(skip, name) {
			if override {
				return nil, fmt.Errorf("column_values.%s conflicts with skip_columns", name)
			}
			continue
		}
		if infer {
			computed := col.Generated != nil || col.Identity != nil && col.Identity.Always
			assigned := col.SerialType != "" || col.Identity != nil || col.AutoIncrement || col.RowIDAlias
			key := col.IsPrimary || slices.Contains(keys, name) || id.column(table.PrimaryColumn) == name
			if computed || !insert && (assigned || key) || assigned && !override {
				if override {
					return nil, fmt.Errorf("column_values.%s cannot write a generated or immutable column with infer_write_columns", name)
				}
				data.InferredSkips = append(data.InferredSkips, name)
				continue
			}
		}
		if insert && skipDefaults && col.Default != "" && !override {
			data.DefaultSkips = append(data.DefaultSkips, name)
			continue
		}
		columns = append(columns, name)
	}
	return columns, nil
}
