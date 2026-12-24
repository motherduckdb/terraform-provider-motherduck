# Changelog

Each release has a versioned notes file under `release-notes/`, which is also the
body of the matching [GitHub release](https://github.com/motherduckdb/terraform-provider-motherduck/releases).
This index lists the headline change for every release.

## v0.4.11

Manage triggers with the new `motherduck_trigger` resource, which runs a SQL statement when rows in a table change. See [what changed and how to upgrade](release-notes/v0.4.11.md).

## v0.4.10

Shares that expose nothing report drift when their filter is reset, and changing `encrypted` between false and unset keeps the database. Snapshot changes run in the right database when a schema has the same name. See [what changed and how to upgrade](release-notes/v0.4.10.md).

## v0.4.9

Link a Flight to a GitHub branch or tag so that MotherDuck syncs it after each push, and search Flight run logs by text. Flights linked in the MotherDuck app no longer plan an update that MotherDuck refuses. See [what changed and how to upgrade](release-notes/v0.4.9.md).

## v0.4.8

Table updates stop before dropping columns added after planning. Snapshot renames use the recorded ID, and a case-only Flight UUID change keeps the existing run. See [what changed and how to upgrade](release-notes/v0.4.8.md).

## v0.4.7

Deploy a Flight from a GitHub folder, inspect the source of each version and track Flight hours by run. Flight refresh also keeps state when a catalog dependency is missing. See [what changed and how to upgrade](release-notes/v0.4.7.md).

## v0.4.6

Manage Guide grants, page through Flight runs on the server, and check a SQL identity before creating a warehouse. The provider embeds DuckDB 2.0.1 and finds secrets stored by either DuckDB generation. See [what changed and how to upgrade](release-notes/v0.4.6.md).

## v0.4.5

This release reports a revoked or expired access token as a rejected token instead of a network failure. Version constraints such as `~> 0.4.0` select it. See the [v0.4.5 release notes](release-notes/v0.4.5.md).

## v0.4.4

This release adds a `context` argument to `motherduck_dive_embed_session`, which secure view policies read with `session_context('key')`, and the `motherduck_short_lived_token` ephemeral resource. Version constraints such as `~> 0.4.0` select it. See the [v0.4.4 release notes](release-notes/v0.4.4.md).

## v0.4.3

This release updates the guides and examples to v0.4.2 and documents that `motherduck_agent_usage` requires provider version 0.4.2 or later, because MotherDuck now serves the updated agent usage schema. Version constraints such as `~> 0.4.0` select it. See the [v0.4.3 release notes](release-notes/v0.4.3.md).

## v0.4.2

This release supports MotherDuck organizations in the Azure regions, adds `start_time` and `end_time` to `motherduck_agent_usage` and reads its updated schema, and deprecates `run_finished_ts`. Version constraints such as `~> 0.4.0` select it. See the [v0.4.2 release notes](release-notes/v0.4.2.md).

## v0.4.1

This release adds the `motherduck_dive_grant` and `motherduck_flight_grant` resources, which manage who can open a Dive and who can run a Flight, the matching grantee data sources, and the `motherduck_agent_usage` data source for agent usage. Version constraints such as `~> 0.4.0` select it. See the [v0.4.1 release notes](release-notes/v0.4.1.md).

## v0.4.0

This release changes `motherduck_table` columns in place instead of replacing the table, adds write-only `motherduck_secret` arguments that keep secret values out of state, and cancels a SQL statement that MotherDuck does not answer within 30 minutes. Version constraints such as `~> 0.3.0` do not select it, so the constraint must change to `~> 0.4.0`. See the [v0.4.0 release notes](release-notes/v0.4.0.md).

## v0.3.12

This release keeps SQL operations working after the database named by the provider `database` argument is dropped during a run, and makes the `name` filter of the `motherduck_secrets` data source return only the secret that MotherDuck resolves the name to. Version constraints such as `~> 0.3.0` select it. See the [v0.3.12 release notes](release-notes/v0.3.12.md).

## v0.3.11

This release adds the `motherduck_compute_usage` data source for Duckling compute usage and rejects the `MOTHERDUCK_HOST` Flight configuration key, which MotherDuck now reserves. Version constraints such as `~> 0.3.0` select it. See the [v0.3.11 release notes](release-notes/v0.3.11.md).

## v0.3.10

This release updates a `motherduck_secret` in place when its name changes only in ASCII letter case, instead of replacing it, and reads the correct secret when two names differ only in the case of a non-ASCII letter. Version constraints such as `~> 0.3.0` select it. See the [v0.3.10 release notes](release-notes/v0.3.10.md).

## v0.3.9

This release adds the `motherduck_share_secure_view` resource and the `motherduck_share_secure_views` data source, which manage and audit row-level security, column-level security and column masking on shares, and fixes grant replacement, case-insensitive catalog lookups and several plan defects. Version constraints such as `~> 0.3.0` select it, and the [v0.3.9 release notes](release-notes/v0.3.9.md) describe each change and the upgrade review.

## v0.3.8

This release restricts `motherduck_service_account` to service accounts, corrects the handling of identifiers that differ only in letter case, adds data sources and attributes for the MotherDuck production surface, fixes several refresh and plan defects, and explains how to resolve common configuration errors. Version constraints such as `~> 0.3.0` select it. See the [v0.3.8 release notes](release-notes/v0.3.8.md).

## v0.3.7

This release builds the provider with Go 1.27.3 to fix the `crypto/x509` certificate trust vulnerability GO-2026-6809 and updates Go, workflow and example dependencies. Version constraints such as `~> 0.3.0` select it. See the [v0.3.7 release notes](release-notes/v0.3.7.md).

## v0.3.6

This release keeps access tokens in Terraform state when a successful REST response has an empty or null body instead of a token inventory. Version constraints such as `~> 0.3.0` select it. See the [v0.3.6 release notes](release-notes/v0.3.6.md).

## v0.3.5

This release explains refused role grants in organizations that manage user roles through SCIM, reports an unreachable MotherDuck as a network problem rather than a token problem, and detects letter case drift in table ENUM labels. Version constraints such as `~> 0.3.0` select it. See the [v0.3.5 release notes](release-notes/v0.3.5.md).

## v0.3.4

This release recovers a missing snapshot ID after the creating database was dropped, so that refresh and destroy can manage the retained snapshot name, and builds with Go 1.27.2. Version constraints such as `~> 0.3.0` select it. See the [v0.3.4 release notes](release-notes/v0.3.4.md).

## v0.3.3

This release adds the `motherduck_users` data source, which lists the users and service accounts of an organization. Version constraints such as `~> 0.3.0` select it. See the [v0.3.3 release notes](release-notes/v0.3.3.md).

## v0.3.2

This release adds `instance_type` to set the runner size of a Flight and embeds DuckDB 1.5.6. Version constraints such as `~> 0.3.0` select it. See the [v0.3.2 release notes](release-notes/v0.3.2.md).

## v0.3.1

This release adds the `motherduck_secret` data source for separately owned secrets and keeps snapshot state when a failed create or cleanup cannot resolve the snapshot ID. Version constraints such as `~> 0.3.0` select it. See the [v0.3.1 release notes](release-notes/v0.3.1.md).

## v0.3.0

This release registers Iceberg REST catalogs as databases, manages the MotherDuck features released through 2026-09-25, and installs on glibc 2.34 and macOS 13. It includes stricter plan-time validation and behavior changes, so constraints such as `~> 0.2.13` do not select it. See the [upgrade steps and v0.3.0 release notes](release-notes/v0.3.0.md).

## v0.2.13

This release version-pins the examples, makes their token rotation safer, and provides complete Terraform root modules. See the [v0.2.13 release notes](release-notes/v0.2.13.md).

## v0.2.12

This release keeps a newly created view in Terraform state when the catalog read that follows its creation returns no row or an error. See the [v0.2.12 release notes](release-notes/v0.2.12.md).

## v0.2.11

Follow complete examples from provisioning through reader setup, token rotation, runtime workloads and teardown. A Registry guide links the version-pinned projects. See the [v0.2.11 release notes](release-notes/v0.2.11.md).

## v0.2.10

Audit share audiences against an explicit allowlist and optionally fail Terraform plans when missing or unexpected grants persist. See the [v0.2.10 release notes](release-notes/v0.2.10.md).

## v0.2.9

Preserve snapshot state after a successful rename when catalog readback fails, so retries and cleanup keep the correct identity. See the [v0.2.9 release notes](release-notes/v0.2.9.md).

## v0.2.8

Expand live regression coverage for database recovery, account and token changes, and writer/reader isolation while preserving provider schemas and features. See the [v0.2.8 release notes](release-notes/v0.2.8.md).

## v0.2.7

Respect canceled SQL requests before starting an operation, and reduce allocation overhead when converting mixed-value catalog rows. See the [v0.2.7 release notes](release-notes/v0.2.7.md).

## v0.2.6

Keep newly created databases, roles, and role grants manageable when the following catalog read is empty or fails. See the [v0.2.6 release notes](release-notes/v0.2.6.md).

## v0.2.5

Recover cleanly when a Dive or Guide is deleted outside Terraform, and get consistent diagnostics when a Flight run times out. See the [v0.2.5 release notes](release-notes/v0.2.5.md).

## v0.2.4

Follow clearer architecture diagrams for provisioning, layered warehouses, tenant isolation, and Blueprints promotion, with explicit account ownership and compute boundaries. See the [v0.2.4 release notes](release-notes/v0.2.4.md).

## v0.2.3

Build an orders warehouse, separate environments, or serve customer analytics with practical guides, runnable examples, and concise architecture diagrams. See the [v0.2.3 release notes](release-notes/v0.2.3.md).

## v0.2.2

Release checksums now carry a detached GPG signature, which is the last artifact the Terraform Registry requires to ingest a release. See the [v0.2.2 release notes](release-notes/v0.2.2.md).

## v0.2.1

Adds repeatable plan/apply checks for unintended replacement and identity drift across the checked-in examples. See the [v0.2.1 release notes](release-notes/v0.2.1.md).

## v0.2.0

In-place database and Flight updates preserve dependent infrastructure and avoid unintended Flight re-execution. See the [v0.2.0 release notes](release-notes/v0.2.0.md).

## v0.1.1

Makes SQL sessions report the authenticated MotherDuck identity on their first query and across pooled reconnects. See the [v0.1.1 release notes](release-notes/v0.1.1.md).

## v0.1.0

Manage MotherDuck SQL infrastructure and REST administration from Terraform. See the [v0.1.0 release notes](release-notes/v0.1.0.md).
