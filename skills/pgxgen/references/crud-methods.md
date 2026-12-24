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

## Writes

**Set `primary_column` or explicit filters for updates and deletes.**
Without either, a write can affect every row. The configured primary column
adds an equality parameter to `get`, `update` and `delete`. It does not
automatically exclude that column from the update list.

- Use `skip_columns` for database-generated values or immutable fields.
- `column_values` injects fixed SQL expressions. Quote SQL strings inside YAML,
  for example `status: "'active'"`. Keep user input in query parameters.
- `returning: "*"` or a column list on PostgreSQL and SQLite adds
  `RETURNING` and selects `:one`. MySQL uses `:exec`.
- `batch_create` omits skipped columns and columns with fixed expressions.
  Supply database defaults for those values. For full Go generation use
  PostgreSQL with pgx. On MySQL, `pgxgen generate crud` can emit SQL, but
  embedded sqlc needs a MySQL driver setting that pgxgen does not expose
  for `:copyfrom`. SQLite rejects this method.

## Filters and pagination

Use `where` to describe comparisons. Empty options give an equality parameter.
Use `operator` for alternatives such as `>=`, `!=` or `LIKE`. A fixed `value`
is SQL. For example, `{operator: IS, value: "NULL"}` tests for NULL.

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
in parentheses. PostgreSQL reserves explicit parameter numbers found in
these filters. MySQL and SQLite use `?`. For `find`, `order.direction`
defaults to `DESC` and `limit: true` adds both limit and offset parameters.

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
For custom read templates, `{{ .ReadWhere }}` combines both conditions.
Handwritten queries must include their own soft-delete filter.
