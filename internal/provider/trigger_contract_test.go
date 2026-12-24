//go:build contract

package provider

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
)

// triggerSQL runs the provider against a local DuckDB, so that trigger DDL,
// dependencies, and duckdb_triggers() behave as they do for a native
// MotherDuck database.
type triggerSQL struct {
	db         *stdsql.DB
	mu         sync.Mutex
	statements []string
	failReads  bool
}

func newTriggerSQL(t *testing.T) *triggerSQL {
	t.Helper()
	db, err := stdsql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	client := &triggerSQL{db: db}
	client.mustExec(t, "ATTACH ':memory:' AS analytics")
	return client
}

func (c *triggerSQL) mustExec(t *testing.T, query string) {
	t.Helper()
	if _, err := c.db.Exec(query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (c *triggerSQL) Available() bool                              { return true }
func (c *triggerSQL) Close() error                                 { return nil }
func (c *triggerSQL) AttachDatabase(context.Context, string) error { return nil }

func (c *triggerSQL) Exec(ctx context.Context, query string, args ...any) error {
	c.mu.Lock()
	c.statements = append(c.statements, query)
	c.mu.Unlock()
	_, err := c.db.ExecContext(ctx, query, args...)
	return err
}

func (c *triggerSQL) Exists(ctx context.Context, query string, args ...any) (bool, error) {
	var count int
	err := c.db.QueryRowContext(ctx, query, args...).Scan(&count)
	return count > 0, err
}

func (c *triggerSQL) QueryRow(ctx context.Context, query string, args ...any) mdsql.RowScanner {
	return c.db.QueryRowContext(ctx, query, args...)
}

func (c *triggerSQL) ScalarString(ctx context.Context, query string, args ...any) (string, error) {
	var value stdsql.NullString
	err := c.db.QueryRowContext(ctx, query, args...).Scan(&value)
	return value.String, err
}

func (c *triggerSQL) WithDatabaseUse(context.Context, string, func(func(string, ...any) error) error) error {
	return errors.New("unexpected database selection")
}

func (c *triggerSQL) QueryRowsJSON(ctx context.Context, query string, args ...any) (string, error) {
	c.mu.Lock()
	fail := c.failReads && strings.Contains(query, "duckdb_triggers()")
	c.mu.Unlock()
	if fail {
		return "", errors.New("trigger catalog lookup failed")
	}
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	out := []map[string]any{}
	for rows.Next() {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			return "", err
		}
		row := map[string]any{}
		for i, column := range columns {
			row[column] = values[i]
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(out)
	return string(encoded), err
}

func (c *triggerSQL) count(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, statement := range c.statements {
		if strings.HasPrefix(statement, prefix) {
			count++
		}
	}
	return count
}

func (c *triggerSQL) checkScalar(query, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := c.ScalarString(context.Background(), query)
		if err != nil || got != want {
			return fmt.Errorf("%s = %q, %v, want %q", query, got, err, want)
		}
		return nil
	}
}

const triggerContractTables = `
resource "motherduck_table" "orders" {
  database = "analytics"
  schema   = "main"
  name     = "orders"
  columns  = { id = "INTEGER", amount = "INTEGER" }
}

resource "motherduck_table" "audit" {
  database = "analytics"
  schema   = "main"
  name     = "audit"
  columns  = { id = "INTEGER", old_amount = "INTEGER", new_amount = "INTEGER" }
}
`

const triggerContractResource = `
resource "motherduck_trigger" "audit" {
  database  = motherduck_table.orders.database
  schema    = motherduck_table.orders.schema
  table     = motherduck_table.orders.name
  name      = "audit_updates"
  event     = "update"
  old_table = "o"
  new_table = "n"
  statement = <<-SQL
    insert into analytics.main.${motherduck_table.audit.name} (id, old_amount, new_amount)
    select n.id, o.amount, n.amount from o join n on o.id = n.id
  SQL

  lifecycle {
    replace_triggered_by = [motherduck_table.orders.id, motherduck_table.audit.id]
  }
}
`

func triggerPlanStep(config string, action plancheck.ResourceActionType, check resource.TestCheckFunc) resource.TestStep {
	return resource.TestStep{
		Config: config,
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("motherduck_trigger.audit", action)},
			PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		},
		Check: check,
	}
}

func TestContractTriggerLifecycle(t *testing.T) {
	client := newTriggerSQL(t)
	config := contractProviderConfig("http://127.0.0.1") + triggerContractTables + triggerContractResource
	columnConfig := strings.NewReplacer(
		`  old_table = "o"
  new_table = "n"
`, `  update_columns = ["amount"]
`,
		`    insert into analytics.main.${motherduck_table.audit.name} (id, old_amount, new_amount)
    select n.id, o.amount, n.amount from o join n on o.id = n.id
`, `    INSERT INTO analytics.main.${motherduck_table.audit.name} (id) VALUES (0)
`).Replace(config)
	fireTwice := resource.ComposeAggregateTestCheckFunc(
		client.checkScalar("SELECT count(*)::VARCHAR FROM analytics.main.audit", "0"),
		func(*terraform.State) error {
			for _, query := range []string{"INSERT INTO analytics.main.orders (id, amount) VALUES (1, 10)", "UPDATE analytics.main.orders SET amount = 20"} {
				if _, err := client.db.Exec(query); err != nil {
					return err
				}
			}
			return nil
		},
		client.checkScalar("SELECT string_agg(concat_ws(':', id, old_amount, new_amount), ',') FROM analytics.main.audit", "1:10:20"),
	)
	noDrift := func() {
		// Update must keep the trigger in place instead of dropping it.
		if got := client.count("DROP TRIGGER"); got != 0 {
			t.Errorf("trigger drops = %d, want 0", got)
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(client),
		CheckDestroy:             client.checkScalar("SELECT count(*)::VARCHAR FROM duckdb_tables() WHERE database_name = 'analytics'", "0"),
		Steps: []resource.TestStep{
			triggerPlanStep(config, plancheck.ResourceActionCreate, resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("motherduck_trigger.audit", "id", "analytics.main.orders.audit_updates"),
				resource.TestCheckResourceAttr("motherduck_trigger.audit", "timing", "after"),
				resource.TestCheckResourceAttr("motherduck_trigger.audit", "level", "statement"),
				fireTwice,
			)),
			{
				Config: config, ResourceName: "motherduck_trigger.audit", ImportState: true,
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"statement"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["statement"]; !strings.HasPrefix(got, "INSERT INTO analytics.main.audit") {
						return fmt.Errorf("imported statement = %q", got)
					}
					return nil
				},
			},
			triggerPlanStep(columnConfig, plancheck.ResourceActionUpdate, client.checkScalar("SELECT columns::VARCHAR FROM duckdb_triggers()", "[amount]")),
			// A change outside Terraform is reported and repaired in place.
			func() resource.TestStep {
				step := triggerPlanStep(columnConfig, plancheck.ResourceActionUpdate, client.checkScalar("SELECT event_manipulation || columns::VARCHAR FROM duckdb_triggers()", "UPDATE[amount]"))
				step.PreConfig = func() {
					client.mustExec(t, "CREATE OR REPLACE TRIGGER audit_updates AFTER DELETE ON analytics.main.orders DELETE FROM analytics.main.audit")
				}
				return step
			}(),
			// Only the letter case of the name changes, so no SQL runs.
			triggerPlanStep(strings.Replace(columnConfig, `"audit_updates"`, `"Audit_Updates"`, 1), plancheck.ResourceActionUpdate, func(*terraform.State) error {
				noDrift()
				if got := client.count("CREATE OR REPLACE TRIGGER"); got != 2 {
					return fmt.Errorf("trigger replacements = %d, want 2", got)
				}
				return nil
			}),
			triggerPlanStep(strings.Replace(columnConfig, `"audit_updates"`, `"audit_changes"`, 1), plancheck.ResourceActionReplace, client.checkScalar("SELECT string_agg(trigger_name, ',') FROM duckdb_triggers()", "audit_changes")),
			func() resource.TestStep {
				step := triggerPlanStep(columnConfig, plancheck.ResourceActionCreate, nil)
				step.PreConfig = func() { client.mustExec(t, "DROP TRIGGER audit_changes ON analytics.main.orders") }
				return step
			}(),
		},
	})
}

// Replacing the table a trigger watches drops the trigger, and MotherDuck
// refuses to drop a table that a trigger statement uses. The documented
// replace_triggered_by setting must handle both in one apply.
func TestContractTriggerFollowsReplacedTables(t *testing.T) {
	client := newTriggerSQL(t)
	config := contractProviderConfig("http://127.0.0.1") + triggerContractTables + triggerContractResource
	replacedOrders := strings.Replace(config, `amount = "INTEGER"`, `amount = "BIGINT"`, 1)
	replacedAudit := strings.Replace(replacedOrders, `new_amount = "INTEGER"`, `new_amount = "BIGINT"`, 1)
	present := client.checkScalar("SELECT count(*)::VARCHAR FROM duckdb_triggers()", "1")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(client),
		Steps: []resource.TestStep{
			triggerPlanStep(config, plancheck.ResourceActionCreate, present),
			// An added column changes the table in place and keeps the trigger.
			triggerPlanStep(strings.Replace(config, `amount = "INTEGER" }`, `amount = "INTEGER", region = "VARCHAR" }`, 1), plancheck.ResourceActionNoop, present),
			triggerPlanStep(replacedOrders, plancheck.ResourceActionReplace, present),
			triggerPlanStep(replacedAudit, plancheck.ResourceActionReplace, present),
		},
	})
}

func TestContractTriggerConflictAndMissingTable(t *testing.T) {
	client := newTriggerSQL(t)
	config := contractProviderConfig("http://127.0.0.1") + triggerContractTables + triggerContractResource
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(client),
		Steps: []resource.TestStep{
			{Config: contractProviderConfig("http://127.0.0.1") + triggerContractTables},
			{
				PreConfig: func() {
					client.mustExec(t, "CREATE TRIGGER audit_updates AFTER INSERT ON analytics.main.orders DELETE FROM analytics.main.audit")
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)already exists.*analytics\.main\.orders\.audit_updates`),
			},
			{
				PreConfig: func() { client.mustExec(t, "DROP TRIGGER audit_updates ON analytics.main.orders") },
				Config:    config,
			},
			// The table and its trigger are gone before destroy runs.
			{
				PreConfig: func() { client.mustExec(t, "DROP TABLE analytics.main.orders") },
				Config:    config,
				Destroy:   true,
			},
		},
	})
}

// A failed readback after CREATE TRIGGER must not taint the trigger, because
// replacing it would leave a gap in which writes do not fire it.
func TestContractTriggerCreateReadbackFailureKeepsTrigger(t *testing.T) {
	client := newTriggerSQL(t)
	client.failReads = true
	config := contractProviderConfig("http://127.0.0.1") + triggerContractTables + triggerContractResource
	setFail := func(fail bool) {
		client.mu.Lock()
		client.failReads = fail
		client.mu.Unlock()
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(client),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ExpectNonEmptyPlan: true,
				Check: func(*terraform.State) error {
					setFail(false)
					return nil
				},
			},
			triggerPlanStep(config, plancheck.ResourceActionUpdate, func(*terraform.State) error {
				if got := client.count("DROP TRIGGER"); got != 0 {
					return fmt.Errorf("trigger drops = %d, want 0", got)
				}
				return nil
			}),
		},
	})
}

func TestContractTriggerRejectsInvalidPlans(t *testing.T) {
	client := newTriggerSQL(t)
	config := contractProviderConfig("http://127.0.0.1") + triggerContractTables + triggerContractResource
	steps := []resource.TestStep{}
	for _, tc := range []struct{ old, new, want string }{
		{`event     = "update"`, `event     = "insert"`, "`old_table` is not available"},
		{`event     = "update"`, `event     = "UPDATE"`, "lowercase canonical value"},
		{`event     = "update"`, "event     = \"update\"\n  level     = \"row\"", "does not support"},
		{`on o.id = n.id`, `on o.id = n.id;`, "must not contain semicolons"},
		{`insert into`, `create trigger x after insert on`, "starts with CREATE"},
	} {
		steps = append(steps, resource.TestStep{Config: strings.Replace(config, tc.old, tc.new, 1), PlanOnly: true, ExpectError: regexp.MustCompile(strings.ReplaceAll(tc.want, " ", `\s+`))})
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: contractProviderFactories(client), Steps: steps})
	if len(client.statements) != 0 {
		t.Fatalf("invalid plans ran SQL: %v", client.statements)
	}
}
