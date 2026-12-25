<!-- Generated from docs/models.md by make docs. DO NOT EDIT. -->

# Go models and typed SQL names

Use `models` under a schema to generate Go structs for tables and views,
plus PostgreSQL enum types. Run `pgxgen generate models` for standalone
models or `pgxgen generate` to include configured query generation.

## Share models across query packages

```yaml
models:
  output_dir: internal/domain
  package_name: domain
  output_file_name: models_gen.go
  sql_package: pgx/v5
  emit_db_tags: true
  emit_json_tags: true
  custom_tags:
    - name: validate
      format: required
sqlc:
  defaults:
    sql_package: pgx/v5
    emit_interface: true
  overrides:
    rename: { api_key: APIKey }
```

Set `models.output_dir` and `models.package_name`. The filename defaults to
`models.go`. pgxgen infers the import path from the nearest enclosing
`go.mod` above the output directory. Set `models.package_path` to override
it. Keep the model directory separate from the sqlc output directory.

When both `models` and `sqlc` are present, the query packages import shared
models under the alias `models`. Without `models`, sqlc emits local models.
Set `skip_tables` (tables or views) or `skip_enums` to omit specific names.
Provide any omitted types still referenced by queries in a handwritten file.

The `db` and `json` tags use SQL column names. They can also be enabled by
sqlc defaults. Custom tags apply to non-nullable columns. For a specific
column, set `go_struct_tag` in `sqlc.overrides.columns`.
`include_struct_comments` adds a Swagger `@name` comment.

## SQLite views after column renames

SQLite updates dependent views when you rename a column. sqlc retains the
original field names in its view models. If a rename changes a shared view
model, pgxgen stops and identifies the view when you validate or generate
models or sqlc packages. This includes handwritten queries in `sqlc.packages` and
`defaults.queries_dir`, even if you omit `tables`. Recreate the view in
your migrations so both generators see the new names.

```sql
ALTER TABLE users RENAME COLUMN name TO display_name;
DROP VIEW roster;
CREATE VIEW roster AS SELECT id, display_name FROM users;
```

An explicit alias such as `name AS title` can keep a view field stable.
For complex views with joins, nested queries, grouping or ordering, drop the
dependent views before the rename and recreate them afterwards.

## PostgreSQL view fields

In a view, `SELECT count(id), upper(name)` produces the columns `count`
and `upper`. Update callers of shared models to use `Count` and `Upper`.
To keep a field such as `CountID`, use `count(id) AS count_id` in the view.
Give each call a distinct alias when using the same function twice.

## Names and enums

The lowercase word `id` becomes `ID`. For example, `user_id` becomes `UserID`,
`role_ids` becomes `RoleIds` and `identity` becomes `Identity`.
Model names use the singular table key unless `sqlc.defaults.emit_exact_table_names`
is enabled. A PostgreSQL table `shop.orders` in a non-default schema becomes
`ShopOrder`. The enum `shop.order_status` becomes `ShopOrderStatus`.

Use `sqlc.overrides.rename` to set exported Go names. Column keys are raw SQL
names. The key for a singular model is the singularized table key, for example
`shop_order`. Enum types and values have separate keys such as `user_status`
and `user_status_active`. Provide a handwritten nullable enum wrapper through
`models.custom_types` to suppress generation of the matching `Null...` type.

### Handwritten PostgreSQL enums

`models.skip_enums` omits the enum declaration, its values and methods,
and its nullable wrapper. A bare SQL name such as `status` skips that name
in every schema. Use `shop.status` to skip only the enum in `shop`.
Names are case-sensitive. If `public."shop.status"` and `shop.status`
both exist, pgxgen rejects the ambiguous entry `shop.status`. Use
`public.shop.status` to skip the literal name in `public`, or `status`
to skip the name `status` across schemas.

The fields keep the Go names chosen by the usual rename rules. For example,
with `skip_enums: [status]` and `sqlc.overrides.rename: {status: AccountState}`,
a required `status` field uses `AccountState`, a nullable field uses
`NullAccountState`, and a `status[]` field uses `[]AccountState`. Provide
the referenced types in another file in the models package. For example,

```go
package models

import "database/sql"

type AccountState string
type NullAccountState = sql.Null[AccountState]
```

Explicit type and column overrides still take precedence. For skipped types
referenced by model fields, pgxgen checks that each Go name is exported
and does not conflict with a generated declaration or import alias.
Choose a distinct Go name or override the field type.
pgxgen does not check handwritten declarations.
If a referenced type is missing, `go build` reports the undefined Go name.
To replace just the nullable wrapper, keep the enum and list only the
wrapper in `models.custom_types`.

### PostgreSQL serial columns

In v0.6.0, `CREATE TABLE` and `ADD COLUMN` treat `smallserial`, `serial`,
`bigserial` and their aliases `serial2`, `serial4`, `serial8` as non-null
integers, even when an enum has the same name. After regeneration, a
`serial` field outside a primary key may change from a nullable type to
`int32`. An explicit `DROP NOT NULL` makes the model field nullable again.
PostgreSQL does not support arrays of serial columns.

Use `public.serial` or `public.serial[]` for an enum with that name.
A quoted mixed-case type such as `"Serial"` retains its spelling.
Casts such as `'v'::serial` use ordinary type lookup.

## Typed constants

Set `defaults.constants.include_column_names: true` and configure a Go output
directory. Each package gets one `constants_gen.go` without imports.

When generating constants alongside models or sqlc output, pgxgen uses the
package name planned for that directory. Otherwise it reads the package
clauses of Go files selected by the current build constraints, excluding
`constants_gen.go`. External tests in `package domain_test` refer to `domain`.
If no matching files remain, pgxgen uses the directory name, which must be a
valid Go package name. Go ignores the package name `documentation`, so it
cannot be used for constants. Malformed package clauses or conflicting
package names stop generation.

Package discovery uses the default `go/build` context and explicit `-tags`
in the process environment, for example `GOFLAGS=-tags=custom,api`.
pgxgen does not run `go env` or read settings saved with `go env -w`.
Pass the same tags to pgxgen and the Go build.

```go
table := TableUsers.String()        // "users"
column := ColumnUsersID.String()    // "id"
columns := UsersColumns().Strings() // SQL column names in schema order
```

Each call returns a fresh list. For `shop.orders`, use `TableShopOrders`,
`ColumnShopOrdersID` and `ShopOrdersColumns()`. Set
`constants: {include_column_names: false}` on a table for just its table name.
Table constants use the original table key with dots replaced by underscores
when matching renames. SQL values stay unchanged.

## Type resolution

pgxgen checks column-specific `sqlc.overrides.columns`, then
`sqlc.overrides.types`, then `models.type_overrides`, then the engine's
built-in mapping. Prefer sqlc overrides when models and queries need the same
custom Go type. Define local types in a separate file in the models package,
list them in `models.custom_types` and use `go_type: {type: MyType}`.

Use `models.emit_pointers_for_null` for supported nullable types. For PostgreSQL
this option applies to pgx only. The pointer column applies to both pgx versions
for integers, floats, strings and booleans. For dates, timestamps, intervals
and UUIDs it applies only to pgx/v4. pgx/v5 keeps its native types for these
columns. Both pgx versions use `pgtype.Numeric` for numeric and money.

## PostgreSQL Type Mapping

### Integers

| SQL Type                   | NOT NULL | Nullable (pgx/v5) | Nullable (database/sql) | Nullable (pointers) |
| -------------------------- | -------- | ----------------- | ----------------------- | ------------------- |
| smallint, int2, serial2    | `int16`  | `pgtype.Int2`     | `sql.NullInt16`         | `*int16`            |
| integer, int, int4, serial | `int32`  | `pgtype.Int4`     | `sql.NullInt32`         | `*int32`            |
| bigint, int8, bigserial    | `int64`  | `pgtype.Int8`     | `sql.NullInt64`         | `*int64`            |

### Floating Point

| SQL Type                 | NOT NULL                                | Nullable (pgx/v5) | Nullable (database/sql) | Nullable (pointers) |
| ------------------------ | --------------------------------------- | ----------------- | ----------------------- | ------------------- |
| real, float4             | `float32`                               | `pgtype.Float4`   | `sql.NullFloat64`       | `*float32`          |
| double precision, float8 | `float64`                               | `pgtype.Float8`   | `sql.NullFloat64`       | `*float64`          |
| numeric, money           | `pgtype.Numeric` (pgx) / `string` (sql) | `pgtype.Numeric`  | `sql.NullString`        | `pgtype.Numeric`    |

### Strings

| SQL Type                          | NOT NULL | Nullable (pgx/v5) | Nullable (database/sql) | Nullable (pointers) |
| --------------------------------- | -------- | ----------------- | ----------------------- | ------------------- |
| text, varchar, char, citext, name | `string` | `pgtype.Text`     | `sql.NullString`        | `*string`           |

### Boolean

| SQL Type      | NOT NULL | Nullable (pgx/v5) | Nullable (database/sql) | Nullable (pointers) |
| ------------- | -------- | ----------------- | ----------------------- | ------------------- |
| boolean, bool | `bool`   | `pgtype.Bool`     | `sql.NullBool`          | `*bool`             |

### Date/Time

| SQL Type    | NOT NULL                                    | Nullable (pgx/v5)    | Nullable (database/sql) | Nullable (pointers) |
| ----------- | ------------------------------------------- | -------------------- | ----------------------- | ------------------- |
| date        | `pgtype.Date` (pgx/v5) / `time.Time`        | `pgtype.Date`        | `sql.NullTime`          | `*time.Time`        |
| timestamp   | `pgtype.Timestamp` (pgx/v5) / `time.Time`   | `pgtype.Timestamp`   | `sql.NullTime`          | `*time.Time`        |
| timestamptz | `pgtype.Timestamptz` (pgx/v5) / `time.Time` | `pgtype.Timestamptz` | `sql.NullTime`          | `*time.Time`        |
| interval    | `pgtype.Interval` (pgx/v5) / `int64`        | `pgtype.Interval`    | `sql.NullInt64`         | `*int64`            |

### UUID

| SQL Type | NOT NULL                             | Nullable (pgx/v5) | Nullable (other) | Nullable (pointers) |
| -------- | ------------------------------------ | ----------------- | ---------------- | ------------------- |
| uuid     | `pgtype.UUID` (pgx/v5) / `uuid.UUID` | `pgtype.UUID`     | `uuid.NullUUID`  | `*uuid.UUID`        |

### JSON

| SQL Type | pgx/v5   | pgx/v4         | database/sql      |
| -------- | -------- | -------------- | ----------------- |
| json     | `[]byte` | `pgtype.JSON`  | `json.RawMessage` |
| jsonb    | `[]byte` | `pgtype.JSONB` | `json.RawMessage` |

### Binary

| SQL Type    | Go Type  |
| ----------- | -------- |
| bytea, blob | `[]byte` |

### Network

| SQL Type | pgx/v5 (NOT NULL)  | pgx/v5 (nullable)  | pgx/v4           | database/sql |
| -------- | ------------------ | ------------------ | ---------------- | ------------ |
| inet     | `netip.Addr`       | `*netip.Addr`      | `pgtype.Inet`    | `string`     |
| cidr     | `netip.Prefix`     | `*netip.Prefix`    | `pgtype.CIDR`    | `string`     |
| macaddr  | `net.HardwareAddr` | `net.HardwareAddr` | `pgtype.Macaddr` | `string`     |

### Ranges (pgx only)

| SQL Type  | pgx/v5                             | pgx/v4             |
| --------- | ---------------------------------- | ------------------ |
| daterange | `pgtype.Range[pgtype.Date]`        | `pgtype.Daterange` |
| tsrange   | `pgtype.Range[pgtype.Timestamp]`   | `pgtype.Tsrange`   |
| tstzrange | `pgtype.Range[pgtype.Timestamptz]` | `pgtype.Tstzrange` |
| numrange  | `pgtype.Range[pgtype.Numeric]`     | `pgtype.Numrange`  |
| int4range | `pgtype.Range[pgtype.Int4]`        | `pgtype.Int4range` |
| int8range | `pgtype.Range[pgtype.Int8]`        | `pgtype.Int8range` |

### Other

| SQL Type      | pgx/v5                   | pgx/v4          | database/sql                |
| ------------- | ------------------------ | --------------- | --------------------------- |
| hstore        | `pgtype.Hstore`          | `pgtype.Hstore` | `any`               |
| bit, varbit   | `pgtype.Bits`            | `pgtype.Varbit` | `any`               |
| ltree, lquery | `string` / `pgtype.Text` | `string` / `sql.NullString` | `string` / `sql.NullString` |

### Enums

PostgreSQL `CREATE TYPE ... AS ENUM` generates:

- NOT NULL: `EnumName` (CamelCase Go type)
- Nullable: `NullEnumName`

## MySQL Type Mapping

MySQL migrations can rename a column with `ALTER TABLE accounts RENAME COLUMN status TO state`.
Use the final column name in your CRUD configuration. pgxgen preserves the column's position
and type and updates structured references in primary keys, unique keys, indexes and foreign keys.
Update SQL expressions and views that use the old name in your migrations.

Use a separate `ALTER TABLE` for each `RENAME COLUMN` when changing other columns or the
table name. The bundled sqlc reads only the first rename in a combined statement. It also
normalizes column names to lowercase, so pgxgen rejects case-only renames.

| SQL Type                                            | NOT NULL                      | Nullable          |
| --------------------------------------------------- | ----------------------------- | ----------------- |
| varchar, text, char, tinytext, mediumtext, longtext | `string`                      | `sql.NullString`  |
| tinyint(1)                                          | `bool`                        | `sql.NullBool`    |
| tinyint                                             | `int8` / `uint8` (unsigned)   | `sql.NullInt16`   |
| smallint                                            | `int16` / `uint16` (unsigned) | `sql.NullInt16`   |
| int, integer, mediumint                             | `int32` / `uint32` (unsigned) | `sql.NullInt32`   |
| bigint                                              | `int64` / `uint64` (unsigned) | `sql.NullInt64`   |
| year                                                | `int16`                       | `sql.NullInt16`   |
| float, double, real                                 | `float64`                     | `sql.NullFloat64` |
| decimal, dec, fixed                                 | `string`                      | `sql.NullString`  |
| boolean, bool                                       | `bool`                        | `sql.NullBool`    |
| date, datetime, timestamp, time                     | `time.Time`                   | `sql.NullTime`    |
| json                                                | `json.RawMessage`             | `json.RawMessage` |
| blob, binary, varbinary                             | `[]byte`                      | `sql.NullString`  |
| enum                                                | `string`                      | `string`          |

MySQL supports unsigned types — `uint8`, `uint16`, `uint32`, `uint64` for unsigned integer columns.

### MySQL primary keys

pgxgen treats each primary-key column as non-nullable, whether the key is
declared inline, at table level or with `ALTER TABLE ... ADD PRIMARY KEY`.
For example, `id BIGINT UNSIGNED, PRIMARY KEY (id)` produces `ID uint64`.
A nullable column in a `UNIQUE` constraint keeps its nullable Go type.

The bundled sqlc reads the column declaration when it infers MySQL parameter
types and local models. With `id BIGINT, PRIMARY KEY (id)`, a query can accept
`sql.NullInt64` even though the shared model uses `int64`. Declare the column
as `id BIGINT NOT NULL` to give both generators the same nullability.

## SQLite Type Mapping

| SQL Type                               | NOT NULL          | Nullable          | Nullable (pointers) |
| -------------------------------------- | ----------------- | ----------------- | ------------------- |
| integer, int, bigint, smallint, etc.   | `int64`           | `sql.NullInt64`   | `*int64`            |
| text, varchar, char, clob, nchar, etc. | `string`          | `sql.NullString`  | `*string`           |
| real, double, float                    | `float64`         | `sql.NullFloat64` | `*float64`          |
| boolean, bool                          | `bool`            | `sql.NullBool`    | `*bool`             |
| date, datetime, timestamp              | `time.Time`       | `sql.NullTime`    | `*time.Time`        |
| decimal, numeric                       | `float64`         | `sql.NullFloat64` | `*float64`          |
| json, jsonb                            | `json.RawMessage` | `json.RawMessage` | —                   |
| blob                                   | `[]byte`          | `[]byte`          | —                   |

### SQLite primary keys

On ordinary rowid tables, `id TEXT PRIMARY KEY` permits `NULL`. This also
applies to each column of a composite key that lacks `NOT NULL`. Shared
models now use the nullable type and the `nullable: true` entry in
`sqlc.overrides.types` when present. These fields no longer receive
`models.custom_tags`. Check any explicit column or model type overrides
for support for `NULL`.

After regenerating, check `user.ID.Valid` before reading `user.ID.String`
for a text key. With `models.emit_pointers_for_null: true`, check
`user.ID != nil` before dereferencing `*user.ID`. If every row needs a key,
fix existing null values and migrate to `id TEXT NOT NULL PRIMARY KEY`.
Check sqlc query parameters and local models separately.

Primary key fields remain non-nullable in `STRICT` and `WITHOUT ROWID`
tables and for rowid aliases such as `id INTEGER PRIMARY KEY`. The inline
form `id INTEGER PRIMARY KEY DESC` does not alias the rowid.

## Overriding Types

### In models config

```yaml
models:
  type_overrides:
    - sql_type: timestamptz
      go_type: time.Time
    - sql_type: numeric
      go_type: decimal.Decimal
      import: github.com/shopspring/decimal
```

Model overrides match the SQL type regardless of nullability. For a local
type such as `CustomerID`, omit `import`. For an external type, set `import`
to its package path. The qualifier in `go_type` sets the local package name.
For example, `go_type: '[]*money.Decimal'` with the import above uses
`money` as the alias. With an unqualified type, pgxgen infers a package
name from the import path.

Only types used by generated fields and nullable enums contribute imports.
Use the same qualifier for every use of one package, and distinct qualifiers
for different packages. Set `package` inside a sqlc `go_type` mapping to
choose its qualifier, for example
`go_type: {import: github.com/shopspring/decimal, package: money, type: Decimal, pointer: true}`.
Use sqlc overrides for separate nullable mappings or to apply the same type
to generated queries.

In `sqlc.overrides.types` and `sqlc.overrides.columns`, `go_type` takes a
string or a mapping. A mapping requires `type`. The optional `import` and
`package` fields are strings. Set `import` when specifying a package alias.
Use YAML booleans for `pointer` and `slice`. Unknown keys such as `pointr`
fail validation even when the project generates only models.

### In sqlc overrides

```yaml
sqlc:
  overrides:
    types:
      - db_type: uuid
        go_type: "github.com/google/uuid.UUID"
      - db_type: uuid
        nullable: true
        go_type: "github.com/google/uuid.NullUUID"
    columns:
      - column: orders.amount
        go_type: "github.com/shopspring/decimal.Decimal"
```

### Column overrides across schemas

Use the SQL name of the table or view and its column. The short form
`users.id` only applies to the default schema, which is `public` for
PostgreSQL and MySQL and `main` for SQLite. Use `shop.users.id` for a
table in `shop` and `shop.roster.id` for a view in the same schema.

```yaml
sqlc:
  overrides:
    columns:
      - column: users.id
        go_type: int32
      - column: shop.users.id
        go_type: int64
        go_struct_tag: 'json:"shop_id"'
```

With shared models, an explicit `public.users.id` takes precedence over
`users.id` regardless of YAML order. The rule applies separately to
`go_type` and `go_struct_tag`. A qualified tag can therefore replace the
short form's tag while keeping its type. A tag such as `json:"shop_id"`
replaces the generated JSON tag for that field. These rules cover exact
names, without wildcard patterns or dots inside an identifier.

If your shared models previously relied on `users.id` affecting every
schema, add an explicit entry for each additional schema and regenerate
the models and queries together.
