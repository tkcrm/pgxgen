package sqlparser

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func addPostgresIdentity(col *catalog.Column, constraint *pg.Constraint) error {
	if col.Identity != nil || col.Default != "" {
		return errors.New("column already has an identity or a default")
	}
	if constraint.GetGeneratedWhen() != "a" && constraint.GetGeneratedWhen() != "d" {
		return errors.New("unknown identity generation mode")
	}
	id := &catalog.Identity{Always: constraint.GeneratedWhen == "a"}
	for _, node := range constraint.Options {
		option := node.GetDefElem()
		if option.GetDefname() == "sequence_name" {
			for _, name := range option.Arg.GetList().GetItems() {
				id.SequenceName = append(id.SequenceName, pgStringVal(name))
			}
			continue
		}
		sql, err := identityOption(option)
		if err != nil {
			return err
		}
		id.Options = append(id.Options, sql)
	}
	clearPostgresSerial(col)
	col.Identity = id
	col.NotNull = true
	return nil
}

// A replacement default or identity removes the serial sequence default.
// ALTER TYPE may already have replaced the original integer type.
func clearPostgresSerial(col *catalog.Column) {
	if col.SerialType == "" {
		return
	}
	col.SerialType = ""
	if typ, full := postgresSerialType(col.Type); typ != "" {
		col.Type, col.FullType = typ, full
		col.TypeRef = catalog.TypeRef{Schema: "pg_catalog", Name: typ}
	}
}

func alterPostgresIdentity(table *catalog.Table, cmd *pg.AlterTableCmd) error {
	for _, col := range table.Columns {
		if col.Name != cmd.Name {
			continue
		}
		if cmd.Subtype == pg.AlterTableType_AT_AddIdentity {
			return addPostgresIdentity(col, cmd.Def.GetConstraint())
		}
		if col.Identity == nil {
			if cmd.Subtype == pg.AlterTableType_AT_DropIdentity && cmd.MissingOk {
				return nil
			}
			return errors.New("not an identity column")
		}
		if cmd.Subtype == pg.AlterTableType_AT_DropIdentity {
			col.Identity = nil
			return nil
		}
		var changes []string
		for _, node := range cmd.Def.GetList().GetItems() {
			option := node.GetDefElem()
			if option.GetDefname() == "generated" {
				// Oliphant represents ALTER's generation mode by its character code.
				col.Identity.Always = option.Arg.GetInteger().GetIval() == 'a'
				continue
			}
			sql, err := identityOption(option)
			if err != nil {
				return err
			}
			if option.Defname != "restart" {
				sql = "SET " + sql
			}
			changes = append(changes, sql)
		}
		if len(changes) > 0 {
			col.Identity.Changes = append(col.Identity.Changes, strings.Join(changes, " "))
		}
		return nil
	}
	return errors.New("column not found")
}

func identityOption(option *pg.DefElem) (string, error) {
	name := option.GetDefname()
	key := strings.ToUpper(name)
	switch name {
	case "cycle":
		if !option.Arg.GetBoolean().GetBoolval() {
			return "NO CYCLE", nil
		}
		return key, nil
	case "logged", "unlogged":
		return key, nil
	case "minvalue", "maxvalue":
		if option.Arg == nil {
			return "NO " + key, nil
		}
	case "restart", "start":
		if name == "restart" && option.Arg == nil {
			return key, nil
		}
		key += " WITH"
	case "increment":
		key += " BY"
	case "cache":
	default:
		return "", fmt.Errorf("unsupported identity sequence option %q", name)
	}

	// PostgreSQL uses Float nodes for integer literals outside int32. Keep
	// the original numeric token to avoid rounding bigint sequence bounds.
	switch arg := option.Arg.Node.(type) {
	case *pg.Node_Integer:
		return key + " " + strconv.Itoa(int(arg.Integer.Ival)), nil
	case *pg.Node_Float:
		return key + " " + arg.Float.Fval, nil
	default:
		return "", fmt.Errorf("unsupported identity sequence value for %q", name)
	}
}

// PostgreSQL rejects ALTER TYPE while a generated expression references
// the column. Record the dependency for schema replay without changing the
// catalog type, the sequence bounds, or the ability to generate CRUD.
func markGeneratedDependencies(table *catalog.Table) {
	changed := make(map[string]bool)
	for _, col := range table.Columns {
		if col.SerialType != "" && col.SerialType != col.FullType || col.Identity != nil && col.Identity.InitialType != "" {
			changed[col.Name] = true
		}
	}
	if len(changed) == 0 {
		return
	}
	for _, col := range table.Columns {
		if col.Generated == nil {
			continue
		}
		_, err := visitPostgresExpr(col.Generated.Expression, table.Schema, table.Name, func(fields []*pg.Node) {
			if changed[pgStringVal(fields[len(fields)-1])] {
				col.Generated.AfterTypeChange = true
			}
		})
		if err != nil {
			// Keep the original migration order when a reference is ambiguous.
			col.Generated.AfterTypeChange = true
		}
	}
}
