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
