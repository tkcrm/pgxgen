<!-- Generated from docs/crud.md by make docs. DO NOT EDIT. -->

# CRUD methods

Choose methods under `schemas[].tables.<table>.crud.methods`. The matching
entry in `defaults.crud.methods` supplies defaults. Use `{}` to enable a
method without changing them. For example, this PostgreSQL table exposes
reads, writes and a lookup by email.

```yaml
tables:
  users:
    primary_column: id
    crud:
      methods:
        create:
          skip_columns: [id, updated_at]
          column_values: { created_at: "CURRENT_TIMESTAMP" }
          returning: "*"
        update:
          skip_columns: [id, created_at]
          column_values: { updated_at: "CURRENT_TIMESTAMP" }
        get: { name: GetByID }
        delete: {}
        find:
          order: { by: created_at, direction: DESC }
          limit: true
        total: {}
        exists:
          where: { email: {} }
```

## Method names and results

| Key | Default name for `users` | SQL | sqlc annotation |
| --- | --- | --- | --- |
| `create` | `CreateUser` | Insert one row | `:exec` or `:one` |
| `update` | `UpdateUser` | Change matching rows | `:exec` or `:one` |
| `delete` | `DeleteUser` | Delete or soft-delete matching rows | `:exec` |
| `get` | `GetUser` | Read one row with `LIMIT 1` | `:one` |
| `find` | `FindUsers` | Read a collection | `:many` |
| `total` | `TotalUsers` | Count matching rows | `:one` |
| `exists` | `ExistsUser` | Test for a matching row | `:one` |
| `batch_create` | `BatchCreateUser` | Insert a batch | `:copyfrom` |

An explicit method `name` wins. With `defaults.crud.exclude_table_name: true`,
the defaults become `Create`, `Get`, `Exists`, etc. Use distinct names for
methods sharing a query directory. A qualified table such as `shop.orders`
produces `GetShopOrder` and `FindShopOrders`.

## SQL names and expressions

Use the names from your schema without SQL delimiters. pgxgen quotes reserved
words, mixed-case names and names containing punctuation. PostgreSQL and
SQLite use double quotes. MySQL uses backticks. Each part of a qualified
name is escaped separately. For example, a PostgreSQL table named
`Sales.order` with a column named `select` produces SQL such as

```sql
INSERT INTO "Sales"."order" ("select") VALUES ($1);
```

This also applies to primary and soft-delete columns, simple references in
`where` keys and `order.by`, and column lists in `returning`. The wildcard
`*` stays a wildcard. A column name containing a dot takes precedence over
a qualified reference when it matches the catalog exactly. MySQL column
options accept differences in case. An unquoted SQLite column rename keeps
its original bare spelling so sqlc can match the renamed column.

Write expressions as SQL, including any required quotes. For example, use
`lower("select")` for a PostgreSQL expression. pgxgen passes through
`column_values` expressions, comparison operators and values,
`where_additional`, and handwritten queries. If a `returning` list includes
an expression, write the entire list as SQL, such as
`"select", coalesce("Title", 'untitled')`.

Custom CRUD templates receive SQL-ready identifiers in `{{ .TableName }}`,
`{{ .PrimaryColumn }}`, the ordered list `.PrimaryColumns`,
`{{ .SoftDeleteColumn }}` and each column's `.Name`.
Use them directly without adding another pair of quotes. The same applies
to `joinNames` and `joinSetClauses`. Quoting leaves template text, generated
Go names and the values of Go constants unchanged.

## Writes

**Every update and delete, including soft delete, needs a filter by default.**
Set `primary_column` or `primary_columns` on the table, enable
`infer_primary_key` for a declared key, or add `where` or `where_additional`
to the method. The single `primary_column` adds an equality
parameter to `get`, `update` and `delete`. It remains in the update list unless
you skip it.

pgxgen checks all schemas after merging method defaults and before writing
files. An empty `where: {}` or `where_additional: []` clears the corresponding
inherited filter. A blank column name or whitespace-only condition is invalid.
Read methods do not require a filter.

To deliberately generate a method that deletes every row, opt in on that
table's method.

```yaml
tables:
  staging_events:
    crud:
      methods:
        delete: { name: DeleteAllStagingEvents, allow_all_rows: true }
```

Only table-level `update` and `delete` accept `allow_all_rows`. It cannot be
set in `defaults` and leaves existing filters in place. Generation writes SQL.
Calling the generated method executes it.

pgxgen groups `where` terms containing `OR` (also MySQL `XOR` and `||`)
so they cannot override other predicates such as `deleted_at IS NULL`.
The check confirms a filter is configured. A raw condition such as `1=1`
still matches every row. Custom CRUD templates must render `{{ .WhereClause }}`
for writes. pgxgen checks their configuration but does not inspect the
rendered SQL, handwritten queries or `custom_queries` for selectivity.

- Use `skip_columns` for database-generated values or immutable fields.
- `column_values` injects fixed SQL expressions. Quote SQL strings inside YAML,
  for example `status: "'active'"`. Keep user input in query parameters.
- For `create` and `update`, set `returning: "*"` or list the columns you want
  back. Without `returning`, both methods use `:exec`.
- By default, `batch_create` omits skipped columns and columns with fixed
  expressions. Supply database defaults for those values.

### Infer write columns

Enable `infer_write_columns` to let the database supply generated values.
Use the independent `skip_default_columns` option to omit ordinary defaults
on insert. Both options default to `false`. Set them under `defaults.crud`
or directly on a table. A table-level `false` disables the corresponding
inherited setting.

For example, suppose `bills` has a database-assigned `id`, a required
`cost`, a computed `gross` and a `fee` with `DEFAULT 1`.

```yaml
defaults:
  queries_dir: queries
  crud:
    infer_write_columns: true
    skip_default_columns: true
tables:
  bills:
    primary_column: id
    crud:
      methods:
        create: {}
        update: {}
```

Here `create` accepts only `cost`. The database supplies `id`, computes
`gross` and assigns the default fee. The update sets `cost` and `fee`
and filters by `id`. To supply the fee on insert too, set
`skip_default_columns: false` on `bills`.

With `infer_write_columns: true`, pgxgen uses the following rules.

| Column | Insert | Update |
| --- | --- | --- |
| Computed expression, PostgreSQL `GENERATED ALWAYS AS IDENTITY` | Omitted, no override | Omitted |
| PostgreSQL serial or `BY DEFAULT` identity, MySQL `AUTO_INCREMENT`, SQLite rowid alias | Omitted unless supplied in `column_values` | Omitted |
| Other primary keys and configured key columns | Included unless skipped | Omitted |
| Other columns | Included unless skipped | Included unless skipped |

SQLite assigns rowids to single-column `INTEGER PRIMARY KEY` columns with
or without `AUTOINCREMENT`. Inline `PRIMARY KEY DESC`, other type names
such as `INT`, composite keys and `WITHOUT ROWID` tables do not have this
behavior. In PostgreSQL, a manually supplied `DEFAULT nextval(...)` counts
as an ordinary default.

When restoring PostgreSQL DDL, `pgxgen schema` replays type changes to
serial and identity columns in the original sequence context. It adds
dependent computed columns after the type change, followed by table
constraints. If an ordinary column follows such a computed column, the
schema command stops to preserve column order. CRUD generation still uses
the final catalog.

Write inference leaves `WHERE` unchanged. Configure a key or filter as
usual. Updates protect declared and configured keys even if they differ.
An immutable column cannot be a soft-delete target. Custom templates
receive the filtered `.Columns` and remain responsible for the SQL they emit.

With either rule active for a method, `skip_columns` can omit additional
inputs. A `column_values` entry for a skipped or immutable column is an
error. On create it can supply a permitted override, for example
`column_values: {fee: "42"}` even when ordinary defaults are skipped.
Use only trusted SQL expressions. Batch creation accepts `skip_columns`
and rejects `column_values` with either option enabled.

The built-in single-row create uses `DEFAULT VALUES` in PostgreSQL and
SQLite or `() VALUES ()` in MySQL when no input columns remain. Ensure the
database can supply all required values. Built-in updates and batches
require at least one writable column. Regenerate clients and check method
signatures after enabling either option or changing the schema.

### Composite keys

For a table `user_roles(user_id, role_id, tenant_id, label)` with
`PRIMARY KEY (user_id, role_id)`, configure both columns explicitly.
This example also checks which tenant may change a label.

```yaml
tables:
  user_roles:
    primary_columns: [user_id, role_id]
    crud:
      methods:
        get: {}
        update:
          skip_columns: [tenant_id]
          where: {tenant_id: {}}
        delete: {}
```

The built-in PostgreSQL update produces

```sql
UPDATE user_roles SET label=$1
WHERE user_id=$2 AND role_id=$3 AND tenant_id=$4;
```

MySQL and SQLite use `?` in the same order. For `get`, `update` and `delete`
(including soft delete), the predicates match every listed column in YAML
order, followed by sorted `where` filters and then `where_additional`.
PostgreSQL reserves explicit parameter numbers first. A repeated automatic
equality on a key adds no extra argument. Explicit values and other
operators add conditions without replacing the key comparison.

List each key column once and include at least one. Choose columns that
uniquely identify a row. pgxgen checks that explicitly listed columns exist.
You are responsible for their uniqueness in the database. Use only one of
`primary_column` and `primary_columns`. With the list, inserts can include
the keys and updates automatically omit them. A key cannot be the soft-delete
column or have an update `column_values` expression. If the table has only
keys or all remaining columns are skipped, omit the built-in `update` method.

With `primary_columns`, provide one expression per update `column_values`
entry. For example, `label: "coalesce(label, 'untitled')"` is valid.
pgxgen rejects `label: "'new', role_id=42"` and statement separators in
these expressions. Raw SQL remains trusted input. Use parameters for data
from callers.

### Use the declared primary key

Key inference is off by default. To enable it for one table, set
`infer_primary_key: true` directly under the table name. To enable it for
a schema, use `defaults.crud.infer_primary_key`. This example uses the
declared key on `user_roles`, looks up users by email and deletes staging
rows using just a batch filter.

```yaml
defaults:
  queries_dir_prefix: queries
  crud:
    infer_primary_key: true
tables:
  user_roles:
    crud: {methods: {get: {}, delete: {}}}
  users:
    primary_columns: [email]
    crud: {methods: {get: {}}}
  staging:
    infer_primary_key: false
    crud:
      methods:
        delete: {where: {batch_id: {}}}
```

An explicit `primary_column` or `primary_columns` always wins. Otherwise
the table setting overrides the schema default. Inference uses the current
`PRIMARY KEY` in declaration order after migrations, including column
renames. It follows the `primary_columns` rules even for a single key.
The built-in `get`, `update` and `delete` methods match every component.
Updates omit those keys from assignments. Soft deletes use the same key.
Inserts and collection queries keep their existing behavior.

Additional filters and `allow_all_rows` leave inference enabled. To use
filters alone, disable inference on that table and omit explicit keys.
The normal write check still applies. If a requested key is absent or
ambiguous, generation stops before writing files. A column named `id` or
a `UNIQUE` constraint alone does not declare a primary key.

Use a schema-qualified table name when several schemas contain the same
table. Inference also stops on conflicting primary key declarations,
unresolved PostgreSQL index references and SQLite keys with an explicit
`COLLATE` on a key component. Such a collation can allow rows that a plain
column equality treats as identical. Confirm that the filter selects the
intended rows before configuring an explicit alternative.

SQLite key inference rejects `NUMERIC` and `DECIMAL` columns, including
types with precision and scale. A Go `float64` can round
`9007199254740995` to `9007199254740996`. Passing that value to a delete
can remove the neighboring row. Use SQLite `INTEGER` and Go `int64` for
integer identifiers. This check applies to local and shared models even
with `sqlc.overrides` or `models.type_overrides`. A type override alone
cannot guarantee exact storage and retrieval.

For SQLite, pgxgen also rejects inferred keys declared as `DATE`, `DATETIME` or
`TIMESTAMP`. The driver can read two different keys such as
`2020-01-01 00:00:00.000` and `2020-01-01 00:00:00` as the same
`time.Time`. Reusing that value in an update or delete can target the
other row. Use integer epoch values with enough precision or store
timestamps as `TEXT NOT NULL` in a single format and time zone.

Avoid `BOOL`, `BOOLEAN` and Go boolean overrides for inferred keys and
cursor columns. pgxgen rejects them because distinct SQLite values
such as the text `'true'` and the integer `1` can both become Go `true`.
Use an `INTEGER` column with a constraint limiting it to 0 and 1 for
a binary flag, and keep the generated integer type.

For text keys, keep the default Go `string` type. pgxgen rejects numeric
overrides because distinct keys such as `'01'` and `'1'` would both become
the integer `1` when read. This rule also applies to cursor columns.

For floating-point keys (`REAL`, `DOUBLE` or `FLOAT`), keep the default
`float64` type. pgxgen rejects conversion to `float32` because it can
round two different values to the same key.

For integer keys, pgxgen also rejects `float32` and `float64` overrides
that apply to a shared field or a sqlc query, including `sql.NullFloat64`,
`sql.Null[float32]` and `sql.Null[float64]`. Keep the default `int64` mapping
or select it explicitly. Existing explicit CRUD keys keep their
behavior. Verify that the driver, generated fields and query parameters
preserve the exact value when using an explicit key or a custom Go type.
pgxgen cannot check the conversion logic of custom types.

PostgreSQL queries on an inheritance parent also read or modify child rows.
The parent key cannot guarantee uniqueness across those rows. Inference
therefore stops for a parent with active `INHERITS` or `ALTER TABLE ... INHERIT`
relationships. Declarative partitions follow the partitioned table's key.
The catalog also cannot reliably replay `SET SCHEMA`, `DROP SCHEMA` or
`ALTER SCHEMA ... RENAME` for existing tables. It rejects inference on
affected entries even if a later table reuses the name. If a child table
cannot be tracked reliably, its parent remains ineligible for inference
even after an apparent detachment.

The MySQL parser represents `DROP CHECK` and `DROP CONSTRAINT` identically.
Both clear the inferred key when the constraint name is `PRIMARY`. A later
`ADD PRIMARY KEY` supplies a new key. Verify the current database schema
before using an explicit key or filters in these cases.

Run `pgxgen validate` or `pgxgen generate --dry-run` after a key change.
For the join table above, the diagnostic includes
`inferred primary_columns ["user_id" "role_id"]`. Check method signatures
and call sites after regenerating.

### Built-in CRUD support

| Engine | With `returning` | Soft-delete timestamp | Batch SQL only | Batch with sqlc |
| --- | --- | --- | --- | --- |
| PostgreSQL | `RETURNING`, `:one` | `now()` | Yes | `pgx/v4` or `pgx/v5` |
| MySQL | Ignored, `:exec` | `NOW()` | Yes | Unavailable |
| SQLite | `RETURNING`, `:one` | `datetime('now')` | No | Unavailable |

### Batch inserts

The built-in `batch_create` template uses sqlc's `:copyfrom` command.
Leave at least one column outside `skip_columns` and `column_values`
for the batch data. This requirement also applies to SQL-only output.
With `sqlc` enabled, `validate`, `generate --dry-run` and full generation
check the driver before writing any files.

- **PostgreSQL** requires `sqlc.defaults.sql_package: pgx/v5` or `pgx/v4`.
  Omitting it selects `database/sql`. Setting `models.sql_package` alone
  does not change the query driver.
- **MySQL** requires `sql_driver: github.com/go-sql-driver/mysql` for
  `:copyfrom`. pgxgen does not expose this option.
- **SQLite** does not support `batch_create`, even for SQL-only output
  or custom templates.

On PostgreSQL and MySQL, a custom batch template using `:exec` can generate
Go without `:copyfrom`. The driver check applies when the rendered SQL uses
`:copyfrom`.

For PostgreSQL and MySQL, `pgxgen generate crud` writes the SQL without
running sqlc. You can also omit the `sqlc` section to disable Go query
generation for that schema.

### PostgreSQL parameters

For each statement pgxgen reserves explicit parameters such as `$1` from the
expressions it uses in `column_values`, `where`, `where_additional`, `returning`
and `order`. Repeating a number shares that argument. Skipped columns, unused
filters, comments and quoted text do not reserve numbers. Generated parameters
take the lowest available numbers, starting at `$1`. pgxgen rejects `$0` and
gaps left after numbering. For instance, one generated parameter can fill
`$1` alongside an explicit `$2`, but using `$3` instead would leave `$2` missing.

For a `users(id, balance)` table with `primary_column: id`, configure the
update as follows.

```yaml
update:
  skip_columns: [id]
  column_values: { balance: "balance + $1" }
```

This generates `UPDATE users SET balance=balance + $1 WHERE id=$2`. If earlier
generated code used a single argument for both values, regenerate and pass
the amount and user ID separately, for example
`UpdateUserParams{Balance: 7, ID: 42}`.

## Filters and pagination

Use `where` to describe comparisons. Empty options give an equality parameter.
Use `operator` for alternatives such as `>=`, `!=` or `LIKE`. A fixed `value`
is SQL. For example, `{operator: IS, value: "NULL"}` tests for NULL.

Older configurations can include the comparison in `value`, such as
`{value: "GLOB 'a*'"}` on SQLite or `{value: "@> $1"}` on PostgreSQL.
An explicit `operator` always takes precedence. Use `operator: "="` to
force equality when a SQL expression could also start a comparison.

```yaml
find:
  where:
    email: { operator: LIKE }
    status: { value: "'active'" }
  where_additional:
    - "role = 'admin' OR role = 'editor'"
  order: { by: created_at, direction: DESC }
  limit: true
```

The PostgreSQL query for this example has the following shape.

```sql
-- name: FindUsers :many
SELECT * FROM users
WHERE email LIKE $1 AND status = 'active'
  AND (role = 'admin' OR role = 'editor')
ORDER BY created_at DESC LIMIT $2 OFFSET $3;
```

pgxgen sorts `where` keys, then appends each `where_additional` expression
in parentheses. MySQL and SQLite use `?`. For `find`, `order.direction`
defaults to `DESC` and `limit: true` adds both limit and offset parameters.

### Cursor pagination

For a feed with repeated timestamps, use the row's primary key to break
ties. This example assumes `items.id` is the primary key and `created_at`
is declared `NOT NULL`.

```yaml
tables:
  items:
    crud:
      methods:
        find:
          name: Page
          where: {tenant_id: {}}
          cursor: {columns: [created_at, id], direction: DESC}
```

The first call takes the filter and page size. The second takes the same
filter, the last row's exact ordering values and a page size. For PostgreSQL
with sqlc's default parameter limit, the calls look like this.

```go
rows, err := q.Page(ctx, store.PageParams{TenantID: 3, Limit: 20})
if err != nil {
    return err
}
if len(rows) > 0 {
    last := rows[len(rows)-1]
    rows, err = q.PageAfter(ctx, store.PageAfterParams{
        TenantID: 3, CreatedAt: last.CreatedAt, ID: last.ID, Limit: 20,
    })
    if err != nil {
        return err
    }
}
```

For MySQL and SQLite, pass each ordering value except the final key
twice. Each `?` has a separate Go argument. PostgreSQL reuses a numbered
parameter in both comparisons.

```go
rows, err = q.PageAfter(ctx, store.PageAfterParams{
    TenantID: 3, CreatedAt: last.CreatedAt, CreatedAt_2: last.CreatedAt,
    ID: last.ID, Limit: 20,
})
```

The continuation condition for descending pages is
`created_at < ? OR (created_at = ? AND id < ?)`. It is grouped with the
same filters and soft-delete check on every page. Use a positive page size
and stop on an empty page. Preserve timestamp precision and keep filters
fixed between calls. Changes to ordering values between calls may move
rows across the page boundary.

For SQLite, pgxgen rejects `NUMERIC`, `DECIMAL`, `BOOL` and `BOOLEAN` in a cursor,
even with an explicit CRUD key. Rounding a page boundary can repeat or skip rows.
The same [type and override rules](#use-the-declared-primary-key) apply
as for inferred keys.

For SQLite timestamps, use `INTEGER NOT NULL` epoch values or fixed-width
`TEXT NOT NULL` in a single time zone, such as UTC `2020-01-01 00:00:00.000`.
Cursor columns of type `DATE`, `DATETIME` and `TIMESTAMP` are rejected on SQLite.
A driver can drop the trailing `.000` when binding a Go `time.Time`, which can repeat
or skip rows. SQLite can also allow `NULL` in primary keys on ordinary rowid
tables. Declare those key columns `NOT NULL` unless they alias the rowid.

- The second method appends `After` to the resolved first name, for example
  `FindItemsAfter` or `FindAfter` with `exclude_table_name: true`.
- Use distinct, non-null column names ending in the entire declared primary
  key in its original order. For `PRIMARY KEY (tenant_id, id)`, use
  `[created_at, tenant_id, id]`. A configured CRUD key alone cannot prove
  uniqueness. Repeated fields get sqlc suffixes in argument order. If
  `tenant_id` is also a filter, MySQL and SQLite use `TenantID` for the
  filter and `TenantID_2` and `TenantID_3` for its cursor comparisons.
- One direction applies to every column. Use `DESC` (default) or `ASC`.
  Cursor mode always adds `LIMIT`. Remove `order` and `limit: true` from
  the method and any inherited defaults to avoid offset pagination.
- For the example, index the equality filter followed by the ordering
  columns, for example
  `CREATE INDEX items_feed ON items (tenant_id, created_at, id)`.

## Soft delete

```yaml
tables:
  posts:
    primary_column: id
    soft_delete: { column: deleted_at }
    crud:
      methods:
        delete: {}
        get: {}
        find: {}
        total: {}
        exists: {}
```

Add a nullable timestamp column to the migration. The delete method sets
that column to the current time. The four read methods filter on
`deleted_at IS NULL`, including when no other condition exists.
In a custom `soft_delete.sql.tmpl`, `{{ timestamp }}` renders the engine's
current time expression. For custom read templates, `{{ .ReadWhere }}`
combines both conditions.
Handwritten queries must include their own soft-delete filter.
