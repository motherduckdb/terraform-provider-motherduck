---
page_title: "Troubleshooting"
subcategory: "Operations"
description: |-
  Common provider diagnostics, what causes them, and how to resolve each one.
---

# Troubleshooting

Start with the command that failed. Keep tokens, share URLs, state, and
saved plans out of logs and issue reports.

| Symptom | First check |
| --- | --- |
| `terraform init` cannot install the provider | Check the [platform and version](../index.md#compatibility-and-support) or [mirror configuration](github-installation.md) |
| The connection fails or uses the wrong account | Check [credentials and connectivity](#credentials-and-connectivity) |
| A dependency is missing during apply | Check [resource ordering](#ordering-between-resources) |
| Terraform proposes recreating an existing object | Check the account, backend, and [import ID](state-and-lifecycle.md#imports) |
| A table will be replaced | Stop and review [destructive changes](state-and-lifecycle.md#destruction-and-drift) |

## Credentials and connectivity

| Diagnostic | Cause | Resolution |
| --- | --- | --- |
| `MotherDuck token required`, or the plan warning `MotherDuck token not configured` | A SQL resource or data source ran without a SQL token. | Set the provider `token` argument or `MOTHERDUCK_TOKEN`. An empty argument falls back to the environment variable. |
| `MotherDuck admin token required`, or the plan warning `MotherDuck admin token not configured` | A service account, access token, or Duckling configuration ran without an organization admin token. | Set the provider `admin_token` argument or `MOTHERDUCK_ADMIN_TOKEN`. The SQL token does not authorize REST administration. |
| `MotherDuck rejected the SQL token` | The token is expired, revoked, or copied incorrectly. | Create a new token for the same account and supply it through the secret manager. |
| `Your MotherDuck extension is too new` | The target service cannot use this extension version yet. | Check for an extension override. Use the supported production extension or retry after the regional rollout. |
| `Your MotherDuck extension is old and no longer supported` | The service no longer accepts the loaded extension. | Refresh any preinstalled extension for the embedded DuckDB version and start a new Terraform process. |
| `Your MotherDuck extension is running on DuckDB` with an unsupported version | The service rejects the embedded DuckDB version. | Choose a [provider release](https://github.com/motherduckdb/terraform-provider-motherduck/releases) with a supported DuckDB version. Changing the standalone DuckDB CLI has no effect on the provider. |
| `Could not connect to MotherDuck` with the note that it is not a token problem | The machine cannot reach MotherDuck because of a network, proxy, DNS, or TLS failure. | Read the gRPC message at the end of the error. It names the step that failed. Replacing the token does not help. |
| `MotherDuck SQL statement did not finish within 30m0s and was canceled` | A SQL statement received no response from MotherDuck. The provider stops a statement after 30 minutes when the resource has no `timeouts` block. | Check connectivity and the MotherDuck status page, then run the operation again. For a long-running database or snapshot operation, raise the value in its `timeouts` block. |
| `lacks platform authorization` on a role or role grant | The SQL identity cannot manage roles. | Use a SQL token for a user or service account whose role allows role management. The admin token does not authorize SQL role management. |
| `Unknown MotherDuck token`, or another `Unknown MotherDuck ...` provider error | A provider argument depends on a value that is not known until apply. | Supply provider arguments from variables or the environment. Create identities in one Terraform root and use their tokens in another, as described in [authentication](authentication.md). |

## Ordering between resources

Terraform orders resources only through references. A literal name that happens
to match another resource does not create a dependency.

| Diagnostic | Cause | Resolution |
| --- | --- | --- |
| `Unable to attach MotherDuck database` for a database that the same configuration creates | The dependent resource names the database with a literal string, so Terraform did not create the database first. | Reference the resource, for example `database = motherduck_database.analytics.name`. |
| `Unable to create MotherDuck table` or `Unable to create MotherDuck view` with a note that the schema does not exist | The schema is created in the same configuration but is named with a literal string. | Reference the resource, for example `schema = motherduck_schema.marts.name`. |
| `MotherDuck share not found` on a share secure view | The share does not exist yet, or the SQL identity does not own it. | Reference `motherduck_share.<name>.name`, and run the configuration as the share owner. |
| `Unable to drop MotherDuck database` mentioning `database shares linked to it` | A share still points at the database. The provider does not drop shares with a database. | Set the share `source_database` to `motherduck_database.<name>.name` so that Terraform destroys the share first, or drop the share manually. |
| A table cannot be dropped or replaced because a trigger depends on it | The statement of a trigger uses the table, and MotherDuck does not drop a table that a trigger still needs. | Reference the table in the `motherduck_trigger` statement and list it in the `replace_triggered_by` of the trigger. Drop a trigger defined outside Terraform before applying. See [trigger replacement](../resources/trigger.md#changes-and-replacement). |
| `Unable to drop MotherDuck schema` because the schema still contains objects | The schema holds objects that this configuration does not destroy first. | Remove those objects, or set `cascade_on_delete = true`, apply that change, and then destroy the schema. |

## Objects that already exist or no longer exist

| Diagnostic | Cause | Resolution |
| --- | --- | --- |
| A create fails with `already exists` and a suggested import ID | The object exists in MotherDuck but is not in Terraform state. | Import it with the ID from the message, in an `import` block or with `terraform import`, or choose a different name. See [state and imports](state-and-lifecycle.md). |
| `Unable to list MotherDuck access tokens` with a missing array or invalid ID | MotherDuck returned an incomplete token listing. | Retry refresh after the API returns a complete listing. Terraform preserves the token in state on this error. |
| `MotherDuck snapshot identity changed` | A snapshot name now refers to a different recovery point. | Check both IDs in `MD_INFORMATION_SCHEMA.DATABASE_SNAPSHOTS`. Import the new snapshot separately if needed. |
| `Unable to resolve MotherDuck snapshot` | Terraform has a database and name but cannot recover the snapshot ID. | Retry when catalog reads recover. Verify the name was cleared before removing anything from state. |
| `Unable to read MotherDuck table columns` or `Unable to read MotherDuck view definition` | The catalog listed the object but returned incomplete metadata or a read error. | Check the database, schema, owner and SQL identity. Refresh before retrying. |
| Warning `MotherDuck access token not found` | The token was deleted or expired outside Terraform and was removed from state. | Apply to create a replacement token with a new secret, and update the systems that use it. When the token still exists, import it again instead of applying. |
| `MotherDuck user is not a service account` | The username in state belongs to a human user. The provider manages only service accounts because deleting a user deletes the data it owns. | Remove the resource from state with `terraform state rm` and manage the user outside Terraform. |
| `Unable to confirm MotherDuck service account` | The user exists but the organization listing skipped it while other users changed. | Run the operation again. Terraform kept the resource in state. |
| Warning `MotherDuck snapshot outlived its database` | The database was dropped while its named snapshot is still retained and billed. | Destroy the snapshot resource to release the snapshot name. |

## Plans that replace or refuse to change a resource

| Diagnostic | Cause | Resolution |
| --- | --- | --- |
| `MotherDuck table changed since planning` | The live schema would require an operation outside the saved plan. | Run a new plan. Check for columns and constraints added by other tools before approving any removal. |
| `Invalid MotherDuck table column name` | A column list contains a null entry or two keys name the same column. | Remove null entries. Use names distinct under DuckDB's ASCII case rules. |
| A table plan shows `must be replaced` | The type of an existing column, the primary key, or the order of existing columns changed. Replacing the table removes its rows. Adding or dropping a column does not replace the table. | Migrate the data with a reviewed SQL migration, or move schema ownership to the modeling tool. See the [table resource](../resources/table.md). |
| `Unable to update MotherDuck table` naming a `SET NOT NULL` statement | The column already holds a `NULL`, or a DuckLake table has no statistics for the column yet. | Backfill the column, refresh, and review the remaining changes before applying again. |
| `Unable to compare MotherDuck table column types` | The provider could not resolve a column type during planning, so it refused to plan a replacement. | Resolve unknown column names and existing types first. Check connectivity. Qualify a user-defined type with its database and schema, such as `analytics.main.mood`, or write out its definition. |
| `Service account description cannot change` | MotherDuck sets the description only when it creates the account. Replacing the account would delete its data. | Restore the previous description, or follow the steps in the message to record a new description without changing the account. |
| `Unsupported MotherDuck database name spelling` | The new name differs from the existing one only in the case of a non-ASCII letter, which MotherDuck cannot attach. | Keep the existing spelling. |
| `Role updates are not supported`, `Service account updates are not supported`, or a similar update error | An argument that cannot change in place changed without a planned replacement. | Replace the resource, for example with `terraform apply -replace=<address>`, after confirming that losing the object is acceptable. |

## Features that depend on the account

| Diagnostic | Cause | Resolution |
| --- | --- | --- |
| `MotherDuck SQL function unavailable` or `MotherDuck SQL command unavailable` | The account, plan, or region does not offer the feature that the resource or data source needs. | Confirm the feature is enabled for the organization. See [resource scope](resource-scope.md) for preview and experimental surfaces. |
| `Invalid MotherDuck Flight run arguments`, `Invalid MotherDuck Flight run wait status`, `Invalid MotherDuck Flight run poll interval` or `Invalid MotherDuck Flight run timeout` | A run option was unresolved or invalid. | Use `succeeded` for the wait status and positive whole seconds for both intervals. Remove null values from `config`. |
| `Unable to update MotherDuck Flight run` | The Flight UUID or configuration changed during an in-place update. | Review a new plan. A replacement executes the Flight again. |
| `Unable to cancel MotherDuck Flight run` | MotherDuck did not confirm cancellation or an already finished run. | Verify the run number, Flight owner and current status before retrying destroy. |
| `Invalid MotherDuck Flight source code`, `Invalid MotherDuck Flight requirements`, `Invalid MotherDuck Flight config`, `Invalid MotherDuck Flight maximum runtime` or `Invalid MotherDuck Flight instance type` | A value may have become known only at apply time. | Review the [Flight limits and reserved configuration keys](../resources/flight.md#plan-limits) and correct the input. |
| `Invalid MotherDuck Flight GitHub folder` or `Invalid MotherDuck Flight name` | The name is blank or the folder is malformed. | Supply a name and a relative folder such as `acme/pipelines@main:flights/daily`. Omit the colon for the repository root. |
| `Unable to sync MotherDuck Flight from GitHub` | MotherDuck could not read or deploy the folder. | Check the [installation](../data-sources/github_installations.md), ref, required files, Flight owner and [sync options](../resources/flight_from_github.md). After a timeout, check for an existing Flight before retrying a create. |
| `Invalid MotherDuck Flight GitHub link` | `link = true` is set with a commit SHA or another ref that never moves. | Use a branch or tag in `github`, or remove `link` to keep the Flight on one commit. |
| `MotherDuck Flight GitHub link is paused` | Someone paused the link outside Terraform. The Flight can hold edits that a sync would replace. | Review the current version, then run `CALL MD_RESUME_FLIGHT_GITHUB_LINK(flight_id := '<flight_id>')`, or set `link = false`. |
| A Flight update fails mentioning that the Flight `is linked to` a repository | The Flight was linked to GitHub outside this configuration, and MotherDuck refuses direct changes to what the link syncs. | Change it in GitHub, or unlink it with `CALL MD_UNLINK_FLIGHT_FROM_GITHUB(flight_id := '<flight_id>')`. To manage the link, set [`link = true`](../resources/flight_from_github.md#link-to-a-branch-or-tag). |
| A sync fails mentioning that a sync of the link `is already running` | MotherDuck is syncing the linked Flight after a push. | Apply again after the sync finishes. |
| `Unable to link MotherDuck Flight to GitHub` or `Unable to read MotherDuck Flight GitHub link` | The link changed during the update or could not be read. | Check `link_state` and confirm that only one workflow manages the Flight, then review a new plan. |
| `Invalid MotherDuck Flight log filter` | `filter` is empty, or a forward read is combined with `offset` or `order = "desc"`. | Supply nonempty strings and continue a read with `after_line_number`. |
| `Unable to read MotherDuck Flight version` | The deployed version could not be read, or the client lacks its GitHub origin column. | Confirm the owner and current version. Use a current MotherDuck extension for GitHub Flights. An unreadable version does not mean the Flight was deleted. |
| `MotherDuck query history access required` or `Invalid MotherDuck Flight usage window` | The SQL identity cannot read usage or the end time is at or before the start time. | Use a Business plan principal with query history access. Set `end_time` later than `start_time` after converting both to UTC. |
| `Unable to set MotherDuck Duckling config` with a note about plan limits | The requested instance size or flock size exceeds the limits of the organization plan. | Choose a smaller size, or ask MotherDuck to raise the limits. The message lists the default limits for each plan. |
| A role grant fails mentioning `role assignment source of truth` | The organization manages user roles through its identity provider. MotherDuck accepts role grants only for service accounts and roles. | Manage that user in the identity provider. |
| `Caller is not authorized to share this Guide` | Adding a grant requires Guide sharing permission. | Use a read-write SQL token for a Builder who owns the Guide or an organization admin. The owner can still remove grants. |
| `MotherDuck Guide role access unavailable` | The session does not accept an inline role audience. | Omit `role_names` and use a [Guide grant](../resources/guide_grant.md) per role. Set `access = "user"` to keep organization-wide access off. |
| `MotherDuck grantee names are hidden` | The current SQL token can see a grant type but cannot identify its recipient. Terraform keeps the grant in state. | Refresh with a read-write SQL token for the Dive, Flight, or Guide owner or an organization admin. |
| `MotherDuck did not store the access token description` | The MotherDuck region does not support token descriptions yet. | Remove `description` from the configuration, or retry after the region is updated. |

## Dive embed sessions and short-lived tokens

| Diagnostic | Cause | Resolution |
| --- | --- | --- |
| `Invalid MotherDuck token context` | A `context` key or value violates a MotherDuck rule. MotherDuck lowercases keys, so `Tenant` and `tenant` are the same key. | Use keys of letters, digits, `_`, and `.`, each in one spelling, with at most 64 keys and 4096 bytes in total. A `name` value must be 1 to 64 characters of letters, digits, `.`, `_`, and `-`, starting with a letter or digit. |
| `Conflicting MotherDuck Dive embed session arguments` | More than one of `session_name`, `session_hint`, and the `name` key of `context` sets the session name. MotherDuck would use only one of them. | Set the session name in one place. Prefer the `name` key of `context` when the session also carries a context. |
| `Unable to create MotherDuck short-lived token` with a 403 error | The provider `admin_token` is a read scaling token, which cannot mint tokens. | Use a read-write access token for `admin_token`. |

## Collect diagnostics

1. Run the failing command with `TF_LOG=DEBUG` and save the output to a file.
   The provider logs each SQL boot query with the token redacted and the method,
   path, status code, and duration of each REST request.
2. Reduce the configuration to the smallest one that reproduces the failure.
3. Remove tokens, share URLs, account names, and state contents before sharing
   the log. Debug logs from Terraform itself can include configuration values.
4. Open a [GitHub issue](https://github.com/motherduckdb/terraform-provider-motherduck/issues)
   with the provider version, the Terraform or OpenTofu version, the reduced
   configuration, and the redacted diagnostics.
