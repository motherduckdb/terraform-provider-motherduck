---
page_title: "Add a table to an existing database"
subcategory: "Deployment architectures"
description: |-
  Test a table plan without credentials, then check the SQL writer before managing a table in a database owned by another project.
---

# Add a table to an existing database

Use this root when another project manages the database. Terraform reads
the [database](../data-sources/database.md) and the [SQL session user](../data-sources/current_user.md).
It manages only the new [table](../resources/table.md). The `main` schema
already exists.

## 1. Configure the table

Save this as `main.tf` in an empty directory. Keep the provider requirement
when copying the example into a new module.

```terraform
terraform {
  required_version = ">= 1.5.0"

  required_providers {
    motherduck = {
      source  = "motherduckdb/motherduck"
      version = "~> 0.4.0"
    }
  }
}

provider "motherduck" {}

variable "database_name" {
  description = "Existing native database owned by the writer."
  type        = string
  nullable    = false
}

variable "expected_user" {
  description = "SQL username expected to own the database."
  type        = string
  nullable    = false
}

data "motherduck_current_user" "session" {}

data "motherduck_database" "warehouse" {
  name = var.database_name
}

resource "motherduck_table" "events" {
  database = data.motherduck_database.warehouse.name
  schema   = "main"
  name     = "tf_demo_events"

  columns = {
    event_id    = "VARCHAR"
    occurred_at = "TIMESTAMP"
  }

  lifecycle {
    precondition {
      condition     = data.motherduck_current_user.session.value == var.expected_user
      error_message = "The SQL session user differs from expected_user. Check the injected MOTHERDUCK_TOKEN."
    }
  }
}
```

## 2. Test the plan without credentials

With Terraform 1.7+, create a `checks` directory next to `main.tf` and save
the following as `checks/plan.tftest.hcl`. On Terraform 1.5 or 1.6, skip
this step.

```hcl
mock_provider "motherduck" {
  mock_data "motherduck_current_user" {
    defaults = { value = "svc_analytics_writer" }
  }
}

variables {
  database_name = "orders_dev"
  expected_user = "svc_analytics_writer"
}

run "target_existing_database" {
  command = plan

  assert {
    condition = (
      motherduck_table.events.database == "orders_dev" &&
      motherduck_table.events.schema == "main" &&
      motherduck_table.events.name == "tf_demo_events"
    )
    error_message = "The table must be created in the existing database's main schema."
  }
}

run "reject_wrong_writer" {
  command = plan

  variables {
    expected_user = "another_writer"
  }

  expect_failures = [motherduck_table.events]
}
```

```shell
terraform init -backend=false -input=false
terraform validate
terraform test -test-directory=checks
```

Expect **2 passed, 0 failed**. The first plan checks the table destination.
The second passes only if the wrong writer is rejected. Terraform installs
the provider for its schema and uses mock data for both plans. You can stop
here without connecting to MotherDuck.

## 3. Plan with the database owner

Use a disposable native database where `main.tf_demo_events` is free.
Inject its owner's read-write token as `MOTHERDUCK_TOKEN`. Replace the
sample values below. Take the expected username from the deployment
configuration so a token for a different account fails the check.

```shell
export TF_VAR_database_name=orders_dev
export TF_VAR_expected_user=svc_analytics_writer
terraform init -input=false
terraform plan -input=false -out=table.tfplan
```

Expect **1 to add, 0 to change, 0 to destroy** for `motherduck_table.events`.
A missing database or wrong user fails the plan. The lookup only checks
visibility. It cannot verify write access or detect an existing table
outside state. If the table already exists, [check ownership](state-and-lifecycle.md#imports)
before considering an import.

The writer check runs at plan time. After approval, use the same credentials
for `terraform apply table.tfplan`.
Run `terraform plan -input=false -detailed-exitcode` with the same inputs
and expect exit code `0`. The table starts empty.

To clean up, review `terraform plan -destroy -out=cleanup.tfplan`. Only the
table should be listed. Applying that plan with `terraform apply cleanup.tfplan`
deletes the table and all its rows.
