---
page_title: "motherduck_flight Resource - motherduck"
subcategory: "Application definitions"
description: |-
  Manages a MotherDuck Flight definition through public SQL table functions.
---

# motherduck_flight (Resource)

> **Deployment recommendation:** Use Terraform for databases, service accounts,
> access tokens, Duckling configuration, roles/grants, and shares. Keep Dives,
> Flight Python, and Guide Markdown in version control and deploy them through
> the MotherDuck CLI or a code deployment pipeline. Terraform apply does not
> compile application code, validate every data dependency, or run a data load.

See [resource scope and ownership migration](../guides/resource-scope.md).

Manage a Flight's Python definition and optional schedule when Terraform is its
sole deployment owner. For application packages with previews and promotion,
use [Blueprints](../guides/blueprints-deployment.md).

For a folder that MotherDuck reads directly from GitHub, use
[motherduck_flight_from_github](flight_from_github.md) as the sole owner.
Do not link a Flight managed here to GitHub in the MotherDuck app. A link takes
over the source, and MotherDuck then refuses source updates from Terraform.
Use [motherduck_flight_usage](../data-sources/flight_usage.md) to track Flight
hours by run.

## Definition and execution

`source_code` and `requirements_txt` can read version-controlled files with
`file(...)`. `config` supplies string runtime configuration. Keep credentials
out of those values and use the supported Flight secret mechanisms.

Creating or updating the definition does not mean that a data load has run or
succeeded. Configure `schedule_cron` for recurring execution, or trigger a run
through the application deployment workflow. The Flight-run Terraform resource
is deprecated.

## Plan limits

MotherDuck applies Flight limits by plan and rejects a create or update that
exceeds them:

| Plan | Default `max_runtime_sec` | Maximum `max_runtime_sec` | Schedules |
| --- | --- | --- | --- |
| Business | 28,800 (8 hours) | No cap. `0` removes the limit. | Yes |
| Free trial | 28,800 (8 hours) | 28,800 | Yes |
| Lite | 3,600 (1 hour) | 3,600 | Yes |
| Free | 3,600 (1 hour) | 3,600 | No |

On a plan with a cap, `max_runtime_sec = 0` is rejected.

`instance_type` sets the runner size for every run of the Flight, manual and
scheduled:

| Plan | Default `instance_type` | Offered sizes |
| --- | --- | --- |
| Business | `F16` | `F4`, `F16`, `F32` |
| Free trial | `F16` | `F4`, `F16`, `F32` |
| Lite | `F16` | `F4`, `F16` |
| Free | `F4` | `F4` |

An expired free trial uses the Free plan limits and sizes.

`F4`, `F16`, and `F32` have 4, 16, and 32 GB of memory. A Flight created
before sizes existed reads back as `F16`. MotherDuck checks a size against the
plan only when it is set, so a Flight keeps its size after the organization
changes plans. An update that sets a size the new plan does not offer is
rejected.

The provider cannot see the organization's plan, so these limits fail at apply
time, not at plan time.

MotherDuck can disable a schedule automatically, for example after the
organization moves to a plan without scheduled runs. `schedule_status` then
reads `DISABLED` while `schedule_cron` keeps its value. Terraform reports the
status but does not manage it.

Removing `schedule_cron` clears the schedule. MotherDuck keeps the cleared cron
string and reports `schedule_status = "DISABLED"`, so Terraform reads a
disabled schedule that the configuration does not set as no schedule. Import
reads a Flight with a disabled schedule the same way. Setting `schedule_cron`
again reactivates the schedule. `schedule_cron = ""` and an omitted
`schedule_cron` both mean no schedule, and switching between them sends no
update to MotherDuck.

The provider checks at plan and apply time that `name` is nonblank,
that `source_code` is 1 to 204,800 bytes,
that `requirements_txt` is at most 20,480 bytes, that `instance_type` is a
MotherDuck size name (`F4`, `F8`, `F16`, or `F32`, case-sensitive, although no
plan currently offers `F8`), and that
`config` does not use a reserved name: `MOTHERDUCK_TOKEN`, `MOTHERDUCK_FLIGHTS_RUN`,
`MOTHERDUCK_FLIGHT_ID`, `MOTHERDUCK_FLIGHT_RUN_ID`, or `MOTHERDUCK_HOST`.
MotherDuck sets `MOTHERDUCK_HOST` to the API host of the region the run
executes in, so a run connects to its own region with `duckdb.connect("md:")`.

## Lifecycle and import

Import by Flight UUID to preserve identity. Terraform reads the current
definition and then reconciles configured code and settings. Do not edit the
same Flight through both Terraform and another deployment system.

Destroy deletes the Flight definition. Verify its schedules, dependencies, and
data-retention requirements before removing it. Flight management relies on
MotherDuck SQL functions whose availability depends on the account and client.

Only the owner can run, update, or delete a new Flight. To let other users,
roles, or the whole organization start runs, grant `run` with
[motherduck_flight_grant](flight_grant.md). Review who can run a Flight with
[motherduck_flight_grantees](../data-sources/flight_grantees.md).

See [resource scope](../guides/resource-scope.md).

## Example Usage

```terraform
resource "motherduck_flight" "heartbeat" {
  name            = "heartbeat"
  max_runtime_sec = 900
  instance_type   = "F4"

  config = {
    mode = "default"
  }

  source_code = <<-PY
    def main():
        print("hello")

    if __name__ == "__main__":
        main()
  PY
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `name` (String) Nonblank Flight name.
- `source_code` (String) Flight source code sent to MotherDuck. Must not be empty and must be at most 204,800 bytes (200 KiB) of UTF-8.

### Optional

- `access_token_name` (String) Optional MotherDuck access token name for the Flight. When omitted, MotherDuck uses its default Flight token behavior and Terraform keeps this field unset.
- `config` (Map of String) Optional string configuration passed to the Flight. Keys become Flight runtime environment variables and must be valid Flight config names. `MOTHERDUCK_TOKEN`, `MOTHERDUCK_FLIGHTS_RUN`, `MOTHERDUCK_FLIGHT_ID`, `MOTHERDUCK_FLIGHT_RUN_ID`, and `MOTHERDUCK_HOST` are reserved.
- `flight_secret_names` (List of String) Optional MotherDuck secret names available to the Flight.
- `instance_type` (String) Runner size for Flight runs: `F4`, `F16`, or `F32`, with 4, 16, or 32 GB of memory. Each plan offers a subset: `F4`, `F16`, and `F32` on the Business plan and during a free trial, `F4` and `F16` on the Lite plan, and `F4` on the Free plan. An expired free trial gets the Free plan sizes. MotherDuck rejects a size the plan does not offer. When omitted at creation, MotherDuck applies the plan default: `F16` on the Business and Lite plans and during a free trial, and `F4` on the Free plan. Removing a configured value keeps the last applied size, so set the value explicitly to change it. A change creates a new Flight version.
- `max_runtime_sec` (Number) Maximum Flight runtime in seconds. MotherDuck enforces a per-plan cap: 3,600 seconds (1 hour) on the Lite and Free plans, 28,800 seconds (8 hours) during a free trial, and no cap on the Business plan. On a capped plan, a value above the cap or `0` is rejected. On the Business plan, `0` removes the runtime limit. When omitted at creation, MotherDuck applies the plan default: 8 hours on the Business plan and during a free trial, and 1 hour on the Lite and Free plans. Removing a configured value keeps the last applied limit, so set the value explicitly to change it.
- `requirements_txt` (String) Optional Python requirements text for the Flight runtime. Must be at most 20,480 bytes (20 KiB) of UTF-8.
- `schedule_cron` (String) Optional cron schedule for the Flight. MotherDuck rejects schedules on plans without scheduled runs, such as the Free plan. An empty string and an omitted value both mean no schedule. Removing the value clears the schedule, which MotherDuck reports as a `DISABLED` `schedule_status`. See `schedule_status` for whether MotherDuck is currently running the schedule.

### Read-Only

- `created_at` (String) Flight creation timestamp reported by MotherDuck.
- `current_version` (Number) Current Flight version number reported by MotherDuck.
- `id` (String) Flight ID assigned by MotherDuck.
- `owner_name` (String) Name of the Flight owner reported by MotherDuck.
- `schedule_status` (String) Schedule status reported by MotherDuck, such as `ACTIVE` or `DISABLED`, or null when the Flight never had a schedule. A cleared schedule reads `DISABLED`. MotherDuck can disable a schedule on its own, for example when the organization moves to a plan without scheduled runs. Terraform reports this status but does not manage it.
- `status` (String) Current Flight status reported by MotherDuck.
- `updated_at` (String) Flight update timestamp reported by MotherDuck.

## Import

```shell
terraform import motherduck_flight.heartbeat '11111111-1111-4111-8111-111111111111'
```
