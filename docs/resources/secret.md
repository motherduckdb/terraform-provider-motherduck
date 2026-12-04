---
page_title: "motherduck_secret Resource - motherduck"
subcategory: "Storage and recovery"
description: |-
  Manages a persistent MotherDuck secret. Secret values are write-only and redacted by MotherDuck.
---

# motherduck_secret (Resource)

Store external storage credentials in MotherDuck under the connected SQL
account. A different service account needs its own secret when it accesses
that storage.

## Usage and lifecycle

Prefer structured `params` for ordinary secrets. Use `secret_sql` only for
advanced clauses supported by the service. It is a secret body fragment, not
a complete `CREATE SECRET` statement. Do not include semicolons or repeat
`TYPE` and `PROVIDER` clauses already modeled by the resource.

Updating the body uses `CREATE OR REPLACE SECRET`. Renaming requires resource
replacement, except a change in only the case of ASCII letters, which updates
the secret in place. MotherDuck ignores the case of ASCII letters in secret
names, so `MySecret` and `mysecret` name the same secret. A secret created
from a DuckDB 2.0 client, including this provider, keeps the configured
spelling. A secret created from a DuckDB 1.5 client, including provider
releases that embed DuckDB 1.5, is stored in lowercase. `motherduck_secrets` lists the
stored spelling. Destroy drops the named secret and succeeds when it is already
gone.

The computed `scope` attribute is the scope list as DuckDB reports it, for
example `[mybucket]`. When `params` sets `scope`, planning renders the
configured value the same way and plans an update only when the live scope
differs.

MotherDuck redacts secret values on reads. Values set in `params` and
`flight_params` are still stored in Terraform state and saved plans, so protect
both.

## Keep values out of state

With Terraform 1.11 or later, set the values in `params_wo` or
`flight_params_wo` instead. Terraform sends these write-only arguments to
MotherDuck and stores them in neither the plan nor the state. They take the
same keys as `params` and `flight_params`, and each cannot be combined with its
stored form.

Terraform cannot detect a change in a value it does not store. Set
`params_wo_version` to a number and change it whenever the values change. That
change plans an in-place update, which writes the current values. To move an
existing secret, replace `params` with `params_wo`, add `params_wo_version`,
and apply. The update rewrites the secret and removes the values from state.
Earlier state versions kept by the backend still contain them.

```terraform
resource "motherduck_secret" "s3" {
  name = "analytics_s3"
  type = "s3"

  # Sent to MotherDuck on create and whenever params_wo_version changes.
  # Not stored in the plan or the state. Requires Terraform 1.11 or later.
  params_wo = {
    key_id = var.aws_access_key_id
    secret = var.aws_secret_access_key
    region = "us-east-1"
    scope  = "s3://analytics-bucket/"
  }
  params_wo_version = 1
}

variable "aws_access_key_id" {
  type      = string
  sensitive = true
}

variable "aws_secret_access_key" {
  type      = string
  sensitive = true
}
```

Import recovers public metadata, not credential values. Supply the intended
secret body deliberately before a rotation or update. See
[state and lifecycle](../guides/state-and-lifecycle.md).

## Flights secrets

A `flights` secret holds key-value pairs that a Flight reads as environment
variables. Set its values in `flight_params`, which the provider sends as
`PARAMS MAP {...}`. The `params` attribute is not valid for this type. Attach
the secret to a Flight with `flight_secret_names`. The run receives each pair twice, as `<key>`
and as `<secret name>_<key>`. MotherDuck sets `MOTHERDUCK_TOKEN`,
`MOTHERDUCK_FLIGHTS_RUN`, `MOTHERDUCK_FLIGHT_ID`, `MOTHERDUCK_FLIGHT_RUN_ID`, and
`MOTHERDUCK_HOST` itself, so a key with one of those names is available only
under its prefixed name. MotherDuck lists the keys of a `flights` secret but
always redacts the values.

## Example Usage

```terraform
resource "motherduck_secret" "s3" {
  name = "analytics_s3"
  type = "s3"

  params = merge(
    {
      key_id = var.aws_access_key_id
      secret = var.aws_secret_access_key
      region = "us-east-1"
      scope  = "s3://analytics-bucket/"
    },
    var.aws_session_token == null ? {} : { session_token = var.aws_session_token }
  )
}

variable "aws_access_key_id" {
  type      = string
  sensitive = true
}

variable "aws_secret_access_key" {
  type      = string
  sensitive = true
}

variable "aws_session_token" {
  type      = string
  sensitive = true
  default   = null
}
```

An `azure` secret for Azure Blob Storage. MotherDuck also accepts
`secret_provider = "credential_chain"` with an `account_name` parameter, or
`secret_provider = "service_principal"` with `tenant_id`, `client_id`, and
`client_secret` parameters:

```terraform
resource "motherduck_secret" "azure" {
  name = "analytics_azure"
  type = "azure"

  params = {
    connection_string = var.azure_storage_connection_string
    scope             = "azure://analytics-container/"
  }
}

variable "azure_storage_connection_string" {
  type      = string
  sensitive = true
}
```

A `flights` secret attached to a Flight:

```terraform
resource "motherduck_secret" "partner_api" {
  name = "partner_api"
  type = "flights"

  flight_params = {
    PARTNER_API_KEY = var.partner_api_key
    PARTNER_REGION  = "eu-west-1"
  }
}

resource "motherduck_flight" "partner_sync" {
  name                = "partner_sync"
  max_runtime_sec     = 900
  flight_secret_names = [motherduck_secret.partner_api.name]

  # Each pair is exposed as PARTNER_API_KEY and as partner_api_PARTNER_API_KEY.
  source_code = <<-PY
    import os

    def main():
        print("region:", os.environ["PARTNER_REGION"])

    if __name__ == "__main__":
        main()
  PY
}

variable "partner_api_key" {
  type      = string
  sensitive = true
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `name` (String) Secret name of at most 255 characters. MotherDuck ignores the case of ASCII letters in secret names, so changing only the case of ASCII letters updates the secret in place. Any other change, including the case of a non-ASCII letter such as `Ä`, names a different secret and replaces it.
- `type` (String) DuckDB secret type, such as `s3`, or `flights` for a secret that Flights read as environment variables.

### Optional

> **NOTE**: [Write-only arguments](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments) are supported in Terraform 1.11 and later.

- `flight_params` (Map of String, Sensitive) Sensitive key and value pairs of a `flights` secret, sent as `PARAMS MAP {...}`. Required when `type = "flights"` unless `secret_sql` supplies `PARAMS`, and only valid for that type. A Flight that attaches the secret receives each pair as the environment variables `<key>` and `<secret name>_<key>`. MotherDuck redacts the values on read, so import cannot recover them.
- `flight_params_wo` (Map of String, Sensitive, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) Write-only form of `flight_params`. Terraform sends the values to MotherDuck and stores them in neither the plan nor the state. Requires Terraform 1.11 or later. Cannot be combined with `flight_params`, and requires `params_wo_version`.
- `params` (Map of String, Sensitive) Sensitive secret parameters inserted into the CREATE SECRET statement. Not valid for `flights` secrets, which use `flight_params`.
- `params_wo` (Map of String, Sensitive, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) Write-only form of `params`. Terraform sends the values to MotherDuck and stores them in neither the plan nor the state. Requires Terraform 1.11 or later. Cannot be combined with `params`, and requires `params_wo_version`.
- `params_wo_version` (Number) Version of the write-only values. Terraform cannot detect a change in `params_wo` or `flight_params_wo` because it does not store them, so change this number to write new values to MotherDuck.
- `secret_provider` (String) Optional DuckDB secret provider.
- `secret_sql` (String, Sensitive) Optional raw secret body entries, for advanced provider-specific clauses. Values are inserted inside the CREATE SECRET parentheses after TYPE/PROVIDER.

### Read-Only

- `id` (String) Secret resource ID. This is the secret name.
- `scope` (String) Secret scope reported by DuckDB.
- `storage` (String) Secret storage backend reported by DuckDB.

## Import

```shell
terraform import motherduck_secret.s3 'analytics_s3'
```
