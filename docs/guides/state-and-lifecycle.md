---
page_title: "State, imports, and lifecycle"
subcategory: "Operations"
description: |-
  Imports, replacement behavior, drift, and protecting data in Terraform state.
---

# State, imports, and lifecycle

## Decide who owns the object

| You want to | Use | Effect |
| --- | --- | --- |
| Read an existing database | [Database data source](../data-sources/database.md) | Fails if the database is missing and leaves its lifecycle with the owner |
| Create an empty database | [Database resource](../resources/database.md) | Terraform can later drop the database and all of its contents |
| Adopt an existing database | A matching resource and an [import](#imports) | Terraform records the existing object at one state address |
| Move a resource within the same state | A [moved block](https://developer.hashicorp.com/terraform/language/modules/develop/refactoring) | Preserves the binding when the resource address changes |

Keep one owning state per object. Before moving ownership between tools,
read [resource scope and migration](resource-scope.md). For a machine-readable
summary of proposed actions, see [plan review](automation.md).

## Credentials and state

`sensitive` hides values in normal CLI output. It does not encrypt state or plan
files. Use an encrypted remote backend with access controls and locking. Do not
commit state, saved plans, or credential files.

Access-token secrets are returned only at creation. Refresh preserves the
existing secret, while import cannot recover it. Importing a secret resource
also cannot recover its original credential-bearing creation SQL.

A `motherduck_secret` can keep its values out of state. With Terraform 1.11 or
later, set them in the write-only arguments `params_wo` or `flight_params_wo`,
and change `params_wo_version` to write new values. See
[secret](../resources/secret.md).

The Dive embed-session data source persists its credential in state and is
deprecated. For Terraform 1.10 or later, use the ephemeral resource where the
configuration accepts ephemeral values.

## Imports

Write a matching resource block before importing, using the import example on
that resource's reference page. Then run `terraform plan` and reconcile any
differences before applying. Terraform 1.5 or later also supports declarative
`import` blocks.

For example, to adopt an existing native database named `analytics`, add
both blocks to a root configured for its owner.

```hcl
resource "motherduck_database" "analytics" {
  name = "analytics"

  lifecycle {
    prevent_destroy = true
  }
}

import {
  to = motherduck_database.analytics
  id = "analytics"
}
```

Run `terraform plan -out=adopt.tfplan`. Look for one import. Investigate
any updates or replacements before applying. With an approved plan, run
`terraform apply adopt.tfplan`, then confirm a second plan is empty. See
[database import limitations](../resources/database.md) before adopting
DuckLake or Iceberg databases.

SQL object IDs use dots to separate database, schema, and object components.
Resource-name validators reject ambiguous dotted components. REST token IDs and
grant IDs use slash-separated components. Dives, Flights, and Guides use UUIDs.
Flight runs intentionally do not support import.

Imported table types use canonical server spellings. A configured equivalent
type such as `INT` is preserved during normal refresh. Adding or dropping a
column updates the table in place. Changing a column type or the primary key
replaces the table and its rows, so review those plans carefully.

## Databases owned by another deployment

Use the [`motherduck_database` data source](../data-sources/database.md) to look
up a required database by name without taking ownership of its lifecycle.
The lookup ignores letter case and fails if the caller cannot see a matching
database. Use its name or UUID in dependent configuration, for example
when [adding a table](existing-database.md).

Use [`motherduck_databases`](../data-sources/databases.md) for inventory
queries where an empty list is valid. An empty list can also mean the
caller lacks visibility. Check the owner before creating a database with
that name.

This check confirms catalog visibility when Terraform reads it, not the
presence of rows or access to every table. Keep application data checks in the
pipeline that loads or deploys the application.

## Destruction and drift

| Proposed change | What happens to the data |
| --- | --- |
| Drop a column or rename a key in `columns` | The old column and its values are dropped. A rename adds an empty column |
| Change a column type, primary key, or existing column order | The table is replaced. Migrate important data first |
| Change `INT` to `INTEGER` | Equivalent aliases preserve the table |
| Delete a service account | The account can take its owned databases with it. Review its inventory before removing the resource |

If a managed object disappears, the next plan can propose recreating it.
Some MotherDuck operations report inaccessible objects as missing. Check
the SQL identity and permissions before accepting an unexpected create.
Recreating a table restores its definition without recovering its rows.

For important databases, consider `lifecycle { prevent_destroy = true }`.
It protects against planned destruction while the resource block remains in
configuration. It does not prevent manual deletion or protect an object after
its configuration is removed.

Schema destruction is restrictive by default. Set `cascade_on_delete = true` only when
Terraform should destroy all contained objects. Snapshot
destruction removes the name from the snapshot. It does not guarantee immediate
physical deletion of retained historical data.

Flight definitions are durable configuration. Flight runs are explicit
operations: creating or replacing a run can execute Python again. Do not use
them for recurring schedules. Configure the Flight's schedule instead.

## Dives and missing data dependencies

The service stores Dive source without JSX compilation during Terraform apply. Invalid JSX can therefore deploy successfully and fail when opened.
Compile or preview Dive content in the application deployment workflow, and open
the saved Dive to verify rendering before treating the deployment as healthy.

A successful plan checks managed objects, not whether every SQL query inside a
Dive or Flight will run. If a Dive references an existing database only through
its source code, dropping that database can leave a no-op Terraform plan while
the Dive query and the next Flight run fail. Manage the database and table as
resources, or validate externally managed dependencies in the deployment
pipeline before publishing application changes.

Recreating a managed database or table restores its configured structure. It
does not restore rows loaded by a previous Flight. `depends_on` orders Terraform
operations but does not rerun an already completed Flight run when a table is
recreated. Run the pipeline again after structural repair, then check its output.
For an existing deprecated `motherduck_flight_run` resource, an explicit
`-replace` or `replace_triggered_by` can request another execution. Prefer an
explicit deployment pipeline for new work.

## Troubleshooting

| Symptom | First check |
| --- | --- |
| Missing SQL token | Supply `MOTHERDUCK_TOKEN` to the Terraform process |
| Admin token required | REST administration needs `MOTHERDUCK_ADMIN_TOKEN` |
| SQL function unavailable | Confirm account permissions, region, and client support |
| Database fails during provider setup | Provider-level `database` must already exist |
| Unexpected replacement | Inspect the plan, imported defaults, and resource identity |
| Stuck or interrupted apply | Inspect remote state, recover the lock through the backend procedure, then plan again |

Never paste complete state, access tokens, share URLs, or Flight logs into an
issue. Report minimal configuration and redacted diagnostics.
