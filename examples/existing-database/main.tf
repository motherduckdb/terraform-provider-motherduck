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
