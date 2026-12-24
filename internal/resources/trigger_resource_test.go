package resources

import (
	stdsql "database/sql"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func triggerTestModel(change func(*triggerModel)) triggerModel {
	model := triggerModel{
		Database: types.StringValue("memory"), Schema: types.StringValue("main"), Table: types.StringValue("orders"), Name: types.StringValue("audit"),
		Timing: types.StringValue("after"), Event: types.StringValue("insert"), Level: types.StringValue("statement"),
		UpdateColumns: types.SetNull(types.StringType), OldTable: types.StringNull(), NewTable: types.StringNull(),
		Statement: types.StringValue("INSERT INTO memory.main.log VALUES (1, 'x')"),
	}
	if change != nil {
		change(&model)
	}
	return model
}

// Every definition the provider builds must read back unchanged through
// duckdb_triggers(), whose sql column is the only source for the statement and
// the transition table names.
func TestTriggerDefinitionRoundTrip(t *testing.T) {
	for name, tc := range map[string]struct {
		change    func(*triggerModel)
		statement string
	}{
		"defaults": {nil, "INSERT INTO memory.main.log (VALUES (1, 'x'))"},
		"before delete": {func(m *triggerModel) {
			m.Timing, m.Event = types.StringValue("before"), types.StringValue("delete")
			m.Statement = types.StringValue("DELETE FROM memory.main.log")
		}, "DELETE FROM memory.main.log"},
		"row": {func(m *triggerModel) {
			m.Level = types.StringValue("row")
			m.Statement = types.StringValue("INSERT INTO memory.main.log (id) SELECT NEW.id")
		}, "INSERT INTO memory.main.log (id) SELECT \"NEW\".id"},
		"update columns": {func(m *triggerModel) {
			m.Event, m.UpdateColumns = types.StringValue("update"), stringSetValue([]string{"id", `odd "on" name`})
			m.Statement = types.StringValue("UPDATE memory.main.log SET id = 2")
		}, "UPDATE memory.main.log SET id = 2"},
		"transition tables": {func(m *triggerModel) {
			m.Event, m.OldTable, m.NewTable = types.StringValue("update"), types.StringValue("o"), types.StringValue(`New "FOR EACH ROW" rows`)
			m.Statement = types.StringValue(`INSERT INTO memory.main.log SELECT id, ' FOR EACH ROW ' FROM "New ""FOR EACH ROW"" rows"`)
		}, `INSERT INTO memory.main.log SELECT id, ' FOR EACH ROW ' FROM "New ""FOR EACH ROW"" rows"`},
		"keyword names": {func(m *triggerModel) {
			m.Table, m.Name, m.NewTable = types.StringValue("Referencing On"), types.StringValue("on"), types.StringValue("referencing")
			m.Statement = types.StringValue("INSERT INTO memory.main.log (id) SELECT id FROM referencing")
		}, "INSERT INTO memory.main.log (id) SELECT id FROM \"referencing\""},
		"comments and cte": {func(m *triggerModel) {
			m.Statement = types.StringValue("-- note\nWITH n AS (SELECT 1 AS id) INSERT INTO memory.main.log (id) SELECT id FROM n -- end")
		}, "WITH n AS (SELECT 1 AS id) INSERT INTO memory.main.log (id) SELECT id FROM n"},
	} {
		t.Run(name, func(t *testing.T) {
			db, err := stdsql.Open("duckdb", "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			db.SetMaxOpenConns(1)
			client := &localTableClient{duckDBCatalogClient{db: db}}
			for _, statement := range []string{
				`CREATE TABLE orders (id INTEGER, "odd ""on"" name" VARCHAR)`,
				`CREATE TABLE "Referencing On" (id INTEGER)`,
				`CREATE TABLE log (id INTEGER, note VARCHAR)`,
			} {
				if err := client.Exec(t.Context(), statement); err != nil {
					t.Fatal(err)
				}
			}
			model := triggerTestModel(tc.change)
			var diags diag.Diagnostics
			validateTrigger(model, &diags)
			if diags.HasError() {
				t.Fatal(diags)
			}
			for _, replace := range []bool{false, true} {
				if err := client.Exec(t.Context(), triggerStatement(model, replace)); err != nil {
					t.Fatalf("%s: %v", triggerStatement(model, replace), err)
				}
			}
			live, found, err := readTrigger(t.Context(), client, model)
			if err != nil || !found {
				t.Fatalf("found = %v, error = %v", found, err)
			}
			if live.Statement != tc.statement {
				t.Errorf("statement = %q, want %q", live.Statement, tc.statement)
			}
			got := model
			applyTriggerDefinition(&got, live)
			got.ID = model.ID
			if !got.Timing.Equal(model.Timing) || !got.Event.Equal(model.Event) || !got.Level.Equal(model.Level) ||
				!got.UpdateColumns.Equal(model.UpdateColumns) || !got.OldTable.Equal(model.OldTable) || !got.NewTable.Equal(model.NewTable) {
				t.Errorf("read back %#v, want %#v", got, model)
			}
		})
	}
}

// Each rejected combination is one DuckDB refuses, so plan-time validation
// never blocks a trigger that could be created.
func TestTriggerValidationMatchesDuckDB(t *testing.T) {
	db, err := stdsql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	for _, statement := range []string{"CREATE TABLE orders (id INTEGER)", "CREATE TABLE log (id INTEGER, note VARCHAR)"} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, timing := range triggerTimings {
		for _, event := range triggerEvents {
			for _, level := range triggerLevels {
				for _, extra := range []string{"", "old_table", "new_table", "update_columns", "update_columns new_table"} {
					model := triggerTestModel(func(m *triggerModel) {
						m.Timing, m.Event, m.Level = types.StringValue(timing), types.StringValue(event), types.StringValue(level)
						if level == "row" {
							row := "NEW"
							if event == "delete" {
								row = "OLD"
							}
							m.Statement = types.StringValue("INSERT INTO memory.main.log (id) SELECT " + row + ".id")
						}
						if strings.Contains(extra, "old_table") {
							m.OldTable = types.StringValue("o")
						}
						if strings.Contains(extra, "new_table") {
							m.NewTable = types.StringValue("n")
						}
						if strings.Contains(extra, "update_columns") {
							m.UpdateColumns = stringSetValue([]string{"id"})
						}
					})
					var diags diag.Diagnostics
					validateTrigger(model, &diags)
					_, err := db.Exec(triggerStatement(model, false))
					if diags.HasError() != (err != nil) {
						t.Errorf("%s: validation = %v, DuckDB = %v", triggerStatement(model, false), diags, err)
					}
					if err == nil {
						if _, err := db.Exec("DROP TRIGGER audit ON orders"); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
		}
	}
}

func TestTriggerValidationRejectsUnsafeInput(t *testing.T) {
	for name, change := range map[string]func(*triggerModel){
		"second statement": func(m *triggerModel) { m.Statement = types.StringValue("DELETE FROM a.b.c; DROP TABLE a.b.c") },
		"empty":            func(m *triggerModel) { m.Statement = types.StringValue(" \n") },
		"select":           func(m *triggerModel) { m.Statement = types.StringValue("SELECT 1") },
		"full definition":  func(m *triggerModel) { m.Statement = types.StringValue("CREATE TRIGGER t AFTER INSERT ON a.b.c") },
		"no columns": func(m *triggerModel) {
			m.Event, m.UpdateColumns = types.StringValue("update"), stringSetValue(nil)
		},
		"null column": func(m *triggerModel) {
			m.Event = types.StringValue("update")
			m.UpdateColumns = types.SetValueMust(types.StringType, []attr.Value{types.StringNull()})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var diags diag.Diagnostics
			validateTrigger(triggerTestModel(change), &diags)
			if !diags.HasError() {
				t.Fatal("validation accepted the trigger")
			}
		})
	}
	// Unknown values are checked again at apply time.
	var diags diag.Diagnostics
	validateTrigger(triggerTestModel(func(m *triggerModel) {
		m.Statement, m.Event, m.UpdateColumns = types.StringUnknown(), types.StringUnknown(), types.SetUnknown(types.StringType)
	}), &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
}

func TestParseTriggerSQLRejectsUnknownShape(t *testing.T) {
	for _, definition := range []string{
		"", "CREATE TRIGGER t", "CREATE TRIGGER t AFTER INSERT ON", "CREATE TRIGGER t AFTER INSERT ON a.b.c WHEN (1) DELETE FROM a.b.d",
		"CREATE TRIGGER t AFTER INSERT ON a.b.c REFERENCING NEW ROW AS n FOR EACH ROW DELETE FROM a.b.d", "CREATE TRIGGER t AFTER INSERT ON a.b.c FOR EACH ROW;",
	} {
		if live, err := parseTriggerSQL(definition); err == nil {
			t.Errorf("parseTriggerSQL(%q) = %#v, want an error", definition, live)
		}
	}
}

func TestSameCatalogNames(t *testing.T) {
	if !sameCatalogNames([]string{"ID", "label"}, []string{"Label", "id"}) {
		t.Error("ASCII case must not matter")
	}
	if sameCatalogNames([]string{"id"}, []string{"id", "label"}) || sameCatalogNames([]string{"Ä"}, []string{"ä"}) {
		t.Error("different columns compare equal")
	}
}
