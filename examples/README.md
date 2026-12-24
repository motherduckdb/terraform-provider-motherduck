# Choose an example

Copy a **root module** to run Terraform. Include its SQL templates and
variable files. [Reference snippets](#look-up-a-block) show individual
features and usually omit the provider requirement.

## First run

| Goal | Directory | What to expect |
| --- | --- | --- |
| Test without credentials | [Mock plans](existing-database/README.md#try-it-without-credentials) | Terraform 1.7+ checks the table destination and rejects the wrong writer |
| Check a token | [Identity check](identity-check/README.md) | A plan reads the account and version without creating objects |
| Create one database | [Provider quickstart](../README.md#create-one-database) | One database and an output with its name |
| Add a table to an existing database | [Existing database](existing-database/README.md#plan-against-your-database) | Terraform manages only the new table |
| Query sample data | [Orders warehouse](warehouses/simple/README.md) | Five resources, then two completed orders totaling `125.00` after loading the sample |

For live SQL operations use Terraform 1.5+ and inject `MOTHERDUCK_TOKEN`
for the intended account. REST operations use `MOTHERDUCK_ADMIN_TOKEN`.
[Check the account and state](../docs/guides/automation.md) before applying.

## Choose a workload

| Goal | Start here | Credentials | Result and next step |
| --- | --- | --- | --- |
| Register an external Iceberg catalog | [Secret lookup and catalog registration](data-sources/motherduck_secret/data-source.tf) | SQL writer with an existing MotherDuck-managed secret | Fail planning if the separately owned secret is absent, then register the catalog |
| Separate dev and prod | [Warehouse bootstrap](warehouses/bootstrap/README.md) and [layered warehouse](warehouses/layered/README.md) | Admin for identities, matching writer for data | Separate owners/states, then ingestion and modeling |
| Run dlt and dbt over provisioned infrastructure | [Cookbook pipeline](cookbook-pipeline/README.md) | Existing SQL writer | Repeatable ingest and tested runtime-owned models |
| Serve tenant usage analytics | [Customer-facing analytics](customer-facing-analytics/README.md) and [backend](customer-facing-analytics/backend/README.md) | Writer plus admin, reader tokens only in backend | Tenant-isolated data and authenticated queries |
| Give BI tools and AI agents separate read-only access | [BI and agent readers](bi-and-agent-readers/README.md) | Writer plus admin, reader tokens only in each tool | One share, with an account, compute pool, and usage line per consumer |
| Keep data files in your own bucket | [Data lake](data-lake/README.md) | SQL writer and a prefix-scoped AWS access key | DuckLake database with credentials kept out of state |
| Compose reusable tenant infrastructure | [Writer bootstrap](blueprints/writer-bootstrap/README.md), then [read hypertenancy](blueprints/read-hypertenancy/README.md) | Admin bootstrap, writer plus admin for tenants | Explicit writer identity and reader attachment |
| Move off the legacy tenant module | [Hypertenancy](blueprints/hypertenancy/README.md) | Writer plus admin | Switch steps to read hypertenancy, with no resource replacement |
| Manage team access | [Access control](access-control/README.md) | SQL role administrator and share owner | Roles, memberships and share grants |
| Audit access outside state | [Share audit](share-access-audit/README.md) and [role audit](role-access-audit/README.md) | SQL account able to inspect the objects | Read-only differences against explicit policy |
| Use Pulumi Python | [Pulumi](pulumi/python/README.md) | Existing SQL writer | Database, schema and table through the pinned bridge |

## Look up a block

To validate a snippet without credentials, start at the repository root.
Use [versions.tf](warehouses/simple/versions.tf) to tell Terraform where to
find `motherduckdb/motherduck`. Otherwise it can look for `hashicorp/motherduck`.

```shell
scratch="$(mktemp -d)"
cp examples/warehouses/simple/versions.tf examples/resources/motherduck_table/resource.tf "$scratch/"
terraform -chdir="$scratch" init -backend=false -input=false
terraform -chdir="$scratch" validate
```

Stop after validation. This table snippet also declares a database and a
schema. For an existing project, reuse its provider configuration and copy
only the blocks you need. Check the [locked schema](../docs/guides/automation.md)
before using an argument from `main`.

- [Resources](resources) create or adopt objects. [Guide grants](resources/motherduck_guide_grant/resource.tf) show how to share a Guide with one role.
- [Data sources](data-sources) look up existing objects. [Guide grantees](data-sources/motherduck_guide_grantees/data-source.tf) check for organization-wide access.
- [Ephemeral resources](ephemeral-resources) issue temporary credentials without persisting the result in state. Use Terraform 1.10+.
- [Write-only secret arguments](resources/motherduck_secret/write_only/main.tf) require Terraform 1.11+.

## Run and retire a deployment

Install the provider with `terraform init` from the Terraform Registry. A
filesystem mirror is optional for offline installation. Copy every file in a
runnable root, including SQL templates. For modules, pin the Git source to a
reviewed release tag such as `v0.4.10` and pass providers from your root. The module source ref
and the provider version constraint are independent.

Check [authentication](../docs/guides/authentication.md) before applying. A
service-account resource does not switch the provider's SQL identity. Keep
bootstrap state protected and transfer credentials through a secret manager.
Do not give runtime applications access to the full Terraform state.

Use unique disposable names for learning. Review the saved plan before apply.
Run a second plan with the same variables and expect no changes. Remove data and consumers before their
owner account. A production offboarding decision is not the same as removing a
tenant key from configuration.

The [MotherDuck cookbook](https://motherduck.com/docs/cookbook/) owns the runtime
recipes linked from these examples. Do not let Terraform and a cookbook job
both manage the same table or share. Native storage remains the default here.
