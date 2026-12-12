data "motherduck_databases" "analytics" {
  name = "analytics"
}

# An empty list means the SQL account cannot see a match.
output "database_visible" {
  value = length(data.motherduck_databases.analytics.rows) > 0
}
