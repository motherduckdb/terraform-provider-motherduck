resource "motherduck_guide" "revenue" {
  title   = "Revenue metrics"
  content = "Revenue is calculated from finalized invoices."
  access  = "user"
}

resource "motherduck_role" "finance" {
  name = "finance"
}

# Share the Guide with finance while keeping organization-wide access off.
resource "motherduck_guide_grant" "finance" {
  guide_id     = motherduck_guide.revenue.id
  grantee_type = "role"
  grantee_name = motherduck_role.finance.name
}
