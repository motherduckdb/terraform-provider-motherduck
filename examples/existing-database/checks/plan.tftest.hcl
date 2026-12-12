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
