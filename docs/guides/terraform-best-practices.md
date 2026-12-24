---
page_title: "Terraform best practices"
subcategory: "Operations"
description: |-
  Provider requirements, credentials, state boundaries, and module design for MotherDuck roots.
---

# Terraform best practices

This guide covers module shape, state safety, credentials, and lifecycle behavior for production MotherDuck roots.

## Provider requirements

Every root module and reusable child module should declare the provider source and a version constraint. Root modules use a pessimistic constraint such as `~> 0.4.0`. Reusable modules declare a range and let the root module choose the exact version:

```hcl
terraform {
  required_version = ">= 1.5.0"

  required_providers {
    motherduck = {
      source  = "motherduckdb/motherduck"
      version = ">= 0.3.0, < 1.0.0"
    }
  }
}
```

Provider configuration belongs in the root module. Child modules should receive provider configurations from the caller instead of defining their own tokens.

```hcl
provider "motherduck" {}

module "tenant_data" {
  source = "./modules/tenant-data"

  providers = {
    motherduck = motherduck
  }
}
```

### Choose the initial database

Leave `database` unset for a root that creates databases. Build dependencies
by referencing `motherduck_database.warehouse.name` on downstream resources.
Terraform configures the provider before those databases exist.

For an existing database, set `database` to attach it without the full
workspace. The provider then uses `attach_mode = "single"`. Without `database`,
it uses `workspace`. An explicit `attach_mode` takes precedence. System catalogs such as
`memory` and `md_information_schema` can still appear. This setting changes
initial attachment only. Use separate accounts and grants for access control.

## Credentials

Use environment variables in automation instead of committing tokens into `.tf` or `.tfvars` files.

- Set `MOTHERDUCK_TOKEN` for SQL resources and data sources.
- Set `MOTHERDUCK_ADMIN_TOKEN` for REST administration resources and data sources.

Service accounts, managed tokens, and compute settings use REST.
Roles, grants, databases, and shares use SQL. Creating a service account
leaves the SQL connection unchanged. See [authentication](authentication.md)
for the identity required by each root.

Leave `api_base_url` unset unless you are testing against a local server or routing through a controlled proxy. When you set it, use an absolute HTTPS URL with a host. HTTP is allowed only for a loopback host. Do not put query strings, fragments, credentials, or tokens in `api_base_url`.

The provider validates `api_base_url` and `attach_mode` during `terraform validate` so common configuration mistakes fail before credentials are needed.

Access token resources expose the newly created token once. Treat the resulting Terraform state as sensitive infrastructure data. Store state only in an encrypted backend with tightly scoped access.

Keep storage credentials out of state where Terraform allows it. With Terraform 1.11 or later, set `motherduck_secret` values in `params_wo` or `flight_params_wo` and change `params_wo_version` to rotate them. Scope each storage secret to the narrowest path it needs.

Give each BI tool, application, and AI agent its own service account and a `read_scaling` token. MotherDuck rejects writes on that token type, and compute usage is recorded per account. See [BI tools and AI agents](bi-and-agent-readers.md).

## State boundaries

Keep organization administration separate from warehouse state. Give the
warehouse root the writer's token and keep the admin credential in the
bootstrap workflow. If a root needs both, restrict access to its plans
and state as tightly as the bootstrap state.

Use data sources for lookups and ephemeral resources for temporary credentials.
Run data loads, migrations, and backfills from a pipeline. Use the MotherDuck
CLI or Blueprints for application code. If Terraform owns a Flight definition,
make it the only tool that updates that definition.
See [resource scope](resource-scope.md).

## Module design

Group objects by who can change and destroy them. A database and its
schemas often belong together. A reader account can outlive a specific share,
so keep its credentials separate when the two have different lifetimes.

For multi-tenant deployments, start from the blueprint modules: [writer bootstrap](blueprint-writer-bootstrap.md) creates the writer service account and token, and [read hypertenancy](blueprint-read-hypertenancy.md) creates per-tenant databases, shares, and readers owned by that writer.

Only the owner of a database can write to it, and only the share owner can run `GRANT READ ON SHARE`. Apply tenant data-plane modules with the writer service account's token so the writer owns the databases it must write to and the shares it must grant.

## Naming

Use a stable internal tenant ID. Replacing every punctuation character with
an underscore can map two tenants to the same database. Reject ambiguous
values before generating names.

```hcl
variable "tenant_id" {
  type     = string
  nullable = false

  validation {
    condition     = can(regex("^[a-z][a-z0-9_]{0,39}$", var.tenant_id))
    error_message = "Use 1 to 40 lowercase letters, digits or underscores, starting with a letter."
  }
}

locals {
  database_name = "tenant_${var.tenant_id}"
  share_name    = "share_${var.tenant_id}"
  reader_name   = "svc_reader_${var.tenant_id}"
}
```

Avoid personal data in names, resource addresses, and logs. Database, schema,
and relation names cannot contain dots because import IDs use dots to separate
components. Avoid leading and trailing whitespace.

## Catalog data sources

Use the smallest lookup that answers the question.

| Question | Data source |
| --- | --- |
| Must a database already exist? | [motherduck_database](../data-sources/database.md) |
| Could a name be absent? | [motherduck_databases](../data-sources/databases.md) with a `name` filter |
| Which share do I own? | [motherduck_owned_share](../data-sources/owned_share.md) by name |
| What did I receive? | [motherduck_share](../data-sources/share.md) by URL |
| Who has a direct grant? | [Share grants](../data-sources/share_grants.md) or [Guide grantees](../data-sources/guide_grantees.md) |

Use typed `rows` for the fields you need. The sensitive `rows_json` string
can include share URLs, account metadata, and tenant names. Some catalog
values use uppercase strings such as `RESTRICTED`. Resource arguments use
lowercase strings such as `restricted`.

Set a positive `limit` to page through large results. A zero limit returns
no rows. [Flight runs](../data-sources/flight_runs.md) default to 50 rows.
[Flight logs](../data-sources/flight_logs.md) default to the last 100 lines.

## Sensitive outputs

Only output generated access tokens when the caller needs to pass them to a secret manager. Mark those outputs sensitive.

```hcl
output "reader_token" {
  value     = motherduck_access_token.reader.token
  sensitive = true
}
```

Do not print sensitive outputs with `terraform output -raw` in CI logs.

## SQL function availability

Dive and Flight SQL function availability can vary by account, plan, region, and client version. The provider checks required SQL functions before resource operations and fails with an explicit availability diagnostic when a surface is not exposed.

## Lifecycle behavior

Review more than the resource count. An update can remove data or change
who has access without replacing the resource.

| Object | Check before applying |
| --- | --- |
| [Service account](../resources/service_account.md) | A new username can replace the owner. A description change fails the plan. A case-only username change keeps the account |
| [Access token](../resources/access_token.md) | A change to name, type, or lifetime replaces the token. [Rotate with overlap](authentication.md#rotate-and-retire-credentials) before revoking the old credential |
| [Duckling configuration](../resources/duckling_config.md) | Size and pool changes update in place. Omit cooldowns for Pulse. Removing this resource leaves the live settings in place |
| [Database](../resources/database.md) | Retention updates in place. A new storage path can replace the database. Destroy also drops unmanaged objects inside a native database |
| [Schema](../resources/schema.md) | Destroy refuses a nonempty schema by default. `cascade_on_delete` also removes unmanaged objects |
| [Table](../resources/table.md) | Dropping a column loses its values. Changing a type or primary key replaces the table. Check downstream views, including those outside Terraform |
| [View](../resources/view.md) | A changed query updates in place. Supply a single query body without a trailing semicolon |
| [Trigger](../resources/trigger.md) | A failing statement fails the write that fires it. Check that every writer runs DuckDB 2.0.1 or later, and add the tables to `replace_triggered_by` |
| [Share](../resources/share.md) | Replacing a share changes its URL and drops its secure views. [Recreate policies](row-and-column-security.md#keep-policies-and-the-share-together) and check reader attachments |
| [Share grant](../resources/share_grant.md) | A revoked direct grant is restored. Check inherited and out-of-state access separately |
| [Snapshot](../resources/snapshot.md) | Destroy removes its name. Retained bytes can outlive the name |
| [Secret](../resources/secret.md) | Terraform can detect configured scope drift. MotherDuck does not return credential values for comparison |
| [Dive](../resources/dive.md) | Content and mounts update in place. Clearing an existing description requires replacement |
| [Flight](../resources/flight.md) | Send the full desired configuration and secret list. Removing the schedule disables it. Removing `access_token_name` requires replacement |

After a failed apply, check the remote object and refresh the plan before
retrying. A write can succeed even when the subsequent read fails. Recreating
a missing database restores its definition without recovering its rows.

## Imports

Import durable objects before letting Terraform manage them:

```bash
terraform import motherduck_database.analytics analytics
terraform import motherduck_schema.core analytics.core
terraform import motherduck_table.events analytics.core.events
terraform import motherduck_view.daily analytics.core.daily
terraform import motherduck_trigger.audit analytics.core.events.audit
terraform import motherduck_secret.s3_loader tenant_s3_loader
terraform import motherduck_share.analytics analytics_share
terraform import motherduck_share_grant.customer analytics_share/user/svc_reader_tenant
terraform import motherduck_snapshot.monthly analytics.monthly_snapshot
```

Access tokens import with `<username>/<token_id>`:

```bash
terraform import motherduck_access_token.reader svc_reader_tenant/c04c2f00-10ad-4ed7-acb7-f2b993b536b3
```

Run `terraform plan` after import. Quote the full ID if it contains spaces.
A missing component such as the schema in `db..table` is invalid.

- Match the canonical query body of an imported view. DuckDB can omit the
  view's own database qualifier.
- Check [DuckLake and Iceberg import limitations](../resources/database.md)
  before setting options that MotherDuck cannot report.
- Secret values and original access tokens cannot be recovered by importing
  metadata. Arrange a controlled rotation if you need new credentials.

## Validation workflow

Use ordinary Terraform validation in root modules and reusable modules:

```bash
terraform fmt -check -recursive
terraform init
terraform validate
terraform plan -out=tfplan
```

Review the saved plan before running `terraform apply tfplan`. For CI,
see [plan review and verification](automation.md).

For reusable modules, also validate a small fixture that exercises default inputs and at least one realistic tenant or database configuration. Keep module outputs narrow and mark generated tokens, share URLs, and row-style catalog JSON outputs as sensitive.

Provider contributors should use the repository targets described in [Contributing](https://github.com/motherduckdb/terraform-provider-motherduck/blob/main/CONTRIBUTING.md) instead of copying provider-development commands into customer modules.
