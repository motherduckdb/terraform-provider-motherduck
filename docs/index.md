---
page_title: "MotherDuck Provider"
description: |-
  Build data warehouses and customer-facing analytics on MotherDuck with Terraform.
---

# MotherDuck Provider

Use `motherduckdb/motherduck` to manage databases, compute, service accounts,
and access to data in [MotherDuck](https://motherduck.com/docs/).

- **Check the connection** with the [read-only example](https://github.com/motherduckdb/terraform-provider-motherduck/tree/v0.4.11/examples/identity-check).
- **Test without a token** by [planning a table with a mock writer](guides/existing-database.md).
- **Create a database** with the configuration below, or [load orders and query daily revenue](guides/getting-started.md).
- **Automate a change** with the [agent and CI guide](guides/automation.md). It covers schema discovery, identity checks, and safe plan summaries.

The account behind `MOTHERDUCK_TOKEN` owns the database it creates. Each
account has its own compute, called a Duckling. A restricted share lets
another account query published data on its own compute.

![Terraform creates writer and reader accounts. The writer publishes a restricted share. The reader attaches it once and queries it on its own compute.](https://raw.githubusercontent.com/motherduckdb/terraform-provider-motherduck/main/docs/assets/readme-architecture.png)

## Create a database

Set `MOTHERDUCK_TOKEN` through your secret manager. Use a read-write token
for the intended owner and a database name that is free in that account.
Save this file in an empty directory.

```terraform
terraform {
  required_version = ">= 1.5.0"

  required_providers {
    motherduck = {
      source  = "motherduckdb/motherduck"
      version = "~> 0.4.0"
    }
  }
}

# The account behind MOTHERDUCK_TOKEN will own this database.
provider "motherduck" {}

resource "motherduck_database" "analytics" {
  name                    = "tf_quickstart_analytics"
  snapshot_retention_days = 7
}

output "database_name" {
  value = motherduck_database.analytics.name
}
```

```shell
terraform init
terraform validate
terraform plan -out=quickstart.tfplan
```

Check for one create and no changes or deletions. Apply the saved plan with
`terraform apply quickstart.tfplan`. Run `terraform output -raw database_name`
to confirm the name, then `terraform plan -detailed-exitcode`. Exit code
`0` means the configuration matches the deployed database.

Commit `.terraform.lock.hcl`. Keep plans and state private. When you finish
the exercise, review `terraform plan -destroy -out=cleanup.tfplan` and
apply that plan only if you intend to delete the database and all its data.

## Choose what to build

| Your next step | What you will build |
| --- | --- |
| [Create your first warehouse](guides/getting-started.md) | An orders table and a daily-revenue view, with sample data and a queryable result |
| [Choose a deployment architecture](guides/deployment-model.md) | Decide which accounts own data, which tools deploy it, and where queries run |
| [Build a layered warehouse](guides/warehouse-examples.md) | Raw, transformation, and marts databases with a repeatable refresh |
| [Separate development and production](guides/environments.md) | Independent writer identities, credentials, compute settings, and Terraform state |
| [Serve customer-facing analytics](guides/customer-facing-analytics.md) | One database and restricted share per customer, queried through tenant-specific readers |
| [Give BI tools and AI agents their own readers](guides/bi-and-agent-readers.md) | One curated share, with a separate read-only account, compute pool, and usage line per consumer |
| [Build a data lake on your own bucket](guides/data-lake.md) | A DuckLake database whose data files stay in your S3 prefix |
| [Deploy pipelines and dashboards](guides/blueprints-deployment.md) | Terraform infrastructure with Blueprints previews, staging, and production releases |
| [Manage roles and share access](guides/access-control.md) | Create roles, assign members, and grant access to shares |
| [Secure shared rows and columns](guides/row-and-column-security.md) | One share that filters rows per tenant and masks columns by role |

See [runnable projects](guides/examples.md) for complete Terraform roots and
[authentication](guides/authentication.md) for service-account setup.

## What Terraform manages

| Area | Resources | Typical use |
| --- | --- | --- |
| Warehouse structure | [Database](resources/database.md), [schema](resources/schema.md), [table](resources/table.md), [view](resources/view.md), [trigger](resources/trigger.md) | Provision landing tables, SQL models, and statements that run on data changes |
| Identity and compute | [Service account](resources/service_account.md), [access token](resources/access_token.md), [Duckling configuration](resources/duckling_config.md) | Separate pipelines, environments, and reader workloads |
| Data access | [Share](resources/share.md), [share grant](resources/share_grant.md), [share secure view](resources/share_secure_view.md), [role](resources/role.md), [role grant](resources/role_grant.md) | Publish curated data to accounts and teams, with per-consumer row and column rules |
| Application access | [Dive grant](resources/dive_grant.md), [Flight grant](resources/flight_grant.md), [Guide grant](resources/guide_grant.md) | Grant one user, role, or organization permission to read content or run a Flight |
| Storage access and recovery | [Secret](resources/secret.md), [snapshot](resources/snapshot.md) | Configure external storage access and named recovery points |
| Optional application definitions | [Flight](resources/flight.md), [Flight from GitHub](resources/flight_from_github.md), [Dive](resources/dive.md), [Guide](resources/guide.md) | Manage code and content only when Terraform is their sole deployment owner |

Terraform provisions structure. Your ingestion or transformation pipeline loads
and refreshes data. For Python Flights, Dive dashboards, and Guide content, the
recommended application deployment path is [MotherDuck Blueprints](guides/blueprints-deployment.md).
Dives and Guides are experimental provider resources. Flight-run resources are
deprecated. See [resource scope and migration](guides/resource-scope.md).

Data sources inspect existing objects without taking ownership. For example,
[current user](data-sources/current_user.md) checks the SQL identity and
[owned share](data-sources/owned_share.md) reads a share published by another
deployment workflow.

## Authentication

| Environment variable | Used for |
| --- | --- |
| `MOTHERDUCK_TOKEN` | SQL resources, including databases, shares, roles, and catalog reads |
| `MOTHERDUCK_ADMIN_TOKEN` | REST administration, including service accounts, tokens, and compute settings |
| `MOTHERDUCK_API_BASE_URL` | Optional REST API base URL override. Provider `api_base_url` takes precedence |

Supply only the credentials required by each Terraform root. A SQL token and an
organization admin token are separate credentials. Bootstrap identities first,
then run warehouse Terraform using the resulting writer token.
See [authentication and account ownership](guides/authentication.md).

## Connect an existing database

To [add a table to an existing database](guides/existing-database.md),
use the [database data source](data-sources/database.md) and check the SQL
writer. To take over the database's lifecycle, [import it](guides/state-and-lifecycle.md#imports).
Leave the provider's `database` argument unset when creating a database in
the same apply.

## Before using production data

- Use separate accounts and state for independent environments. Two tokens for
  the same account do not isolate its data.
- Read the resource's lifecycle notes before changing names or table columns.
  Changing a column type or the primary key replaces the table and its rows.
  Adding or dropping a column updates it in place.
- Store state and saved plans in an encrypted, access-controlled backend.
  `sensitive` masks output, but tokens and share URLs are still stored in state.
  With Terraform 1.11 or later, the write-only arguments of
  [secret](resources/secret.md) keep storage credentials out of state.
- Assign each object to one deployment tool. Terraform and dbt or Blueprints
  should not both manage the same definition.

See [state and imports](guides/state-and-lifecycle.md),
[Terraform best practices](guides/terraform-best-practices.md), and
[sharing and read scaling](guides/sharing-and-read-scaling.md).

## Compatibility and support

The provider supports Terraform 1.5 or later. Ephemeral resources require
Terraform 1.10 or later, and write-only arguments require Terraform 1.11 or
later. Release packages support Linux with glibc 2.34 or newer (for example,
RHEL 9, Amazon Linux 2023, Debian 12, and Ubuntu 22.04) and macOS 13 or newer,
on amd64 and arm64. Windows is not a supported release target.

The provider works with organizations in every MotherDuck region, on AWS and
on Azure. The default `api_base_url`, `https://api.motherduck.com`, routes each
request to the region of the token's organization, so no region setting is
needed. Service features still depend on your MotherDuck account, permissions,
and region. See the [tested CLI matrix](guides/ci-and-release.md) and
[release notes](https://github.com/motherduckdb/terraform-provider-motherduck/releases).
Start with [troubleshooting](guides/troubleshooting.md) when a plan or apply
fails. For provider issues, include a minimal configuration and redacted diagnostics in
a [GitHub issue](https://github.com/motherduckdb/terraform-provider-motherduck/issues).

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `admin_token` (String, Sensitive) MotherDuck organization admin token for REST/control-plane operations. Defaults to `MOTHERDUCK_ADMIN_TOKEN` when unset or empty.
- `api_base_url` (String) MotherDuck REST API base URL. Must be an absolute HTTPS URL with a host, or HTTP for a loopback host, without credentials, a query string, or a fragment. Can also be set with the `MOTHERDUCK_API_BASE_URL` environment variable, which applies when this argument is unset or empty. Defaults to `https://api.motherduck.com`.
- `attach_mode` (String) Optional MotherDuck attach mode. Supported values are `workspace` and `single`. Use `single` with `database` to attach that existing database without attaching other workspace databases. DuckDB/MotherDuck system catalogs such as `memory` and `md_information_schema` can still be present. When omitted, the provider uses `single` if `database` is set and `workspace` otherwise.
- `custom_user_agent` (String) Optional custom user agent suffix sent on both the DuckDB/MotherDuck SQL connection and MotherDuck REST API requests. Must not contain control characters such as newlines.
- `database` (String) Optional MotherDuck database to attach during provider SQL initialization.
- `request_timeout_seconds` (Number) Optional timeout, in seconds, for MotherDuck REST API requests. Defaults to 30 seconds.
- `token` (String, Sensitive) MotherDuck token for SQL/data-plane operations. Defaults to `MOTHERDUCK_TOKEN` when unset or empty.
