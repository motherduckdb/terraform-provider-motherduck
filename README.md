# MotherDuck Terraform provider

Create a DuckDB warehouse on [MotherDuck](https://motherduck.com/docs/), give each
workload its own compute, and control who can read the data. Review changes in
a Terraform plan before they reach your warehouse.

[Registry](https://registry.terraform.io/providers/motherduckdb/motherduck/latest/docs) ·
[Examples](examples/README.md) · [Troubleshooting](docs/guides/troubleshooting.md) ·
[Agent guide](docs/guides/automation.md) · [Releases](https://github.com/motherduckdb/terraform-provider-motherduck/releases)

[![Terraform sets up writer and reader accounts. A pipeline loads the writer’s database. The reader attaches a restricted share and queries it on its own compute.](docs/assets/readme-architecture.png)](docs/guides/deployment-model.md)

## Start here

- **Try Terraform without a token.** [Run two mock plans](examples/existing-database/README.md#try-it-without-credentials) to check the target table and reject an unexpected SQL user.
- **Check a connection without creating anything.** Run the [identity check](examples/identity-check/README.md) to see the SQL account and MotherDuck version.
- **Create one database.** Follow the quickstart below. You only need a read-write SQL token.
- **Build a working warehouse.** [Load three orders and query daily revenue](docs/guides/getting-started.md). Expect two completed orders totaling `125.00`.

## Create one database

Use Terraform 1.5 or later. Inject a read-write token as `MOTHERDUCK_TOKEN`
through your [secret manager or environment](docs/guides/authentication.md).
Choose an account where `tf_quickstart_analytics` does not already exist.

Save [this configuration](examples/provider/provider.tf) as `main.tf` in an empty directory.

```hcl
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

Expect **1 to add, 0 to change, 0 to destroy**. Check the name and SQL
account before applying the saved plan.

```shell
terraform apply quickstart.tfplan
terraform output -raw database_name
terraform plan -detailed-exitcode
```

The output should be `tf_quickstart_analytics` and the second plan should
exit with code `0`. Keep `.terraform.lock.hcl` in version control. Keep
state, credentials, and saved plans out of Git.

To clean up, run `terraform plan -destroy -out=cleanup.tfplan`. Confirm that
only the disposable database will be destroyed, then run
`terraform apply cleanup.tfplan`. **This deletes every table and row in it.**

## Choose an architecture

| You need | Start with | What to check |
| --- | --- | --- |
| A new table in a database managed elsewhere | [Existing database](examples/existing-database/README.md) | The plan creates only the table |
| Raw data, transformations, and reporting tables | [Layered warehouse](docs/guides/warehouse-examples.md) | The pipeline refreshes rows after apply |
| Separate development and production | [Environments](docs/guides/environments.md) | Each environment has its own owner and state |
| Read-only BI tools and agents | [Reader accounts](docs/guides/bi-and-agent-readers.md) | Each tool queries the same share on its own compute |
| Customer dashboards | [Tenant isolation](docs/guides/customer-facing-analytics.md) | The backend selects the authenticated tenant's reader |
| Different rows or columns per reader | [Secure views](docs/guides/row-and-column-security.md) | Test the policy as each reader |
| Files in your bucket or an existing catalog | [DuckLake on S3](docs/guides/data-lake.md) or [Iceberg](docs/resources/database.md#iceberg-catalogs) | Choose which system owns the catalog |
| Roles and grants | [Access control](docs/guides/access-control.md) | Audit direct grants separately from role membership |
| Scheduled pipelines or dashboards | [Blueprints](docs/guides/blueprints-deployment.md) | Assign each definition to one deployment tool |

## Before using production data

**Choose the owner first.** `MOTHERDUCK_ADMIN_TOKEN` manages service accounts,
tokens, and Duckling settings. Creating a service account leaves the SQL
identity unchanged. [Bootstrap the writer](docs/guides/blueprint-writer-bootstrap.md),
then inject its SQL token into the root that creates the warehouse.

**Read the plan for data loss.** Dropping a column deletes its values even
when Terraform says “update in-place”. Changing a column type, primary key,
or the order of existing columns can replace the whole table. Review
[table changes](docs/resources/table.md) and [imports](docs/guides/state-and-lifecycle.md)
before applying.

**Protect state and saved plans.** Sensitive values can include access tokens
and share URLs. Use an encrypted backend with locking and restricted access.
[Ephemeral credentials](docs/ephemeral-resources/short_lived_token.md) require
Terraform 1.10+. [Write-only storage secrets](docs/resources/secret.md#keep-values-out-of-state)
require 1.11+.

## Reference and support

- [Provider configuration and resource map](docs/index.md) · [Documentation index for agents](llms.txt)
- [Resource scope](docs/guides/resource-scope.md) covers experimental Dives and Guides, [Guide grants](docs/resources/guide_grant.md), and deprecated Flight runs.
- [Tested Terraform and OpenTofu versions](docs/guides/ci-and-release.md) · [Signed offline installation](docs/guides/github-installation.md). Packages support Linux with glibc 2.34+ and macOS 13+ on amd64 and arm64.
- [Report an issue](https://github.com/motherduckdb/terraform-provider-motherduck/issues) with a minimal configuration and redacted diagnostics. [Report a vulnerability privately](SECURITY.md).

## Contribute

Read [AGENTS.md](AGENTS.md), [CONTRIBUTING.md](CONTRIBUTING.md), and the
[CI and release guide](docs/guides/ci-and-release.md). Edit `templates/` and
`examples/`, then run `make docs`. Run `make pre-push-check` before opening
a PR and `make release-check` for packaging changes.

[Apache 2.0 license](LICENSE)
