terraform {
  required_version = ">= 1.5.0"

  required_providers {
    motherduck = {
      source  = "motherduckdb/motherduck"
      version = "~> 0.4.0"
    }
  }
}

# The account behind MOTHERDUCK_TOKEN will own this database.
provider "motherduck" {}

resource "motherduck_database" "analytics" {
  name                    = "tf_quickstart_analytics"
  snapshot_retention_days = 7
}

output "database_name" {
  value = motherduck_database.analytics.name
}
