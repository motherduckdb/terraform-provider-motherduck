package provider

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
)

// Run the actual tutorial SQL twice. A reader who repeats the loading step
// should get the same three rows and daily total without resetting the table.
func TestWarehouseExampleRevenue(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	viewSQL, err := os.ReadFile("../../examples/warehouses/simple/daily_revenue.sql.tftpl")
	if err != nil {
		t.Fatal(err)
	}
	demoSQL, err := os.ReadFile("../../examples/warehouses/simple/demo.sql.tftpl")
	if err != nil {
		t.Fatal(err)
	}
	render := func(raw []byte) string {
		return strings.ReplaceAll(string(raw), "${database}", "memory")
	}
	if _, err := db.Exec(`CREATE SCHEMA raw;
		CREATE SCHEMA analytics;
		CREATE TABLE raw.orders (order_id VARCHAR, order_date DATE, amount DECIMAL(18,2), status VARCHAR);
		CREATE VIEW analytics.daily_revenue AS ` + render(viewSQL)); err != nil {
		t.Fatal(err)
	}
	seed := render(demoSQL)
	for i := 1; i <= 2; i++ {
		if _, err := db.Exec(seed); err != nil {
			t.Fatal(err)
		}
		var matches bool
		err := db.QueryRow(`SELECT (SELECT count(*) FROM raw.orders) = 3
			AND count(*) = 1 AND bool_and(order_date = DATE '2026-01-01' AND order_count = 2 AND revenue = 125.00)
			FROM analytics.daily_revenue`).Scan(&matches)
		if err != nil || !matches {
			t.Fatalf("load %d: expected three orders and two completed orders totaling 125.00, err=%v", i, err)
		}
	}
}
