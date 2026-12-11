data "motherduck_guide_grantees" "revenue" {
  guide_id = "123e4567-e89b-42d3-a456-426614174000"
}

output "revenue_shared_with_organization" {
  value = anytrue([for row in data.motherduck_guide_grantees.revenue.rows : row.grantee_type == "organization"])
}
