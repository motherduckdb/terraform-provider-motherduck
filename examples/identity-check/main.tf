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

variable "expected_user" {
  description = "Optional SQL username to require before proceeding."
  type        = string
  default     = null
}

data "motherduck_current_user" "session" {
  lifecycle {
    postcondition {
      condition     = var.expected_user == null || self.value == var.expected_user
      error_message = "The SQL session user differs from expected_user. Check the injected MOTHERDUCK_TOKEN."
    }
  }
}

data "motherduck_version" "session" {}

output "sql_user" {
  description = "Account selected by the SQL token."
  value       = data.motherduck_current_user.session.value
}

output "motherduck_version" {
  description = "MotherDuck session version, independent of the Terraform provider version."
  value       = data.motherduck_version.session.value
}
