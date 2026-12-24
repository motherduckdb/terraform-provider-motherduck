---
page_title: "motherduck_flight_from_github Resource - motherduck"
subcategory: "Application definitions"
description: |-
  Manages one MotherDuck Flight from a GitHub folder. MotherDuck reads the folder on create and update. Refresh reads the deployed version without contacting GitHub. Set link to let MotherDuck sync the Flight when the folder changes.
---

# motherduck_flight_from_github (Resource)

Manages one MotherDuck Flight from a GitHub folder. MotherDuck reads the folder on create and update. Refresh reads the deployed version without contacting GitHub. Set `link` to let MotherDuck sync the Flight when the folder changes.

Use Terraform as the only deployment owner of this Flight. For Python supplied
directly in Terraform, use [motherduck_flight](flight.md). Never declare the
same Flight in both resources.

## Before you apply

1. Give the MotherDuck GitHub App access to the repository. Check the
   [organization's installations](../data-sources/github_installations.md).
   Use a read-write SQL token for the Flight owner.
2. Commit `main.py` and `flight.metadata.json` in the same folder. The metadata
   can be an empty JSON object. Include `requirements.txt` and `chart.mmd` if
   needed. Removing either file clears it on the next sync.
3. Review the code and pin a commit in `github`, or
   [link the Flight](#link-to-a-branch-or-tag) to a protected branch. Terraform plans show the
   folder and settings, without a diff of the remote files. Runs can use the
   owner's credentials. MotherDuck can publish a check on the source commit.

## Example Usage

```terraform
# The MotherDuck GitHub App needs access to this repository.
# Replace the example commit SHA with the revision you reviewed.
resource "motherduck_flight_from_github" "daily" {
  name   = "daily_orders"
  github = "acme/pipelines@0123456789abcdef0123456789abcdef01234567:flights/daily"
}

# Follow a protected branch. MotherDuck syncs the Flight after each push.
resource "motherduck_flight_from_github" "hourly" {
  name   = "hourly_orders"
  github = "acme/pipelines@main:flights/hourly"
  link   = true
}

output "daily_flight_commit" {
  value = motherduck_flight_from_github.daily.commit_sha
}
```

## Updates and drift

Change `github` to deploy a different revision in place. A branch or tag is
resolved at apply time. A push alone does not produce a Terraform change.
Change `sync_revision` to reread the same ref, for example from a CI run.
This value does not pin the commit. A rename or other update also reads the
folder. A sync can keep the current version if the folder is unchanged.

Refresh reads the Flight and its recorded source. A direct edit that creates a
version without a GitHub origin plans an in-place sync. Inspect the
[version history](../data-sources/flight_versions.md) before applying it.
Terraform stores the source location and version metadata. This resource does
not store the Python files or runtime configuration.

The following options control what MotherDuck copies when syncing. They default
to false. Turning an option off leaves the deployed values in place.

- `include_config` applies `config`, `secret_names`, `access_token_name`,
  `max_runtime_sec` and `instance_type` from the metadata. On update, omitted
  config and secret lists are cleared. Omitted token, runtime and size settings
  keep their existing values.
- `include_schedule` applies `schedule_cron`. On update, an empty string
  disables an active schedule. An omitted key leaves the schedule alone.
  Review [plan limits](flight.md#plan-limits) before enabling a schedule.

## Link to a branch or tag

By default a push does not change the Flight. Set `link = true` to let
MotherDuck sync it after each push that changes the folder. A link follows a
branch or a tag, so it does not accept a commit SHA. Anyone who can push to the
branch can then change code that runs with the owner's credentials. Protect the
branch before linking.

- A push deploys a version without a Terraform run. Refresh updates
  `current_version`, `commit_sha` and `link_state` and does not plan a change.
- While linked, MotherDuck refuses direct edits to the source. It also refuses
  edits to the settings when `include_config` is true and to the schedule when
  `include_schedule` is true. Change them in GitHub.
- A change to `name` or `sync_revision` syncs from the link. A change to
  `github` or the include options removes the link and creates a new one. If the
  new folder cannot be read, the Flight keeps its version without a link, and
  the next plan links it again.
- `link_state` reports `sync_failed`, `folder_not_found` or `broken` when
  pushes stop reaching the Flight, and `link_error` gives the reason. Terraform
  does not fail on these states. Check them with a `postcondition` if a failed
  sync must stop a run.
- A link paused outside Terraform stays paused, and updates stop with an error,
  because the Flight can hold edits that a sync would replace. Resume it with
  `CALL MD_RESUME_FLIGHT_GITHUB_LINK(flight_id := '<flight_id>')`.
- Set `link = false` to unlink. The Flight keeps its version and Terraform reads
  the folder again. Omitting `link` leaves an existing link in place, including
  one created in the MotherDuck app.

A sync does not start a run. Use [Flight grants](flight_grant.md) to give
others permission to run it. Destroy deletes the entire Flight, including its
schedule.

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `github` (String) Source folder in the form `owner/repo[@ref][:path]`. Omit the ref for the default branch and the path for the repository root. Pin a commit SHA for reproducible deployments.
- `name` (String) Flight name. Overrides the folder metadata.

### Optional

- `include_config` (Boolean) Apply runtime settings from the folder when syncing. Defaults to false. Turning this off leaves existing settings in place.
- `include_schedule` (Boolean) Apply the schedule from the folder when syncing. Defaults to false. Turning this off leaves the current schedule in place.
- `link` (Boolean) Link the Flight to the folder so MotherDuck syncs it after each push. Requires a branch or tag, not a commit SHA. `false` removes an existing link and keeps the deployed version. When omitted, Terraform leaves any link as it is, so set `false` to unlink before removing this argument.
- `sync_revision` (String) Change this value to read a moving ref again. Terraform keeps this value in state. Only the ref in `github` selects the source.

### Read-Only

- `commit_sha` (String) Commit recorded on the deployed version. A sync that leaves the folder unchanged can keep the earlier commit.
- `current_version` (Number) Deployed Flight version.
- `id` (String) Flight UUID assigned by MotherDuck.
- `link_error` (String) Why the last sync of the link failed. Null when the last sync succeeded or the Flight is not linked.
- `link_state` (String) State of the GitHub link: `in_sync`, `syncing`, `sync_failed`, `folder_not_found`, `broken` or `paused`. Null when the Flight is not linked.
- `owner_name` (String) Name of the Flight owner.
- `resolved_ref` (String) GitHub ref recorded on the deployed version.
- `schedule_cron` (String) Cron expression reported by MotherDuck. Check `schedule_status` to see whether it is active.
- `schedule_status` (String) Schedule status reported by MotherDuck.
- `status` (String) Flight status reported by MotherDuck.
- `tree_sha` (String) Git tree SHA of the deployed folder.

## Import

Import the Flight UUID. Set `github` to the recorded folder with its explicit
ref. The include options, `link` and `sync_revision` are not imported, so setting
them after import can cause a sync. An existing link to the same folder with the
same include options is kept. Importing an inline Flight and
applying this resource replaces its source in place. Back up the definition
first and remove any previous state ownership without destroying the Flight.

```shell
terraform import motherduck_flight_from_github.daily '11111111-1111-4111-8111-111111111111'
```
