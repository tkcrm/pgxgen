package crud

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/tkcrm/pgxgen/internal/codegen/naming"
	"github.com/tkcrm/pgxgen/internal/config"
	"github.com/tkcrm/pgxgen/internal/engine"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

// ColumnData represents a column with its placeholder.
type ColumnData struct {
	Name        string
	Placeholder string
}

// TemplateData holds all data needed to render a CRUD SQL template.
type TemplateData struct {
	MethodName       string
	OperationType    string
	TableName        string
	PrimaryColumn    string
	PrimaryColumns   []string
	Columns          []ColumnData
	Returning        string
	WhereClause      string
	UsesWhere        bool
	InferredSkips    []string
	DefaultSkips     []string
	SoftDeleteWhere  bool
	SoftDeleteColumn string
	OrderClause      string
	LimitClause      string
}

// ReadWhere combines the query filters and the soft-delete predicate.
// Custom templates can still use the individual fields.
func (data TemplateData) ReadWhere() string {
	if !data.SoftDeleteWhere {
		return data.WhereClause
	}
	predicate := data.SoftDeleteColumn + " IS NULL"
	if data.WhereClause == "" {
		return "WHERE " + predicate
	}
	return data.WhereClause + " AND " + predicate
}

// Generator generates CRUD SQL files from config and catalog.
type Generator struct {
	eng         engine.Engine
	renames     naming.Renames
	templateDir string
	catalog     *catalog.Catalog
	table       *catalog.Table
	unquoted    map[string]bool
}

// New creates a new CRUD generator for the given engine.
func New(eng engine.Engine, renames naming.Renames, templateDir string) *Generator {
	return &Generator{eng: eng, renames: renames, templateDir: templateDir}
}

// ForTable binds the catalog schema for qualified references. SQLite preserves
// the spelling of unquoted renames, but sqlc folds only bare names.
func (g Generator) ForTable(cat *catalog.Catalog, table *catalog.Table) *Generator {
	g.unquoted = nil
	g.catalog, g.table = cat, table
	if table == nil {
		return &g
	}
	if g.eng.Name() == "sqlite" {
		for _, col := range table.Columns {
			if col.SQLCName != "" && col.SQLCName != col.Name {
				if g.unquoted == nil {
					g.unquoted = make(map[string]bool)
				}
				g.unquoted[col.Name] = true
			}
		}
	}
	return &g
}

// GenerateTable generates all CRUD SQL for a single table.
// sqlTableName is the schema-qualified name used in SQL (e.g. "shop.orders"),
// goTableName includes the schema prefix for qualified keys (e.g. "shop_orders").
func (g *Generator) GenerateTable(
	sqlTableName string,
	goTableName string,
	tableConfig config.TableConfig,
	defaultCrud *config.CrudDefaultsConfig,
	columns []string,
	names naming.Scope,
) ([]byte, error) {
	if tableConfig.Crud == nil || tableConfig.Crud.Methods == nil {
		return nil, nil
	}

	// Sort method keys for deterministic output
	methodKeys := slices.Sorted(maps.Keys(tableConfig.Crud.Methods))

	var methods []Method
	for _, methodName := range methodKeys {
		methodCfg := tableConfig.Crud.Methods[methodName]
		if methodCfg == nil {
			methodCfg = &config.MethodConfig{}
		}

		prepared, err := g.buildMethods(
			sqlTableName, goTableName, methodName, methodCfg, tableConfig, defaultCrud, columns,
		)
		if err != nil {
			return nil, fmt.Errorf("build template data for %s.%s: %w", sqlTableName, methodName, err)
		}

		methods = append(methods, prepared...)
	}
	return g.RenderMethods(sqlTableName, methods, names)
}

// RenderMethods executes the templates without repeating any table lookups
// or resolving filters and placeholders a second time.
func (g *Generator) RenderMethods(sqlTableName string, methods []Method, names naming.Scope) ([]byte, error) {
	var buf bytes.Buffer
	for _, method := range methods {
		methodName, templateName, data := method.Key, method.Template, method.Data
		if err := names.Declare(data.MethodName, sqlTableName+"."+methodName); err != nil {
			return nil, err
		}
		rendered, err := g.renderTemplate(method)
		if err != nil {
			return nil, fmt.Errorf("render template %s for %s.%s: %w", templateName, sqlTableName, methodName, err)
		}

		buf.Write(rendered)
	}

	out := bytes.TrimRight(buf.Bytes(), "\n")
	if len(out) == 0 {
		return nil, nil
	}
	out = append(out, '\n')

	return out, nil
}

func (g *Generator) buildMethods(
	sqlTableName, goTableName, methodName string,
	methodCfg *config.MethodConfig,
	tableConfig config.TableConfig,
	defaultCrud *config.CrudDefaultsConfig,
	allColumns []string,
) ([]Method, error) {
	id := identifiers{dialect: g.eng.Name(), columns: allColumns, unquoted: g.unquoted, table: config.ParseTableKey(sqlTableName)}
	data := &TemplateData{
		TableName:     id.qualified(id.tableParts()),
		PrimaryColumn: id.quoteColumn(tableConfig.PrimaryColumn),
	}

	keys, err := id.primaryColumns(tableConfig)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		data.PrimaryColumns = append(data.PrimaryColumns, id.quoteColumn(key))
	}

	// A bare table key can still have schema-qualified filters.
	if g.table != nil {
		id.table.Schema = cmp.Or(id.table.Schema, g.table.Schema)
	}

	// Explicit method names take precedence over generated names.
	data.MethodName = methodCfg.Name
	if data.MethodName == "" {
		data.MethodName = g.defaultMethodName(methodName, goTableName, defaultCrud)
	}

	// Soft delete
	if tableConfig.SoftDelete != nil {
		data.SoftDeleteColumn = id.quoteColumn(tableConfig.SoftDelete.Column)
	}

	// Select the fragments this statement emits before assigning any numbers.
	var predicates []string
	where, extra := methodCfg.Where, methodCfg.WhereAdditional
	var scalarKey bool
	switch methodName {
	case "create", "batch_create":
		where, extra = nil, nil
	case "get", "update", "delete":
		if len(keys) > 0 {
			predicates = data.PrimaryColumns
			where = id.additionalFilters(where, keys)
		} else {
			where = id.withPrimaryColumn(where, tableConfig.PrimaryColumn)
			scalarKey = tableConfig.PrimaryColumn != ""
		}
	}

	// A scalar primary key replaces a configured filter on that column.
	data.UsesWhere = len(where) > 0 && (!scalarKey || len(where) > 1)

	skip, values := methodCfg.SkipColumns, methodCfg.ColumnValues
	if id.dialect == "mysql" && (methodName == "create" || methodName == "update" || methodName == "batch_create") {
		var err error
		skip, values, err = id.mysqlWriteOptions(skip, values)
		if err != nil {
			return nil, err
		}
	}

	templateFile := methodName
	var columns []string
	switch methodName {
	case "create", "update", "batch_create":
		columns, err = g.writeColumns(data, id, methodName, tableConfig, defaultCrud, keys, skip, values)
		if err != nil {
			return nil, err
		}
	}
	infer, _ := tableConfig.WriteColumnOptions(defaultCrud)
	switch methodName {
	case "create", "update":
		data.OperationType = "exec"
		if methodCfg.Returning != "" && g.eng.SupportsReturning() {
			data.OperationType = "one"
			data.Returning = id.projection(methodCfg.Returning)
		}
		if methodName == "update" && (len(keys) > 0 || infer) {
			columns = filterColumns(columns, keys)
			if err := id.validateUpdateValues(keys, columns, values); err != nil {
				return nil, err
			}
		}

	case "delete":
		if tableConfig.SoftDelete != nil {
			if infer {
				writable, err := g.writeColumns(&TemplateData{}, id, "update", tableConfig, defaultCrud, keys, nil, nil)
				if err != nil {
					return nil, err
				}
				if !slices.Contains(writable, id.column(tableConfig.SoftDelete.Column)) {
					return nil, fmt.Errorf("soft_delete.column %q is immutable with infer_write_columns", tableConfig.SoftDelete.Column)
				}
			}
			templateFile = "soft_delete"
		}

	case "get", "find", "total", "exists":
		data.SoftDeleteWhere = tableConfig.SoftDelete != nil
		if methodName == "find" && methodCfg.Order != nil {
			data.OrderClause = fmt.Sprintf("ORDER BY %s %s", id.reference(methodCfg.Order.By), methodCfg.Order.GetDirection())
		}

	case "batch_create":
		if err := g.eng.CheckBatchCreate(engine.SQLOnly); err != nil {
			return nil, err
		}
		// CopyFrom cannot execute expressions. Leave these columns to database defaults.
		columns = filterColumns(columns, slices.Collect(maps.Keys(values)))

	default:
		return nil, fmt.Errorf("unknown method: %s", methodName)
	}

	params, err := g.placeholders(columns, values, where, extra, data, id)
	if err != nil {
		return nil, err
	}
	if columns != nil {
		data.Columns = id.buildColumns(columns, values, params.next)
	}
	data.WhereClause = id.buildWhereClause(predicates, where, extra, params.next)
	first, err := g.prepareMethod(methodName, templateFile, data)
	if err != nil {
		return nil, err
	}
	methods := []Method{first}
	if methodCfg.Cursor != nil {
		if methodName != "find" {
			return nil, errors.New("cursor is only valid on find")
		}
		after, err := g.cursorPage(sqlTableName, methodCfg, id, data, params)
		if err != nil {
			return nil, fmt.Errorf("cursor: %w", err)
		}
		// Both pages use the same snapshot of the find template.
		continuation := first
		continuation.Data, continuation.CursorAfter = after, true
		methods = append(methods, continuation)
	} else if methodName == "find" && methodCfg.Limit {
		data.LimitClause = fmt.Sprintf("LIMIT %s OFFSET %s", params.next(), params.next())
	}

	// Any explicit number beyond the next free slot leaves a gap for sqlc.
	missing := params.nextFree()
	for n := range params.reserved {
		if n > missing {
			return nil, fmt.Errorf("missing parameter $%d: PostgreSQL parameters must be consecutive starting at $1", missing)
		}
	}

	return methods, nil
}

func (g *Generator) renderTemplate(method Method) ([]byte, error) {
	name, data := method.Template, method.Data
	tmplContent, err := g.getTemplate(method)
	if err != nil {
		return nil, err
	}

	funcMap := template.FuncMap{
		"timestamp":        g.eng.TimestampFunc,
		"joinNames":        joinNames,
		"joinPlaceholders": joinPlaceholders,
		"joinSetClauses":   joinSetClauses,
	}

	tmpl, err := template.New(name).Funcs(funcMap).Parse(tmplContent)
	if err != nil {
		return nil, fmt.Errorf("parse template %s: %w", name, err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("execute template %s: %w", name, err)
	}

	return buf.Bytes(), nil
}

func (g *Generator) defaultMethodName(method, tableName string, defaultCrud *config.CrudDefaultsConfig) string {
	verb := naming.Identifier(method)
	if defaultCrud != nil && defaultCrud.ExcludeTableName {
		return verb
	}
	return verb + g.renames.Resolve(MethodTableKey(method, tableName))
}

// MethodTableKey is the name looked up in sqlc.overrides.rename for a
// default CRUD method, before SQL-to-Go naming.
func MethodTableKey(method, tableName string) string {
	if method != "find" && method != "total" {
		return naming.Singular(tableName)
	}
	return tableName
}

type statementParams struct {
	eng      engine.Engine
	reserved map[int]bool
	index    int
}

func (p *statementParams) nextFree() int {
	n := p.index + 1
	for p.reserved[n] {
		n++
	}
	return n
}

func (p *statementParams) next() string {
	p.index = p.nextFree()
	return p.eng.ParamPlaceholder(p.index)
}

// PostgreSQL can mix explicit parameters in SQL fragments with automatically
// numbered ones. Use its scanner to ignore quoted strings and comments.
func (g *Generator) placeholders(
	columns []string, values map[string]string,
	where map[string]config.WhereParamConfig, extra []string,
	data *TemplateData, id identifiers,
) (*statementParams, error) {
	reserved := make(map[int]bool)
	if g.eng.Name() == "postgresql" {
		for _, col := range columns {
			if err := reserveParameters(reserved, values[col]); err != nil {
				return nil, fmt.Errorf("scan column_values.%s: %w", col, err)
			}
		}
		for _, col := range slices.Sorted(maps.Keys(where)) {
			if err := reserveParameters(reserved, id.reference(col)); err != nil {
				return nil, fmt.Errorf("scan where key %q: %w", col, err)
			}
			if err := reserveParameters(reserved, where[col].Operator); err != nil {
				return nil, fmt.Errorf("scan where.%s.operator: %w", col, err)
			}
			if err := reserveParameters(reserved, where[col].Value); err != nil {
				return nil, fmt.Errorf("scan where.%s.value: %w", col, err)
			}
		}
		for i, condition := range extra {
			if err := reserveParameters(reserved, condition); err != nil {
				return nil, fmt.Errorf("scan where_additional[%d]: %w", i, err)
			}
		}
		if err := reserveParameters(reserved, data.Returning); err != nil {
			return nil, fmt.Errorf("scan returning: %w", err)
		}
		if err := reserveParameters(reserved, data.OrderClause); err != nil {
			return nil, fmt.Errorf("scan order: %w", err)
		}
	}
	return &statementParams{eng: g.eng, reserved: reserved}, nil
}

func reserveParameters(reserved map[int]bool, fragment string) error {
	if !strings.Contains(fragment, "$") {
		return nil
	}
	scan, err := pg.Scan(fragment)
	if err != nil {
		return err
	}
	for _, tok := range scan.Tokens {
		if tok.Token != pg.Token_PARAM {
			continue
		}
		n, err := strconv.Atoi(fragment[tok.Start+1 : tok.End])
		if err != nil {
			return fmt.Errorf("read parameter number: %w", err)
		}
		if n == 0 {
			return errors.New("invalid parameter $0: PostgreSQL parameters start at $1")
		}
		reserved[n] = true
	}
	return nil
}

func (id identifiers) buildColumns(columns []string, columnValues map[string]string, nextPlaceholder func() string) []ColumnData {
	result := make([]ColumnData, 0, len(columns))
	for _, col := range columns {
		cd := ColumnData{Name: id.quoteColumn(col)}
		if val, ok := columnValues[col]; ok {
			cd.Placeholder = val
			// Keep the next separator (or the closing parenthesis) out of
			// a line comment at the end of a fixed SQL expression.
			if id.mayEndInComment(val) {
				cd.Placeholder += "\n"
			}
		} else {
			cd.Placeholder = nextPlaceholder()
		}
		result = append(result, cd)
	}
	return result
}

// SQLite accepts OR immediately after a numbered placeholder, as in ?3OR 1.
// Inspect raw fragments conservatively, without assuming word boundaries.
// This also covers MySQL XOR. Extra parentheses around literals are harmless.
func (id identifiers) mayDisjoin(sql string) bool {
	return strings.Contains(strings.ToUpper(sql), "OR") || (id.dialect == "mysql" && strings.Contains(sql, "||"))
}

func (id identifiers) mayEndInComment(sql string) bool {
	lastLine := sql[strings.LastIndexByte(sql, '\n')+1:]
	return strings.Contains(lastLine, "--") || (id.dialect == "mysql" && strings.Contains(lastLine, "#"))
}

func (id identifiers) groupCondition(term string, group bool) string {
	// A trailing line comment must not swallow the closing parenthesis or
	// any subsequent filters, even when the condition contains no OR.
	if id.mayEndInComment(term) {
		return "(" + term + "\n)"
	}
	if group {
		return "(" + term + ")"
	}
	return term
}

func (id identifiers) buildWhereClause(
	keys []string,
	where map[string]config.WhereParamConfig,
	whereAdditional []string,
	nextPlaceholder func() string,
) string {
	if len(keys)+len(where)+len(whereAdditional) == 0 {
		return ""
	}

	parts := make([]string, 0, len(keys)+len(where)+len(whereAdditional))
	for _, key := range keys {
		parts = append(parts, key+"="+nextPlaceholder())
	}

	// Sort WHERE keys for deterministic output
	for _, col := range slices.Sorted(maps.Keys(where)) {
		wp := where[col]
		term := id.whereTerm(id.reference(col), wp, nextPlaceholder)
		group := id.mayDisjoin(wp.Operator) || id.mayDisjoin(wp.Value) ||
			(id.mayDisjoin(col) && id.referenceParts(id.referenceName(col)) == nil)
		parts = append(parts, id.groupCondition(term, group))
	}

	// Keep OR expressions inside their own predicate, including for updates and deletes.
	for _, condition := range whereAdditional {
		parts = append(parts, id.groupCondition(condition, true))
	}
	return "WHERE " + strings.Join(parts, " AND ")
}

func (id identifiers) whereTerm(col string, wp config.WhereParamConfig, nextPlaceholder func() string) string {
	operator := cmp.Or(wp.Operator, "=")
	if wp.Value != "" {
		if wp.Operator == "" && id.isComparison(wp.Value) {
			return col + " " + wp.Value
		}
		return fmt.Sprintf("%s %s %s", col, operator, wp.Value)
	}
	placeholder := nextPlaceholder()
	if strings.EqualFold(operator, "IN") || strings.EqualFold(operator, "NOT IN") {
		placeholder = "(" + placeholder + ")"
	}
	if strings.IndexFunc(operator, unicode.IsLetter) >= 0 {
		return fmt.Sprintf("%s %s %s", col, operator, placeholder)
	}
	return col + operator + placeholder
}

// Template helper functions

func joinNames(columns []ColumnData) string {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.Name
	}
	return strings.Join(names, ", ")
}

func joinPlaceholders(columns []ColumnData) string {
	placeholders := make([]string, len(columns))
	for i, c := range columns {
		placeholders[i] = c.Placeholder
	}
	return strings.Join(placeholders, ", ")
}

func joinSetClauses(columns []ColumnData) string {
	clauses := make([]string, len(columns))
	for i, c := range columns {
		clauses[i] = fmt.Sprintf("%s=%s", c.Name, c.Placeholder)
	}
	return strings.Join(clauses, ", ")
}

func filterColumns(columns, skip []string) []string {
	if len(skip) == 0 {
		return columns
	}
	result := make([]string, 0, len(columns))
	for _, col := range columns {
		if !slices.Contains(skip, col) {
			result = append(result, col)
		}
	}
	return result
}

// withPrimaryColumn preserves the configured WHERE clauses for subsequent generations.
func (id identifiers) withPrimaryColumn(where map[string]config.WhereParamConfig, primary string) map[string]config.WhereParamConfig {
	if primary == "" {
		return where
	}
	result := make(map[string]config.WhereParamConfig, len(where)+1)
	maps.Copy(result, where)
	if id.dialect == "mysql" {
		for col, param := range where {
			if strings.EqualFold(col, primary) && param.Value == "" && (param.Operator == "" || param.Operator == "=") {
				delete(result, col)
			}
		}
	}
	result[primary] = config.WhereParamConfig{}
	return result
}

// GetTableColumns extracts column names from a catalog table.
// tableName can be a bare name ("users") or schema-qualified ("shop.users").
// When schema-qualified, it matches only the specific schema; when bare,
// it searches all schemas (backward-compatible behavior).
func GetTableColumns(cat *catalog.Catalog, tableName string) []string {
	return TableColumns(cat.FindTable(tableName))
}

// TableColumns preserves the column spellings used in SQL.
func TableColumns(table *catalog.Table) []string {
	if table == nil {
		return nil
	}
	columns := make([]string, len(table.Columns))
	for i, col := range table.Columns {
		columns[i] = cmp.Or(col.OriginalName, col.Name)
	}
	return columns
}
