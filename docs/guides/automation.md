---
page_title: "Plan changes with agents and CI"
subcategory: "Operations"
description: |-
  Look up the installed provider schema, choose the right identity, and review Terraform changes without disclosing credentials.
---

# Plan changes with agents and CI

Start in the root module that owns the change. Identify its backend, workspace,
provider alias, and expected SQL account. A workspace selects Terraform state.
The SQL token selects the account that will own a new database.

Without MotherDuck credentials, you can still validate HCL, inspect the
installed schema, and [test a table plan with a mock provider](existing-database.md).

For a new project, start with a [complete example](examples.md). Individual
reference snippets usually omit `required_providers`. Declare
`source = "motherduckdb/motherduck"` in every module that uses the provider,
including child modules. Otherwise Terraform can look for `hashicorp/motherduck`.

## 1. Choose the narrowest operation

| Intent | Terraform block | Example |
| --- | --- | --- |
| Check who is connected | `data "motherduck_current_user"` | [Read-only identity check](https://github.com/motherduckdb/terraform-provider-motherduck/tree/v0.4.10/examples/identity-check) |
| Look up a required database | `data "motherduck_database"` | [Fail if it is missing](../data-sources/database.md) |
| Find zero or more databases | `data "motherduck_databases"` | [Filter the catalog](../data-sources/databases.md) |
| Add a table without adopting the database | `data "motherduck_database"` and `resource "motherduck_table"` | [Test with a mock writer](existing-database.md) |
| Create a database | `resource "motherduck_database"` | [Start with an unused name](../index.md#create-a-database) |
| Adopt a database | Matching resource and `import` block | [Review the import plan](state-and-lifecycle.md#imports) |
| Grant a role access to a Guide | `resource "motherduck_guide_grant"` | [One principal per grant](../resources/guide_grant.md) |
| Issue a temporary read credential | `ephemeral "motherduck_short_lived_token"` | [Use in an ephemeral context](../ephemeral-resources/short_lived_token.md) |

Use the [Markdown index](https://raw.githubusercontent.com/motherduckdb/terraform-provider-motherduck/main/llms.txt)
for direct links to every resource, data source, and guide on the default branch.
Check the installed version before using a feature from a newer release.

## 2. Validate without MotherDuck credentials

Use Terraform 1.5+ and `jq`. In a clean checkout with a committed
`.terraform.lock.hcl`, check the selected version without upgrading it.
For a new project, omit `-lockfile=readonly` on the first init, then review
and commit the lock file.

```shell
terraform fmt -check
terraform init -backend=false -input=false -lockfile=readonly
terraform validate
terraform version -json | jq -er '.provider_selections["registry.terraform.io/motherduckdb/motherduck"]'
```

## 3. Inspect the installed schema

For a local root with no backend block, set `schema_dir=.` and skip to
the schema query. For a remote backend, `terraform providers schema` can
require backend initialization even after validation succeeds. To inspect
the locked provider without accessing state, run this from the project root.

```shell
locked_version="$(terraform version -json | jq -er '.provider_selections["registry.terraform.io/motherduckdb/motherduck"]')"
schema_dir="$(mktemp -d)"
cp .terraform.lock.hcl "$schema_dir/"
cat > "$schema_dir/main.tf" <<HCL
terraform {
  required_providers {
    motherduck = {
      source  = "motherduckdb/motherduck"
      version = "= $locked_version"
    }
  }
}
HCL
terraform -chdir="$schema_dir" init -backend=false -input=false
```

The temporary root pins the selected version and reuses the lock file's
checksums. Terraform can remove unrelated providers from the temporary
copy. Leave that copy in the temporary directory.

Query one block at a time. This example returns the table arguments, types
and flags. It fails if the installed version lacks that resource.

```shell
terraform -chdir="$schema_dir" providers schema -json | jq -e '
  .provider_schemas["registry.terraform.io/motherduckdb/motherduck"]
  | .resource_schemas.motherduck_table.block.attributes
  // error("Block missing from installed provider schema")
  | map_values(del(.description, .description_kind))'
```

| To inspect | Use this path after the provider address |
| --- | --- |
| Provider settings | `.provider.block.attributes` |
| Required database lookup | `.data_source_schemas.motherduck_database.block.attributes` |
| Nested Iceberg settings | `.resource_schemas.motherduck_database.block.attributes.iceberg.nested_type.attributes` |
| Temporary token (Terraform 1.10+) | `.ephemeral_resource_schemas.motherduck_short_lived_token.block.attributes` |

Set `required` arguments. Omit computed-only attributes such as a table's
`id`. An attribute with both `optional` and `computed` can be set or left
to the provider. For example, `columns` is a required map of column names
to type strings and `column_order` is an optional list.

Use references such as `motherduck_database.warehouse.name` for dependencies.
Keep the provider's `database` unset when creating that database. For a
[view](../resources/view.md), supply the query body without a trailing
semicolon. Add `depends_on` for tables referenced only inside SQL files.
Run `terraform fmt -check` and `terraform validate` again after editing.

## 4. Plan with the intended identity

In the original root, initialize the intended backend and confirm the
workspace. Inject only the [credentials](authentication.md) this root needs.
A plan can read the live catalog or open ephemeral resources even with
`-refresh=false`. Run it in a protected environment.

```shell
terraform init -input=false -lockfile=readonly
terraform workspace show
```

After confirming the target, save a private plan.

```shell
umask 077
terraform plan -input=false -out=review.tfplan
```

After a successful plan, summarize managed changes. Include imports and
address moves even when the remote object needs no update.

```shell
terraform show -json review.tfplan | jq -e '
  [.resource_changes[]?
   | select(.mode == "managed")
   | select(.change.actions != ["no-op"] or .change.importing or .previous_address)
   | {address, actions: .change.actions,
      importing: (.change.importing != null), moved: (.previous_address != null)}]'
```

The unfiltered JSON can contain secrets. Keep it out of logs and prompts.
Even addresses may contain customer names. The summary omits values, output
changes, and drift details. An empty array alone cannot establish that the
plan is empty. Review the full plan privately.

| Plan shows | Review before applying |
| --- | --- |
| Both `delete` and `create` | Replacement can drop data, revoke credentials, or change ownership |
| An in-place table update | A removed or renamed key in [`columns`](../resources/table.md) can erase the old column's values |
| `importing` or `moved` is true | Verify the object and destination address. Keep one owning state per object |
| A grant recreation | Check the account, object ID, and existing audience before restoring access |
| A create for an existing object | Check the backend and owner, then [import](state-and-lifecycle.md#imports) if this root should own it |

## 5. Verify the result

Apply the reviewed plan only after approval, with the same credentials.
A saved plan does not pin environment tokens. Keep it private and discard
it after use. Run `terraform plan -input=false -detailed-exitcode` with
the same variables. Exit code `0` means no changes, `1` means an error,
and `2` means changes remain. Handle all three codes explicitly in CI.

Check the workload separately. Query a known row as the expected reader,
verify that a disallowed reader cannot see it, and check freshness against
the pipeline's last successful load. Report the identity, actions, and checks
without including tokens, raw state, or share URLs.
