---
page_title: "motherduck_database Resource - motherduck"
subcategory: "Data warehouse"
description: |-
  Manages a MotherDuck database using public SQL.
---

# motherduck_database (Resource)

Create a database as the SQL identity in `MOTHERDUCK_TOKEN`. Its owner is the
account that can write its data. Use a separate account when ownership or writer
compute must be isolated.

MotherDuck creates native databases with DuckDB 2.0 storage. A read-write
attach can upgrade older storage or a [DuckLake catalog](../guides/data-lake.md).
Read-only access does not trigger the upgrade. This is a service-side change
and does not require replacing the Terraform resource.

## Usage and lifecycle

- Native storage is the default. Select `database_type = "ducklake"` only for a
  deliberate DuckLake deployment. `data_path`, `encrypted`, and
  `data_inlining_row_limit` are DuckLake-only.
- `data_inlining_row_limit` sets how many rows an insert can keep inline in the
  DuckLake catalog before MotherDuck writes a data file. MotherDuck accepts it
  only at creation and does not report it back, so Terraform keeps the
  configured value. Changing a recorded value replaces the database. Removing
  it from the configuration keeps the database.
- Adding `data_inlining_row_limit` to a database whose state has no recorded
  value, such as an imported database, does not replace it. Terraform records the value in place without
  running SQL and warns that MotherDuck cannot verify it.
- Select `database_type = "iceberg"` to register an existing Iceberg REST
  catalog as a MotherDuck database. See [Iceberg catalogs](#iceberg-catalogs).
- Use `transient = true` for a transient database, not a database type named
  `transient`.
- Snapshot retention updates in place. Name and create-only storage options
  require replacement. MotherDuck compares database names case-insensitively,
  so a change in the letter case of `name` only updates state and does not
  drop the database.
- Destroy drops the database and its contents, including data loaded outside
  Terraform. Add `lifecycle { prevent_destroy = true }` for an important
  database while its resource block remains managed.
- Do not put a database created here in the provider's `database` setting.
  Reference its name from downstream resources instead.

Import uses the database name. Public catalogs do not reconstruct DuckLake
`data_path`, `encrypted`, or `data_inlining_row_limit`. Omit `data_path` and
`encrypted = true` after import unless replacement is intentional.
`encrypted = false` means the same as leaving it unset and keeps the database. A
`data_inlining_row_limit` added after import is recorded without replacement.

## Iceberg catalogs

`database_type = "iceberg"` does not create an Iceberg catalog. It registers an
existing Iceberg REST catalog, such as Amazon S3 Tables, AWS Glue, Apache
Polaris, Cloudflare R2 Data Catalog, or Databricks Unity Catalog, as a
MotherDuck database. Reads and writes run on MotherDuck compute.

- Put the catalog credentials in a MotherDuck secret, for example a
  `motherduck_secret` with `type = "iceberg"` or `type = "s3"`, and pass its
  name as `iceberg.secret`. The `iceberg` block accepts catalog settings only,
  never credentials.
- `iceberg.secret` and `iceberg.default_schema` are required. The namespace in
  `default_schema` must already exist in the catalog.
- `endpoint`, `warehouse`, `endpoint_type`, and `read_only` identify the
  catalog, so changing one replaces the database. Every other option changes
  in place with `ALTER DATABASE`, and MotherDuck reattaches the catalog
  immediately. Removing an optional setting clears it so the catalog default applies.
- MotherDuck connects to the catalog only through public addresses. An
  `endpoint` that resolves to a private, loopback or link-local address fails.
- MotherDuck does not report Iceberg options back. Terraform keeps the values
  it last applied and cannot detect changes made outside Terraform.
- Removing the entire `iceberg` block keeps the database and stops managing its
  options.
- Iceberg databases cannot be shared and do not support `transient`,
  `snapshot_retention_days`, or MotherDuck snapshots. The Iceberg catalog
  keeps its own snapshot history.
- Destroy drops only the MotherDuck database. The catalog and its tables stay
  in place. A `motherduck_schema` in an Iceberg database creates and drops the
  namespace in the catalog itself.
- Do not manage Iceberg tables with `motherduck_table`. MotherDuck does not
  list Iceberg table columns in `duckdb_columns()`, so the table resource
  cannot read them back from `information_schema.columns`.

For Amazon S3 Tables, set `endpoint_type = "s3_tables"` and use the table
bucket ARN as `warehouse`. For AWS Glue, set `endpoint_type = "glue"` and use
the AWS account ID as `warehouse`. Both derive the endpoint, so omit
`endpoint`.

To import an Iceberg database, add the full `iceberg` block to the
configuration before the first apply. The first apply after import runs
`ALTER DATABASE` with the configured in-place options and adopts the identity
options without replacing the database, because MotherDuck cannot report
which catalog the database points to. Check that `endpoint`, `warehouse`,
`endpoint_type`, and `read_only` match the existing database.

See the MotherDuck [Apache Iceberg guide](https://motherduck.com/docs/integrations/file-formats/apache-iceberg/)
for catalog-specific setup.

See [warehouse deployment](../guides/warehouse-examples.md) and
[state and imports](../guides/state-and-lifecycle.md).

## Example Usage

```terraform
# Destroy drops the database and all of its data. Add
# lifecycle { prevent_destroy = true } to databases that hold production data.
resource "motherduck_database" "analytics" {
  name                    = "analytics"
  snapshot_retention_days = 7
}
```

An Iceberg catalog database:

```terraform
# Register an existing Iceberg REST catalog as a MotherDuck database. The
# catalog credentials live in a MotherDuck secret, for example a
# motherduck_secret with type = "iceberg", and the default_schema namespace
# must already exist in the catalog.
resource "motherduck_database" "lakehouse" {
  name          = "lakehouse"
  database_type = "iceberg"

  iceberg = {
    secret         = "lakehouse_catalog"
    endpoint       = "https://catalog.example.com"
    warehouse      = "analytics_warehouse"
    default_schema = "default"
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `name` (String) Database name. Must be a single MotherDuck SQL identifier of at most 254 characters without a forward slash. MotherDuck compares database names case-insensitively, so changing only the letter case updates state in place instead of replacing the database.

### Optional

- `data_inlining_row_limit` (Number) DuckLake-only. Maximum number of rows an insert can keep inline in the DuckLake catalog instead of writing a data file. Emits the `DATA_INLINING_ROW_LIMIT` database option at creation. MotherDuck accepts this option only when creating a DuckLake database and does not report it back, so Terraform keeps the configured value. Changing a recorded value replaces the database. Adding it to a database whose state has no recorded value, such as an imported database or one created by an earlier provider release, records the value in place without SQL and does not verify it. Removing it keeps the database.
- `data_path` (String) DuckLake-only non-empty data path used when creating the database.
- `database_type` (String) `default`, `ducklake`, or `iceberg`. Use `transient = true` for transient databases. An `iceberg` database registers an existing Iceberg REST catalog and needs the `iceberg` block.
- `encrypted` (Boolean) DuckLake-only. When true, emits the `ENCRYPTED` database option at creation. When false, omits the option, so changing between false and unset keeps the database. Any other change replaces it.
- `iceberg` (Attributes) Options for an Iceberg REST catalog database. Required when `database_type = "iceberg"` and invalid otherwise. MotherDuck does not report these options back, so Terraform keeps the configured values and does not detect changes made outside Terraform. Removing the whole block together with `database_type` keeps the database and stops managing its options. Catalog credentials belong in a `motherduck_secret`, not here. (see [below for nested schema](#nestedatt--iceberg))
- `snapshot_retention_days` (Number) Historical snapshot retention in days. Must be nonnegative. MotherDuck enforces any account-specific upper bound.
- `timeouts` (Attributes) Optional operation timeouts. Values use Go duration syntax such as `30s`, `10m`, or `1h`. (see [below for nested schema](#nestedatt--timeouts))
- `transient` (Boolean) Whether to create the database as transient. Omit for the MotherDuck default.

### Read-Only

- `created_ts` (String) Database creation timestamp reported by MotherDuck.
- `id` (String) Database resource ID. This is the database name.
- `uuid` (String) Database UUID reported by MotherDuck.

<a id="nestedatt--iceberg"></a>
### Nested Schema for `iceberg`

Required:

- `default_schema` (String) Catalog namespace used to resolve unqualified table names. It must already exist in the catalog. Changed in place with `ALTER DATABASE`.
- `secret` (String) Name of the MotherDuck Iceberg or S3 secret that holds the catalog credentials. Changed in place with `ALTER DATABASE`.

Optional:

- `access_delegation_mode` (String) `vended_credentials` requests short-lived, table-scoped credentials from the catalog. `none` uses the secret's credentials directly. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `default_region` (String) Per-catalog region override. Defaults to the MotherDuck organization region. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `disable_multi_table_commit` (Boolean) Commit tables one at a time instead of using the catalog's multi-table commit endpoint. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `encode_entire_prefix` (Boolean) Send the catalog prefix as a single URL-encoded path component. MotherDuck turns this on whenever the option is present, so `false` and omitting it both leave it off. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `endpoint` (String) URL of the Iceberg REST catalog. Required unless the secret sets it or `endpoint_type` derives it. Identifies the catalog, so changing it replaces the database.
- `endpoint_type` (String) Well-known catalog flavor, `s3_tables` or `glue`. Identifies the catalog, so changing it replaces the database.
- `max_table_staleness` (String) DuckDB interval, such as `10 minutes`, for how long cached table metadata may be reused before it is reloaded. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `purge_requested` (Boolean) Ask the catalog to purge table data on `DROP TABLE`. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `read_only` (Boolean) Attach the catalog as read-only. Identifies the catalog, so changing it replaces the database.
- `remove_files_on_delete` (Boolean) Delete the underlying data files when a table is dropped. Turn it off for catalogs that handle their own cleanup, such as S3 Tables. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `skip_create_table_metadata_updates` (Boolean) Skip the metadata update that follows a non-staged `CREATE TABLE`, for catalogs that reject it. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `stage_create_tables` (Boolean) Create tables through the catalog's stage-create flow. Turn it off for catalogs that do not support staged creates. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `support_nested_namespaces` (Boolean) Address nested catalog namespaces as multi-level schema names. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `table_resolution` (String) When MotherDuck resolves table schemas: `lazy` resolves a table on first access and lists unresolved tables with a placeholder column, and `eager` resolves every table when the catalog is listed, which slows listing large catalogs. The catalog default is `lazy`, unless the database was created with the earlier `__experimental_load_table_metadata` option set to true, which MotherDuck treats as `eager` until `table_resolution` is set. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `use_metadata_location` (Boolean) Load table metadata from the metadata file at the location the catalog returns and treat that file as the source of truth, instead of the metadata in the catalog response. The catalog default is off. Changed in place with `ALTER DATABASE`. Removing it clears the option so the catalog default applies.
- `warehouse` (String) Catalog warehouse identifier. For Amazon S3 Tables this is the table bucket ARN, and for AWS Glue it is the AWS account ID. Identifies the catalog, so changing it replaces the database.


<a id="nestedatt--timeouts"></a>
### Nested Schema for `timeouts`

Optional:

- `create` (String) Optional timeout for creating a MotherDuck database, including DuckLake database setup.
- `delete` (String) Optional timeout for dropping a MotherDuck database.
- `read` (String) Optional timeout for refreshing MotherDuck database metadata.
- `update` (String) Optional timeout for updating database options such as snapshot retention.

## Import

```shell
terraform import motherduck_database.analytics 'analytics'
```
