//go:build acceptance

package acceptance

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

// The trigger must fire for writes from another connection, survive updates
// in place, report drift, and follow a replaced table.
func TestPluginTestingTriggerLifecycle(t *testing.T) {
	requireAcceptance(t)
	token := os.Getenv("MOTHERDUCK_TOKEN")
	if token == "" {
		t.Fatal("MOTHERDUCK_TOKEN is required")
	}
	database := fmt.Sprintf("tf_acc_trigger_%d", time.Now().UnixNano())
	probe, err := mdsql.New(t.Context(), mdsql.Config{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := probe.Exec(ctx, "DROP DATABASE IF EXISTS "+sqlbuild.QuoteIdentifier(database)+" CASCADE"); err != nil {
			t.Errorf("owned database cleanup: %v", err)
		}
		if err := probe.Close(); err != nil {
			t.Error(err)
		}
		if err := checkDatabaseDestroyed(database); err != nil {
			t.Error(err)
		}
	})
	orders := sqlbuild.QuoteQualifiedIdentifier(database, "main", "orders")
	audit := sqlbuild.QuoteQualifiedIdentifier(database, "main", "audit")
	config := fmt.Sprintf(`
resource "motherduck_database" "test" { name = %q }

resource "motherduck_table" "orders" {
  database = motherduck_database.test.name
  schema   = "main"
  name     = "orders"
  columns  = { id = "INTEGER", amount = "INTEGER" }
}

resource "motherduck_table" "audit" {
  database = motherduck_database.test.name
  schema   = "main"
  name     = "audit"
  columns  = { id = "INTEGER", note = "VARCHAR" }
}

resource "motherduck_trigger" "test" {
  database  = motherduck_table.orders.database
  schema    = motherduck_table.orders.schema
  table     = motherduck_table.orders.name
  name      = "Audit Orders"
  event     = "insert"
  new_table = "n"
  statement = "insert into ${motherduck_table.audit.id} (id, note) select id, 'first' from n"

  lifecycle {
    replace_triggered_by = [motherduck_table.orders.id, motherduck_table.audit.id]
  }
}
`, database)
	updated := strings.Replace(config, "'first'", "'second'", 1)
	rowLevel := strings.NewReplacer(`  new_table = "n"
`, `  level     = "row"
`, "select id, 'first' from n", "select NEW.id, 'row'").Replace(config)
	replaced := strings.Replace(updated, `amount = "INTEGER"`, `amount = "BIGINT"`, 1)

	fires := func(id int, note string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if err := probe.AttachDatabase(t.Context(), database); err != nil {
				return err
			}
			if err := probe.Exec(t.Context(), fmt.Sprintf("INSERT INTO %s (id, amount) VALUES (%d, 1)", orders, id)); err != nil {
				return err
			}
			got, err := probe.ScalarString(t.Context(), fmt.Sprintf("SELECT string_agg(note, ',') FROM %s WHERE id = %d", audit, id))
			if err != nil || got != note {
				return fmt.Errorf("audit note = %q, error = %v, want %q", got, err, note)
			}
			return nil
		}
	}
	step := func(config string, action plancheck.ResourceActionType, check resource.TestCheckFunc) resource.TestStep {
		return resource.TestStep{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("motherduck_trigger.test", action)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: check,
		}
	}
	drift := step(config, plancheck.ResourceActionUpdate, fires(4, "first"))
	drift.PreConfig = func() {
		if err := probe.Exec(t.Context(), fmt.Sprintf(`CREATE OR REPLACE TRIGGER "Audit Orders" AFTER DELETE ON %s DELETE FROM %s`, orders, audit)); err != nil {
			t.Fatal(err)
		}
	}
	dropped := step(config, plancheck.ResourceActionCreate, fires(5, "first"))
	dropped.PreConfig = func() {
		if err := probe.Exec(t.Context(), fmt.Sprintf(`DROP TRIGGER "Audit Orders" ON %s`, orders)); err != nil {
			t.Fatal(err)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             func(*terraform.State) error { return checkDatabaseDestroyed(database) },
		Steps: []resource.TestStep{
			step(config, plancheck.ResourceActionCreate, fires(1, "first")),
			{Config: config, ResourceName: "motherduck_trigger.test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"statement"}},
			step(updated, plancheck.ResourceActionUpdate, fires(2, "second")),
			step(rowLevel, plancheck.ResourceActionUpdate, fires(3, "row")),
			drift,
			dropped,
			step(replaced, plancheck.ResourceActionReplace, fires(6, "second")),
		},
	})
}
