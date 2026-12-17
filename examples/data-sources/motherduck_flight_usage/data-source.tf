# Requires a SQL token with query history access.
data "motherduck_flight_usage" "daily" {
  flight_id  = "11111111-1111-4111-8111-111111111111"
  start_time = "2026-12-01T00:00:00Z"
  end_time   = "2026-12-02T00:00:00Z"
}

output "flight_hours" {
  value = sum(concat([0], [
    for run in data.motherduck_flight_usage.daily.rows : tonumber(run.flight_hours)
  ]))
}
