---
page_title: "Plan changes with agents and CI"
subcategory: "Operations"
description: |-
  Look up the installed provider schema, choose the right identity, and review Terraform changes without disclosing credentials.
---

# Plan changes with agents and CI

Start with the Terraform directory that owns the objects. Identify its backend,
workspace, provider alias, and expected MotherDuck account before generating HCL.
A workspace selects Terraform state. The SQL token selects the database owner.

## 1. Choose the narrowest operation

| Intent | Terraform block | Example |
| --- | --- | --- |
| Check who is connected | `data "motherduck_current_user"` | [Read-only identity check](https://github.com/motherduckdb/terraform-provider-motherduck/tree/v0.4.6/examples/identity-check) |
| Look up a required database | `data "motherduck_database"` | [Fail if it is missing](../data-sources/database.md) |
| Find zero or more databases | `data "motherduck_databases"` | [Filter the catalog](../data-sources/databases.md) |
| Manage a database | `resource "motherduck_database"` | [Create or import](../resources/database.md) |
| Grant a role access to a Guide | `resource "motherduck_guide_grant"` | [One principal per grant](../resources/guide_grant.md) |
| Issue a temporary read credential | `ephemeral "motherduck_short_lived_token"` | [Use in an ephemeral context](../ephemeral-resources/short_lived_token.md) |

Use the [Markdown index](https://raw.githubusercontent.com/motherduckdb/terraform-provider-motherduck/main/llms.txt)
for direct links to every resource, data source, and guide on the default branch.
Check the installed version before using a feature from a newer release.

## 2. Inspect the installed schema

In an existing project with a committed lock file, run the following in a
clean checkout. Omit `-lockfile=readonly` for the first initialization of a
new project, then review and commit the lock file.

```shell
terraform init -backend=false -lockfile=readonly
terraform providers schema -json | jq '
  .provider_schemas["registry.terraform.io/motherduckdb/motherduck"]
  | .resource_schemas.motherduck_table.block.attributes
  | to_entries[]
  | {name: .key, required: .value.required, computed: .value.computed,
     sensitive: .value.sensitive, write_only: .value.write_only}'
terraform fmt -check
terraform validate
```

This uses Terraform and `jq`. Change `resource_schemas` to
`data_source_schemas` for lookups. A schema describes accepted arguments.
The [resource lifecycle notes](state-and-lifecycle.md) explain replacement
and import behavior. Use references such as `motherduck_database.warehouse.name`
so Terraform orders dependent changes. Add `depends_on` for dependencies
hidden inside SQL templates.

## 3. Plan with the intended identity

Initialize the actual backend with `terraform init -lockfile=readonly`.
Confirm the workspace with `terraform workspace show`. Inject only the
[credentials](authentication.md) this root needs. A plan can contact
MotherDuck, read catalog metadata, or open ephemeral resources.

```shell
terraform plan -input=false -out=review.tfplan
```

After a successful plan, inspect the actions without printing raw values.

```shell
terraform show -json review.tfplan | jq -r '
  .resource_changes[]?
  | select(.mode == "managed" and .change.actions != ["no-op"])
  | [.address, (.change.actions | join(" + "))] | @tsv'
```

The unfiltered JSON can contain secrets. Keep it out of logs and prompts.
Even addresses may contain customer names. The summary omits values, output
changes, and drift details. Review the full plan in a protected environment.

| Plan shows | Review before applying |
| --- | --- |
| `delete + create` or `create + delete` | Replacement can drop data, revoke credentials, or change ownership |
| An in-place table update | A removed or renamed key in `columns` can erase the old column's values |
| A grant recreation | Check the account, object ID, and existing audience before restoring access |
| A create for an existing object | Check the backend and owner, then [import](state-and-lifecycle.md#imports) if this root should own it |

## 4. Verify the result

Apply the reviewed plan only after approval. Keep the saved plan private
and discard it after use. Run `terraform plan -detailed-exitcode` with
the same variables. Exit code `0` means no changes, `1` means an error,
and `2` means changes remain. Handle all three codes explicitly in CI.

Check the workload separately. Query a known row as the expected reader,
verify that a disallowed reader cannot see it, and check freshness against
the pipeline's last successful load. Report the identity, actions, and checks
without including tokens, raw state, or share URLs.
