package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

var (
	_ resource.Resource                   = &triggerResource{}
	_ resource.ResourceWithConfigure      = &triggerResource{}
	_ resource.ResourceWithImportState    = &triggerResource{}
	_ resource.ResourceWithModifyPlan     = &triggerResource{}
	_ resource.ResourceWithValidateConfig = &triggerResource{}
)

type triggerResource struct{ baseResource }

type triggerModel struct {
	ID            types.String `tfsdk:"id"`
	Database      types.String `tfsdk:"database"`
	Schema        types.String `tfsdk:"schema"`
	Table         types.String `tfsdk:"table"`
	Name          types.String `tfsdk:"name"`
	Timing        types.String `tfsdk:"timing"`
	Event         types.String `tfsdk:"event"`
	UpdateColumns types.Set    `tfsdk:"update_columns"`
	OldTable      types.String `tfsdk:"old_table"`
	NewTable      types.String `tfsdk:"new_table"`
	Level         types.String `tfsdk:"level"`
	Statement     types.String `tfsdk:"statement"`
}

const triggerServerStatementPrivateKey = "trigger_server_statement_v1"

var (
	triggerTimings = []string{"before", "after"}
	triggerEvents  = []string{"insert", "update", "delete"}
	triggerLevels  = []string{"statement", "row"}
)

func NewTriggerResource() resource.Resource { return &triggerResource{} }

func (r *triggerResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_trigger"
}

func (r *triggerResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: "Manages a trigger on a MotherDuck table. A trigger runs one SQL statement when rows are inserted, updated, or deleted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       identifierID("database", "schema", "table", "name"),
				MarkdownDescription: "Trigger resource ID in `<database>.<schema>.<table>.<trigger>` form.",
			},
			"database": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Database that contains the table. It must be a native MotherDuck database. DuckLake and Iceberg databases do not support triggers. Changing only the letter case updates state in place.",
				PlanModifiers:       databaseIdentifierRequiresReplace(),
				Validators:          sqlIdentifierValidators(),
			},
			"schema": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Schema that contains the table. Changing only the case of ASCII letters updates state in place. Any other change replaces the trigger.",
				PlanModifiers:       catalogIdentifierRequiresReplace(),
				Validators:          sqlIdentifierValidators(),
			},
			"table": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Table whose changes fire the trigger. Views are not supported. Changing only the case of ASCII letters updates state in place. Any other change replaces the trigger.",
				PlanModifiers:       catalogIdentifierRequiresReplace(),
				Validators:          sqlIdentifierValidators(),
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Trigger name, unique for the table. Triggers on the same event fire in case-insensitive alphabetical order of their names. Changing only the case of ASCII letters updates state in place. Any other change replaces the trigger.",
				PlanModifiers:       catalogIdentifierRequiresReplace(),
				Validators:          sqlIdentifierValidators(),
			},
			"timing": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("after"),
				MarkdownDescription: "Whether the trigger runs `before` or `after` the change. Defaults to `after`. `before` cannot be combined with `level = \"row\"`, `old_table`, or `new_table`.",
				Validators:          []validator.String{stringEnumValidator{name: "trigger timing", values: triggerTimings}},
			},
			"event": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Change that fires the trigger: `insert`, `update`, or `delete`. Create one trigger for each event.",
				Validators:          []validator.String{stringEnumValidator{name: "trigger event", values: triggerEvents}},
			},
			"update_columns": schema.SetAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Columns that limit an `update` trigger to statements that set at least one of them. Omit it to fire on every update. It cannot be combined with `old_table` or `new_table`.",
			},
			"old_table": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Name under which `statement` reads the affected rows as they were before the change. Requires `timing = \"after\"`, `level = \"statement\"`, and the `update` or `delete` event.",
				Validators:          sqlIdentifierValidators(),
			},
			"new_table": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Name under which `statement` reads the affected rows as they are after the change. Requires `timing = \"after\"`, `level = \"statement\"`, and the `insert` or `update` event.",
				Validators:          sqlIdentifierValidators(),
			},
			"level": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("statement"),
				MarkdownDescription: "Whether the trigger runs once for each `statement`, even when it affects no rows, or once for each affected `row`. Defaults to `statement`. A `row` trigger reads the row as `NEW` for inserts or `OLD` for deletes, and does not support updates.",
				Validators:          []validator.String{stringEnumValidator{name: "trigger level", values: triggerLevels}},
			},
			"statement": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Single `INSERT`, `UPDATE`, `DELETE`, or `MERGE` statement to run, optionally starting with `WITH`. Name every table as `database.schema.table`, in the same database as the trigger. Semicolons are rejected, including inside string literals. Use `chr(59)` for a literal semicolon.",
			},
		},
	}
}

func (r *triggerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config triggerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateTrigger(config, &resp.Diagnostics)
}

// validateTrigger checks the statement and the combinations DuckDB rejects.
// It runs at plan time on known values and again before every write, because
// duckdb-go executes multi-statement strings and a value unknown at plan time
// would otherwise bypass the plan-time check.
func validateTrigger(model triggerModel, diags *diag.Diagnostics) {
	const summary = "Invalid MotherDuck trigger"
	if !model.Statement.IsNull() && !model.Statement.IsUnknown() {
		validateTriggerStatement(model.Statement.ValueString(), diags)
	}

	timing, event, level := model.Timing.ValueString(), model.Event.ValueString(), model.Level.ValueString()
	hasColumns := !model.UpdateColumns.IsNull() && !model.UpdateColumns.IsUnknown()
	if hasColumns {
		elements := model.UpdateColumns.Elements()
		if len(elements) == 0 {
			diags.AddAttributeError(path.Root("update_columns"), summary, "`update_columns` must name at least one column. Omit it to fire on every update.")
		}
		for _, element := range elements {
			if value, ok := element.(types.String); ok && (value.IsNull() || (!value.IsUnknown() && strings.TrimSpace(value.ValueString()) == "")) {
				diags.AddAttributeError(path.Root("update_columns"), summary, "`update_columns` must not contain null or empty names.")
				break
			}
		}
		if event != "" && event != "update" {
			diags.AddAttributeError(path.Root("update_columns"), summary, "`update_columns` requires `event = \"update\"`.")
		}
	}

	for _, transition := range []struct {
		name          string
		value         types.String
		excludedEvent string
	}{
		{"old_table", model.OldTable, "insert"},
		{"new_table", model.NewTable, "delete"},
	} {
		if transition.value.IsNull() || transition.value.IsUnknown() {
			continue
		}
		attribute := path.Root(transition.name)
		if event == transition.excludedEvent {
			diags.AddAttributeError(attribute, summary, fmt.Sprintf("`%s` is not available for `event = %q`.", transition.name, event))
		}
		if timing == "before" {
			diags.AddAttributeError(attribute, summary, fmt.Sprintf("`%s` requires `timing = \"after\"`.", transition.name))
		}
		if level == "row" {
			diags.AddAttributeError(attribute, summary, fmt.Sprintf("`%s` requires `level = \"statement\"`. A row trigger reads the row as `NEW` or `OLD` instead.", transition.name))
		}
		if hasColumns {
			diags.AddAttributeError(attribute, summary, fmt.Sprintf("`%s` cannot be combined with `update_columns`.", transition.name))
		}
	}

	if level == "row" {
		if timing == "before" {
			diags.AddAttributeError(path.Root("level"), summary, "`level = \"row\"` requires `timing = \"after\"`.")
		}
		if event == "update" {
			diags.AddAttributeError(path.Root("level"), summary, "`level = \"row\"` does not support `event = \"update\"`. Use `level = \"statement\"` with `old_table` and `new_table`.")
		}
	}
}

func validateTriggerStatement(statement string, diags *diag.Diagnostics) {
	const summary = "Invalid MotherDuck trigger statement"
	trimmed := strings.TrimSpace(statement)
	if trimmed == "" {
		diags.AddAttributeError(path.Root("statement"), summary, "Trigger statements must not be empty.")
		return
	}
	if strings.Contains(statement, ";") {
		diags.AddAttributeError(path.Root("statement"), summary, "A trigger runs a single statement, which must not contain semicolons. Remove the trailing semicolon, and use chr(59) for a literal one.")
	}
	end := strings.IndexFunc(trimmed, func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < 'A' || char > 'Z')
	})
	if end < 0 {
		end = len(trimmed)
	}
	// A statement can start with a comment, which the server parses.
	if keyword := strings.ToUpper(trimmed[:end]); keyword != "" && !slices.Contains([]string{"INSERT", "UPDATE", "DELETE", "MERGE", "WITH"}, keyword) {
		diags.AddAttributeError(path.Root("statement"), summary, "A trigger runs an INSERT, UPDATE, DELETE, or MERGE statement, optionally starting with WITH. This statement starts with "+keyword+". Supply only the triggered statement, without CREATE TRIGGER.")
	}
}

func (r *triggerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan triggerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.write(ctx, &plan, resp.Private, false, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *triggerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	var state triggerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	live, found, err := readTrigger(ctx, client, state)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read MotherDuck trigger", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	stored, ok := loadTriggerServerStatement(ctx, req.Private, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// MotherDuck reformats the statement, so compare what it stores now with
	// what it stored after the last write. Keep that baseline paired with the
	// statement in state, because a refresh-only apply can persist drift
	// without running Update.
	if !ok || stored != live.Statement {
		state.Statement = types.StringValue(live.Statement)
		storeTriggerServerStatement(ctx, resp.Private, live.Statement, &resp.Diagnostics)
	}
	applyTriggerDefinition(&state, live)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *triggerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state triggerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Timing.Equal(state.Timing) && plan.Event.Equal(state.Event) && plan.UpdateColumns.Equal(state.UpdateColumns) &&
		plan.OldTable.Equal(state.OldTable) && plan.NewTable.Equal(state.NewTable) &&
		plan.Level.Equal(state.Level) && plan.Statement.Equal(state.Statement) {
		// Only the letter case of an identifier changed. The trigger is the
		// same object, so record the new spelling without running SQL.
		plan.ID = types.StringValue(triggerID(plan))
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	if r.write(ctx, &plan, resp.Private, true, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *triggerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	var state triggerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	database, schemaName, table := state.Database.ValueString(), state.Schema.ValueString(), state.Table.ValueString()
	if err := client.AttachDatabase(ctx, database); err != nil {
		if missingAttachTarget(err, database) {
			return
		}
		resp.Diagnostics.AddError("Unable to attach MotherDuck database", err.Error())
		return
	}
	query := "DROP TRIGGER IF EXISTS " + sqlbuild.QuoteIdentifier(state.Name.ValueString()) + " ON " + sqlbuild.QuoteQualifiedIdentifier(database, schemaName, table)
	err := retry.SQL(ctx, func() error { return client.Exec(ctx, query) })
	// IF EXISTS covers the trigger but not its table. Dropping the table also
	// drops its triggers, so a missing table means the trigger is gone.
	if err != nil && !isNotFoundFor(err, table, schemaName) && !isDatabaseGone(err, database) {
		resp.Diagnostics.AddError("Unable to drop MotherDuck trigger", err.Error())
	}
}

func (r *triggerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, ok := splitSQLImportID(req.ID, ".", 4, "`<database>.<schema>.<table>.<trigger>`", &resp.Diagnostics)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	for i, name := range []string{"database", "schema", "table", "name"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), parts[i])...)
	}
}

// write creates the trigger, or replaces its definition when replace is true,
// and reports whether the trigger was written. Create uses plain CREATE
// TRIGGER so an existing trigger that Terraform does not manage is reported as
// a conflict instead of being silently overwritten. CREATE OR REPLACE swaps
// the definition atomically, so no write misses the trigger during an update.
func (r *triggerResource) write(ctx context.Context, plan *triggerModel, private privateState, replace bool, diags *diag.Diagnostics) bool {
	client := r.sql(ctx, diags)
	if client == nil {
		return false
	}
	validateTrigger(*plan, diags)
	if diags.HasError() {
		return false
	}
	if err := client.AttachDatabase(ctx, plan.Database.ValueString()); err != nil {
		diags.AddError("Unable to attach MotherDuck database", attachErrorDetail(err, plan.Database.ValueString()))
		return false
	}
	query := triggerStatement(*plan, replace)
	exec := func() error { return client.Exec(ctx, query) }
	id := triggerID(*plan)
	var err error
	if replace {
		// CREATE OR REPLACE is idempotent, so a transient failure can be
		// retried. A repeated plain CREATE would report a conflict.
		err = retry.SQL(ctx, exec)
	} else {
		err = exec()
	}
	if err != nil {
		summary := "Unable to create MotherDuck trigger"
		if replace {
			summary = "Unable to update MotherDuck trigger"
		}
		diags.AddError(summary, createErrorDetail(err, err.Error(), "trigger", id))
		return false
	}
	plan.ID = types.StringValue(id)
	// The trigger exists from here on. A failed read is a warning, because an
	// error would taint the resource, and writes between the drop and the
	// create of a replacement would not fire the trigger.
	const readSummary = "Unable to read MotherDuck trigger"
	const readDetail = "The trigger was written, but reading it back failed. The next plan can show an update of `statement` to the same value, which is safe to apply."
	live, found, err := readTrigger(ctx, client, *plan)
	switch {
	case err != nil:
		diags.AddWarning(readSummary, readDetail+"\n\n"+err.Error())
	case !found:
		diags.AddWarning(readSummary, readDetail+"\n\nduckdb_triggers() did not list the trigger.")
	default:
		storeTriggerServerStatement(ctx, private, live.Statement, diags)
	}
	return true
}

func triggerID(model triggerModel) string {
	return qualifiedObjectID(model.Database.ValueString(), model.Schema.ValueString(), model.Table.ValueString()) + "." + model.Name.ValueString()
}

// triggerStatement builds the CREATE TRIGGER statement from a validated model.
func triggerStatement(model triggerModel, replace bool) string {
	var query strings.Builder
	query.WriteString("CREATE ")
	if replace {
		query.WriteString("OR REPLACE ")
	}
	query.WriteString("TRIGGER " + sqlbuild.QuoteIdentifier(model.Name.ValueString()))
	query.WriteString(" " + strings.ToUpper(model.Timing.ValueString()) + " " + strings.ToUpper(model.Event.ValueString()))
	if columns, ok := knownStrings(model.UpdateColumns.Elements(), model.UpdateColumns.IsNull() || model.UpdateColumns.IsUnknown()); ok {
		slices.Sort(columns)
		for i, column := range columns {
			columns[i] = sqlbuild.QuoteIdentifier(column)
		}
		query.WriteString(" OF " + strings.Join(columns, ", "))
	}
	query.WriteString(" ON " + sqlbuild.QuoteQualifiedIdentifier(model.Database.ValueString(), model.Schema.ValueString(), model.Table.ValueString()))
	if !model.OldTable.IsNull() || !model.NewTable.IsNull() {
		query.WriteString(" REFERENCING")
		if !model.OldTable.IsNull() {
			query.WriteString(" OLD TABLE AS " + sqlbuild.QuoteIdentifier(model.OldTable.ValueString()))
		}
		if !model.NewTable.IsNull() {
			query.WriteString(" NEW TABLE AS " + sqlbuild.QuoteIdentifier(model.NewTable.ValueString()))
		}
	}
	query.WriteString(" FOR EACH " + strings.ToUpper(model.Level.ValueString()) + "\n" + model.Statement.ValueString())
	return query.String()
}

// liveTrigger is a trigger as MotherDuck reports it.
type liveTrigger struct {
	Timing        string
	Event         string
	Level         string
	UpdateColumns []string
	OldTable      string
	NewTable      string
	Statement     string
}

func readTrigger(ctx context.Context, client providerctx.SQLClient, model triggerModel) (liveTrigger, bool, error) {
	database, schemaName, table, name := model.Database.ValueString(), model.Schema.ValueString(), model.Table.ValueString(), model.Name.ValueString()
	var rows []struct {
		Database string   `json:"database_name"`
		Schema   string   `json:"schema_name"`
		Table    string   `json:"table_name"`
		Name     string   `json:"trigger_name"`
		Timing   string   `json:"action_timing"`
		Event    string   `json:"event_manipulation"`
		Columns  []string `json:"columns"`
		Level    string   `json:"for_each"`
		SQL      string   `json:"sql"`
	}
	err := retry.SQL(ctx, func() error {
		rows = nil
		if err := client.AttachDatabase(ctx, database); err != nil {
			if missingAttachTarget(err, database) {
				return nil
			}
			return err
		}
		rowsJSON, err := client.QueryRowsJSON(ctx,
			`SELECT database_name, schema_name, table_name, trigger_name, action_timing, event_manipulation, columns, for_each, sql FROM duckdb_triggers() WHERE lower(database_name) = lower(?) AND lower(schema_name) = lower(?) AND lower(table_name) = lower(?) AND lower(trigger_name) = lower(?)`,
			database, schemaName, table, name)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(rowsJSON), &rows); err != nil {
			return fmt.Errorf("decode duckdb_triggers() rows: %w", err)
		}
		return nil
	})
	if err != nil {
		return liveTrigger{}, false, err
	}
	keys := make([][]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, []string{row.Database, row.Schema, row.Table, row.Name})
	}
	match := matchCatalogRow(keys, database, schemaName, table, name)
	if match < 0 {
		return liveTrigger{}, false, nil
	}
	row := rows[match]
	live, err := parseTriggerSQL(row.SQL)
	if err != nil {
		return liveTrigger{}, false, err
	}
	live.Timing = strings.ToLower(row.Timing)
	live.Event = strings.ToLower(row.Event)
	live.Level = strings.ToLower(row.Level)
	live.UpdateColumns = row.Columns
	return live, true, nil
}

// applyTriggerDefinition copies everything except the statement into the
// model. Names keep the configured spelling when DuckDB treats it as equal.
func applyTriggerDefinition(model *triggerModel, live liveTrigger) {
	model.ID = types.StringValue(triggerID(*model))
	model.Timing = types.StringValue(live.Timing)
	model.Event = types.StringValue(live.Event)
	model.Level = types.StringValue(live.Level)
	model.OldTable = transitionTableValue(model.OldTable, live.OldTable)
	model.NewTable = transitionTableValue(model.NewTable, live.NewTable)

	current, _ := knownStrings(model.UpdateColumns.Elements(), model.UpdateColumns.IsNull() || model.UpdateColumns.IsUnknown())
	switch {
	case len(live.UpdateColumns) == 0:
		model.UpdateColumns = types.SetNull(types.StringType)
	case !sameCatalogNames(current, live.UpdateColumns):
		model.UpdateColumns = stringSetValue(live.UpdateColumns)
	}
}

func transitionTableValue(current types.String, live string) types.String {
	if live == "" {
		return types.StringNull()
	}
	if catalogNamesEqual(current.ValueString(), live) {
		return current
	}
	return types.StringValue(live)
}

// sameCatalogNames reports whether both lists name the same columns.
func sameCatalogNames(left, right []string) bool {
	covers := func(names, others []string) bool {
		for _, name := range names {
			if !slices.ContainsFunc(others, func(other string) bool { return catalogNamesEqual(name, other) }) {
				return false
			}
		}
		return true
	}
	return covers(left, right) && covers(right, left)
}

// parseTriggerSQL reads the transition table names and the triggered
// statement from the definition in duckdb_triggers(), which reports them in no
// other column. DuckDB renders the definition as
//
//	CREATE TRIGGER name AFTER UPDATE [OF a, b] ON db.schema.table
//	[REFERENCING [NEW TABLE AS n] [OLD TABLE AS o]] FOR EACH STATEMENT ...;
//
// ON is a reserved word, so DuckDB quotes a name spelled that way and the
// first bare ON introduces the table.
func parseTriggerSQL(definition string) (liveTrigger, error) {
	var live liveTrigger
	malformed := fmt.Errorf("MotherDuck returned a trigger definition that this provider version cannot parse: %s", definition)
	rest := definition
	next := func() string {
		var word string
		word, rest = nextSQLWord(rest)
		return word
	}
	for {
		word := next()
		if word == "" {
			return live, malformed
		}
		if strings.EqualFold(word, "ON") {
			break
		}
	}
	if next() == "" {
		return live, malformed
	}
	word := next()
	if strings.EqualFold(word, "REFERENCING") {
		for word = next(); strings.EqualFold(word, "OLD") || strings.EqualFold(word, "NEW"); word = next() {
			if !strings.EqualFold(next(), "TABLE") || !strings.EqualFold(next(), "AS") {
				return live, malformed
			}
			name := unquoteSQLIdentifier(next())
			if strings.EqualFold(word, "OLD") {
				live.OldTable = name
			} else {
				live.NewTable = name
			}
		}
	}
	if !strings.EqualFold(word, "FOR") || !strings.EqualFold(next(), "EACH") || next() == "" {
		return live, malformed
	}
	live.Statement = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), ";"))
	if live.Statement == "" {
		return live, malformed
	}
	return live, nil
}

// nextSQLWord returns the text up to the next whitespace outside a quoted
// identifier, and the remainder. A doubled quote closes and reopens the
// identifier, so it needs no special case.
func nextSQLWord(text string) (string, string) {
	start := 0
	for start < len(text) && isSQLSpace(text[start]) {
		start++
	}
	quoted := false
	for i := start; i < len(text); i++ {
		switch {
		case text[i] == '"':
			quoted = !quoted
		case !quoted && isSQLSpace(text[i]):
			return text[start:i], text[i:]
		}
	}
	return text[start:], ""
}

func unquoteSQLIdentifier(word string) string {
	if len(word) >= 2 && word[0] == '"' && word[len(word)-1] == '"' {
		return strings.ReplaceAll(word[1:len(word)-1], `""`, `"`)
	}
	return word
}

func storeTriggerServerStatement(ctx context.Context, private privateState, statement string, diags *diag.Diagnostics) {
	if private == nil {
		return
	}
	data, err := json.Marshal(statement)
	if err != nil {
		diags.AddError("Unable to encode MotherDuck trigger private state", err.Error())
		return
	}
	diags.Append(private.SetKey(ctx, triggerServerStatementPrivateKey, data)...)
}

func loadTriggerServerStatement(ctx context.Context, private privateState, diags *diag.Diagnostics) (string, bool) {
	if private == nil {
		return "", false
	}
	data, privateDiags := private.GetKey(ctx, triggerServerStatementPrivateKey)
	diags.Append(privateDiags...)
	if privateDiags.HasError() || len(data) == 0 {
		return "", false
	}
	var statement string
	if err := json.Unmarshal(data, &statement); err != nil {
		diags.AddError("Unable to decode MotherDuck trigger private state", err.Error())
		return "", false
	}
	return statement, true
}
