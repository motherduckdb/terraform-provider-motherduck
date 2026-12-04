---
page_title: "Secure shared rows and columns"
subcategory: "Operations"
description: |-
  Filter rows, hide columns, and mask values on shares, and decide which workflow owns each access policy.
---

# Secure shared rows and columns

MotherDuck enforces row-level security, column-level security, and column
masking through secure views attached to a share. A secure view is a `SELECT` query
that consumers of the share receive in place of a table. It can filter rows,
omit columns, or replace values, and it can check the identity of the consumer
running the query. MotherDuck evaluates it on its servers, so a modified client
cannot bypass it.

Secure views require a Business or Enterprise plan, or an active free trial.
They work on native MotherDuck databases and MotherDuck-hosted DuckLake
databases. DuckLake databases with their own `DATA_PATH` and Iceberg databases
are not supported. See
[secure views](https://motherduck.com/docs/key-tasks/sharing-data/secure-views/)
for the complete SQL reference.

## How the controls fit together

| Control | Mechanism | Same for every consumer | Managed by this provider |
| --- | --- | --- | --- |
| Platform permissions | Preset roles `admin`, `builder`, and `explorer`, inherited by custom roles | Per role | `motherduck_role`, `motherduck_role_grant` |
| Who can read a share | Share grants and the share `access` mode | Per grantee | `motherduck_share`, `motherduck_share_grant` |
| Which tables a share exposes | `include_pattern`, also called table-level security | Yes | `motherduck_share.include_pattern` |
| Which rows and columns each consumer sees | Secure views | No, they can check the consumer's identity | `motherduck_share_secure_view` |
| Audit of the policies on a share | `SHOW SECURE VIEWS ON SHARE` | Not applicable | `motherduck_share_secure_views` data source |

Every data control lives on the share. MotherDuck has no `GRANT SELECT ON
TABLE` and no policy object attached to a table. Secure views also do not
restrict the owner of the source database. The writer identity, and anyone
holding its tokens, sees every row. Never answer consumer requests with writer
credentials.

A `motherduck_view` is an ordinary DuckDB view. It does not restrict access and
cannot stand in for a secure view.

## Decide where each policy lives

Give each object one owner:

| Object | Owner | Why |
| --- | --- | --- |
| Reader service accounts, tokens, custom roles, and role membership for service accounts | Terraform admin root | Identities change rarely and need review |
| Role membership for people | The identity provider, when it is the source of truth | MotherDuck refuses `motherduck_role_grant` for people in that case |
| Share, `include_pattern`, and grants | Terraform root that runs as the share owner | This is the publication boundary, so plans should show changes to it |
| Secure views | `motherduck_share_secure_view` in the same Terraform root and identity as the share | Only the share creator can change its secure views, and replacing the share drops them |
| Tables and schemas | Terraform or the data pipeline, as described in [resource scope](resource-scope.md) | Structure |
| Entitlement rows, such as which reader belongs to which tenant | Onboarding automation or the pipeline | These rows change with customers |
| Per-request authentication | The application backend | Terraform does not issue sessions |

Review a secure view change with the share and grant changes it depends on. A
row filter is part of the publication contract, and reviewers need both halves
to judge who can read what.

## Design policies to fail closed

Tables that match `include_pattern` and have no secure view are fully visible
to every consumer. A secure view stays visible even when the pattern excludes
its source table. Combine the two so that a missing policy hides a table
instead of exposing it:

```hcl
resource "motherduck_share" "usage" {
  name            = "usage_share"
  source_database = motherduck_database.usage.name
  access          = "restricted"
  visibility      = "hidden"
  update_mode     = "automatic"
  include_pattern = []

  lifecycle {
    prevent_destroy = true
  }
}
```

With `include_pattern = []`, consumers see the secure views and nothing else.
If a secure view is dropped, its table disappears for consumers. Add tables
that need no policy to the pattern by name. Macros, sequences, and types in the
default `main` schema remain visible through every filtered share, so keep
sensitive objects out of `main`.

Follow the same rule inside each policy:

- Filter by joining an entitlement table. A consumer without a matching row
  receives no rows.
- List columns explicitly instead of `SELECT *`. A new column then stays hidden
  until the policy includes it.
- Keep entitlement tables and policy macros in a schema the pattern excludes.
  Secure views can still read them, and consumers cannot. Dropping or breaking
  a macro makes the secure views that call it fail.
- Match people with `current_email()` because usernames are unique only within
  an organization. Service accounts have no email, so match them with
  `current_user`.
- Use `is_role_in_session('role_name')` to gate a column on role membership.
  MotherDuck has no `current_role` function.

## Example: one table for many tenants

Every tenant's rows live in `app.daily_usage`. Each tenant has its own reader
service account, as in the [customer-facing analytics guide](customer-facing-analytics.md).
One share serves all of them, and a secure view returns only the rows for each
reader's tenant. It also returns `contact_email` only to readers in the
`usage_pii_readers` role:

```hcl
resource "motherduck_share_secure_view" "daily_usage" {
  share    = motherduck_share.usage.name
  schema   = motherduck_table.daily_usage.schema
  name     = motherduck_table.daily_usage.name
  replaces = true
  query    = <<-SQL
    SELECT
      u.tenant_id,
      u.usage_date,
      u.event_count,
      CASE WHEN is_role_in_session('usage_pii_readers')
        THEN u.contact_email
      END AS contact_email
    FROM app.daily_usage AS u
    JOIN policy.tenant_readers AS r ON r.tenant_id = u.tenant_id
    WHERE r.reader_name = current_user
  SQL

  lifecycle {
    replace_triggered_by = [motherduck_share.usage.created_ts]
  }
}

resource "motherduck_share_grant" "reader" {
  for_each     = var.tenants
  share        = motherduck_share.usage.name
  username     = motherduck_service_account.reader[each.key].username
  grantee_type = "user"
  depends_on   = [motherduck_share_secure_view.daily_usage]
}
```

This is an excerpt. The share is the fail-closed share above, and the
[resource example](../resources/share_secure_view.md) defines the tables.
Readers follow the customer-facing analytics example.

Onboarding automation writes the entitlement as the writer:

```sql
INSERT INTO usage.policy.tenant_readers (reader_name, tenant_id)
VALUES ('svc_reader_acme', 'acme');
```

Both halves are required. A grant without an entitlement row returns no rows,
and a reader with an entitlement row but no grant cannot attach the share. To suspend a tenant,
revoke its grant with Terraform. To offboard it, also delete its entitlement
row and its data rows.

Each reader still attaches the share once with a read-write setup token and
queries through its own Duckling and read pool. Pooling the data does not pool
reader compute. See [choose a tenancy model](customer-facing-analytics.md#choose-a-tenancy-model)
before moving tenants out of dedicated databases.

## Filter by the context of a short-lived token

A short-lived token can carry a key/value context, and a secure view reads one
value with `session_context('key')`. This lets one reader identity serve many
viewers, each with its own filter:

- A Dive embed session takes the context in the `context` argument of
  [motherduck_dive_embed_session](../ephemeral-resources/dive_embed_session.md).
- [motherduck_short_lived_token](../ephemeral-resources/short_lived_token.md)
  mints a read scaling token with a context for the identity behind
  `admin_token`.
- An application backend mints both per viewer with the same REST API. Use
  Terraform for fixed contexts, such as smoke tests or one internal dashboard
  per tenant.

```sql
SELECT u.tenant_id, u.usage_date, u.event_count
FROM app.daily_usage AS u
WHERE current_user = 'svc_dive_embed'
  AND u.tenant_id = session_context('tenant')
```

Keep such a policy fail closed:

- `session_context` returns NULL for a key the context does not set, so a
  token without `tenant` receives no rows.
- A client can set its own connection context, for example with
  `session_context.tenant=acme` in its connection string. A token's value takes
  precedence only for the keys that the token sets. Set every key that a policy
  reads in the token context, and check the reader identity in the same policy
  as above, so that other consumers of the share cannot pick a tenant.
- The context is fixed when the token is minted, and the token expires after a
  day. A different filter needs a new token.
- The key `name` also sets the session name, which routes the token's requests
  to a read scaling replica. Use another key for the filter.

## Keep policies and the share together

Run the Terraform root that manages secure views with the share owner's
read-write token. Read-scaling tokens cannot alter shares, and only the share's
creator can change its secure views.

- Changing a secure view's `query` updates it in place with `ADD OR REPLACE`.
  Consumers move to the new policy without a gap.
- Replacing a share drops its secure views and changes its URL. Changing
  `name`, `source_database`, `access`, `visibility`, or `update_mode` replaces a
  share. `replace_triggered_by` on `created_ts` recreates the secure views in the
  same apply. Consider `prevent_destroy` on shares that carry policies.
- Make each grant depend on the secure views of its share, so a reader is never
  granted a share before its policies exist.
- Do not run `CREATE OR REPLACE SHARE` on a managed share. It drops every
  secure view the statement does not restate.
- Read [motherduck_share_secure_views](../data-sources/share_secure_views.md) in
  an audit root to find secure views that Terraform does not manage. A no-op
  plan only covers the secure views in state.

Secure view changes reach attached consumers within a minute or two, even on
`manual` shares. Changes to entitlement rows and macros follow the share's
publication cycle. On a `manual` share, run `UPDATE SHARE` after changing them.

Role changes take up to about a minute to reach `is_role_in_session()` and
`session_roles()`, in open sessions as well as new ones. Revoking a role that
unmasks a column does not hide that column instantly. Remove the entitlement row
as well when access must end at once.

## Coming from Snowflake or Databricks

The provider follows the same split as the Snowflake and Databricks providers:
policies are their own resources, applied to the objects they protect, with a
data source for audits. The difference is where MotherDuck attaches a policy.

| Concept | Snowflake | Databricks | MotherDuck |
| --- | --- | --- | --- |
| Row filter or column mask | Row access and masking policies attached to tables and views | Row filters, column masks, and ABAC policies on tables | Secure view on a share |
| Per-consumer filter on shared data | Secure view that compares `CURRENT_ACCOUNT()` with a mapping table | Dynamic view that compares `CURRENT_RECIPIENT()` with recipient properties | Secure view that compares `current_user` with an entitlement table |
| Terraform resource | `snowflake_row_access_policy`, `snowflake_masking_policy` | `databricks_policy_info` | `motherduck_share_secure_view` |

MotherDuck has no table-level policy. A secure view protects data only for
consumers of its share, and the owner of the source database always sees every
row.

## Verify as each consumer

Identity functions evaluate as the session that runs the query, so test with
each consumer's own credentials. The checks assume each reader attached the
share with `ATTACH 'md:_share/...' AS reporting`:

| Check | Expected result |
| --- | --- |
| Acme's reader queries `reporting.app.daily_usage` | Only rows where `tenant_id = 'acme'` |
| Globex's reader queries the same relation | Only Globex rows |
| A granted reader without an entitlement row queries it | No rows |
| A reader outside `usage_pii_readers` selects `contact_email` | `NULL` in every row |
| A consumer queries `policy.tenant_readers` | The table does not exist |
| The writer queries the source database | Every row. This is why the writer never serves consumers |

## Consumer constraints

- Consumers need DuckDB 1.5.5 or later for every query shape. Versions 1.4.0 to
  1.5.4 fail on `ORDER BY ... LIMIT`, `LIMIT ... OFFSET`, and `USING SAMPLE`.
  Check the DuckDB version that the application's client library embeds.
- Consumers cannot read `rowid` through a secure view.
- `CREATE DATABASE ... FROM` a share with secure views is refused. Use `COPY
  FROM DATABASE` instead. Copies contain only the rows and columns the consumer
  can see.
- DuckLake shares with secure views must use `update_mode = "automatic"`.
  Consumers of those shares cannot time travel or call DuckLake metadata
  functions.
- A share holds at most 1,000 secure views. Each view's SQL is limited to 256 KiB
  and the total to 4 MiB per share.
- A secure view body reads only the shared database. It cannot use table
  functions, `LIMIT`, `SAMPLE`, volatile functions such as `random()`, or
  session functions such as `current_setting()`.
- MotherDuck binds a secure view body with default settings and the `UTC` time
  zone, not with the consumer's session settings. A consumer's `SET TimeZone`,
  `SET default_collation`, or `SET integer_division` does not change which rows
  or values the policy hides.
- A function whose value is fixed for one query, such as `current_date` or
  `now()`, cannot be used inside a lambda in the body, for example
  `list_filter(dates, d -> d <= current_date)`. MotherDuck refuses the `CREATE`
  or `ALTER SHARE` statement. Use the function outside the lambda. Role
  checks such as `is_role_in_session()` are allowed.
- A body cannot use a conversion that reads the consumer's settings while the
  query runs. MotherDuck refuses the `CREATE` or `ALTER SHARE` statement, and
  stops serving a stored policy that does so, in these cases:
  - A cast out of a `VARIANT` value, such as `v::DATE`, `v::VARCHAR`, or
    `v LIKE '2025%'`, fails with `may not cast a VARIANT to`. Casts to `JSON`, or
    to types that hold only numbers, `BOOLEAN`, `UUID`, `BLOB`, or `VARIANT`,
    are allowed. To compare text, cast the value to `JSON` and read it with
    `->> '$'`.
  - Converting a `TIMESTAMPTZ` or `GEOMETRY` value to JSON, with a cast or with
    functions such as `to_json()` or `json_object()`, fails with `may not
    convert a TIMESTAMPTZ or a GEOMETRY to JSON`. Use
    `to_json(value::VARCHAR)` instead.
  - `json_serialize_sql()` and `json_serialize_plan()` are refused like the
    other session functions.

See [manage roles and share access](access-control.md) for role membership and
grant audits.
