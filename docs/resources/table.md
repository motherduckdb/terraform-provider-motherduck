---
page_title: "motherduck_table Resource - motherduck"
subcategory: "Data warehouse"
description: |-
  Manages a MotherDuck table definition. Adding or dropping a column updates the table in place. Changing a column type, the primary key, or the order of existing columns replaces the table.
---

# motherduck_table (Resource)

Manage a table's column definitions while a pipeline manages its rows. Use this
for stable landing or serving tables whose schema belongs in Terraform.

## Review the plan before applying

| Change | Terraform action | Data impact |
| --- | --- | --- |
| Add a column at the end | Update | Existing rows remain |
| Drop a column | Update | Values in that column are deleted |
| Rename a column key | Drop the old column and add a column | Values do not move to the new name |
| Change only the case of a column name | Replace | The table and its rows are removed |
| Change an existing type, primary key, or existing column order | Replace | The table and its rows are removed |
| Use an equivalent type alias such as `INT` for `INTEGER` | Update state | No table replacement |

When a new column's type depends on another resource, Terraform can plan
the addition before the type is known. The provider checks the resolved
type before changing the table. For an existing table, the column names and
the types of retained columns must be known during planning. Resolve those
inputs first if the plan cannot compare them.

Before an in-place update, the provider checks the live table against the
saved plan. For example, if someone added another column after you planned,
the provider stops before it can drop that column. Review a new plan and
include the extra column in `columns` if you want to keep it. Avoid concurrent
schema edits during apply. The checks do not lock the table between statements.

For a rename that must preserve values, plan a data migration before changing
the configuration. Give one tool ownership of the table definition.

A table replacement also drops its triggers. Manage them with
[motherduck_trigger](trigger.md) and `replace_triggered_by` so that the same
apply creates them again. Restore triggers defined outside Terraform yourself.

## Order and constraints

`columns` is a map from column name to DuckDB type, so it does not carry an
order. Three optional arguments describe the rest of the table:

- `column_order` lists every column in the order the table should have. When
  it is omitted, a new table gets its columns in alphabetical order. A column
  added later is always appended, so add its name at the end of the list.
- `primary_key` lists the key columns. It is set when the table is created.
  DuckLake databases do not support primary keys.
- `not_null` lists the columns that reject `NULL`. It can change in place.
  MotherDuck rejects `SET NOT NULL` when the column already holds a `NULL`.

When one of these arguments is omitted, Terraform records what MotherDuck
reports and does not change it, so an imported table keeps its constraints.
Use explicit column lists in inserts unless `column_order` is set. Equivalent
type aliases, such as `INT` and `INTEGER`, are compared semantically.
Respelling a type with an alias, for example after an import that recorded
`INTEGER`, updates state in place and does not replace the table.

An update that fails partway, for example on a `SET NOT NULL`, keeps the
statements that already ran. Terraform reads back the live table when possible.
Refresh and review a new plan before retrying.

Refresh detects case changes inside ENUM labels, including nested ENUM types.
These changes affect the values the column accepts. Review any replacement plan
before applying because replacing a table removes its rows. To retain the live
type and data, update the configured type to match it instead.

The database, schema, and name also require replacement when changed. A change
in the letter case of the database name only updates state because MotherDuck
resolves database names case-insensitively. In the schema and table name,
DuckDB folds only the ASCII letters A to Z, so a change in the case of those
letters only updates state. Any other change, such as `Äpfel` to `äpfel`,
names a different table and replaces it.

If the provider cannot compare column types during planning, for example after
a connection error, the plan fails instead of replacing the table. The provider
resolves column types in the current database of its connection, not in the
table's database. Qualify a type created with `CREATE TYPE` with its database
and schema, such as `analytics.main.mood`, or write out its definition, such as
`ENUM('ok', 'sad')`.

Destroy drops the table. Import uses `<database>.<schema>.<table>` and reads its existing
column definitions, column order, primary key, and `NOT NULL` constraints.

See [the layered warehouse](../guides/warehouse-examples.md) for a table whose
rows are refreshed without recreating its definition.

## Example Usage

```terraform
resource "motherduck_database" "analytics" {
  name = "analytics"
}

resource "motherduck_schema" "mart" {
  database = motherduck_database.analytics.name
  name     = "mart"
}

resource "motherduck_table" "events" {
  database = motherduck_database.analytics.name
  schema   = motherduck_schema.mart.name
  name     = "events"

  columns = {
    event_id    = "VARCHAR"
    occurred_at = "TIMESTAMP"
    payload     = "JSON"
  }

  # Optional. Without column_order, a new table has its columns in
  # alphabetical order.
  column_order = ["event_id", "occurred_at", "payload"]
  primary_key  = ["event_id"]
  not_null     = ["occurred_at"]
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `columns` (Map of String) Map of column name to DuckDB SQL type. Adding a column runs `ALTER TABLE ... ADD COLUMN`, and removing one runs `ALTER TABLE ... DROP COLUMN`, which deletes the data in that column only. Renaming a key drops the old column and adds a new one. Changing the type of an existing column replaces the table. Type aliases such as `INT` and `INTEGER` are compared semantically, so a change that only respells a type updates state in place.
- `database` (String) Database that contains the table. Changing only the letter case updates state in place.
- `name` (String) Table name. Changing only the case of ASCII letters updates state in place. Any other change, including the case of a non-ASCII letter such as `Ä`, names a different table and replaces it.
- `schema` (String) Schema that contains the table. Changing only the case of ASCII letters updates state in place. Any other change replaces the table.

### Optional

- `column_order` (List of String) Order of the columns in the table. When set, it must list every key of `columns` exactly once. When omitted, a new table gets its columns in alphabetical order and Terraform records the order MotherDuck reports. A column added later is appended after the existing columns. Any other change to the order of existing columns replaces the table.
- `not_null` (Set of String) Columns that reject `NULL`. Each entry must be a key of `columns`. Changes run `ALTER TABLE ... ALTER COLUMN ... SET NOT NULL` or `DROP NOT NULL` in place. MotherDuck rejects `SET NOT NULL` when the column already holds a `NULL`. Primary key columns always reject `NULL` and do not need to be listed. When omitted, Terraform records the constraints MotherDuck reports and does not change them.
- `primary_key` (List of String) Columns of the table's primary key, in key order. Each entry must be a key of `columns`. Changing a configured value replaces the table. When omitted, Terraform records the primary key MotherDuck reports and does not change it. DuckLake databases do not support primary keys.

### Read-Only

- `id` (String) Table resource ID in `<database>.<schema>.<table>` form.

## Import

```shell
terraform import motherduck_table.events 'analytics.mart.events'
```
