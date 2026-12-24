resource "motherduck_database" "analytics" {
  name = "analytics"
}

resource "motherduck_table" "products" {
  database = motherduck_database.analytics.name
  schema   = "main"
  name     = "products"

  columns = {
    id    = "INTEGER"
    price = "DECIMAL(10, 2)"
  }
}

resource "motherduck_table" "price_changes" {
  database = motherduck_database.analytics.name
  schema   = "main"
  name     = "price_changes"

  columns = {
    id         = "INTEGER"
    old_price  = "DECIMAL(10, 2)"
    new_price  = "DECIMAL(10, 2)"
    changed_at = "TIMESTAMPTZ"
  }
}

# Record every price change in one row per product.
resource "motherduck_trigger" "price_audit" {
  database  = motherduck_table.products.database
  schema    = motherduck_table.products.schema
  table     = motherduck_table.products.name
  name      = "price_audit"
  event     = "update"
  old_table = "old_rows"
  new_table = "new_rows"

  statement = <<-SQL
    INSERT INTO "${motherduck_table.price_changes.database}"."${motherduck_table.price_changes.schema}"."${motherduck_table.price_changes.name}"
      (id, old_price, new_price, changed_at)
    SELECT new_rows.id, old_rows.price, new_rows.price, now()
    FROM old_rows
    JOIN new_rows ON old_rows.id = new_rows.id
    WHERE old_rows.price IS DISTINCT FROM new_rows.price
  SQL

  # Create the trigger again when Terraform replaces a table it depends on.
  lifecycle {
    replace_triggered_by = [
      motherduck_table.products.id,
      motherduck_table.price_changes.id,
    ]
  }
}
