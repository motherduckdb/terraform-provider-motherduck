package resources

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlcatalog"
)

type secretResource struct{ baseResource }

type secretModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Type           types.String `tfsdk:"type"`
	SecretProvider types.String `tfsdk:"secret_provider"`
	Params         types.Map    `tfsdk:"params"`
	FlightParams   types.Map    `tfsdk:"flight_params"`
	Storage        types.String `tfsdk:"storage"`
	Scope          types.String `tfsdk:"scope"`
	SecretSQL      types.String `tfsdk:"secret_sql"`
	// Write-only arguments are null in plan and state. Their values are read
	// from the configuration when the secret is written.
	ParamsWO        types.Map   `tfsdk:"params_wo"`
	FlightParamsWO  types.Map   `tfsdk:"flight_params_wo"`
	ParamsWOVersion types.Int64 `tfsdk:"params_wo_version"`
}

func NewSecretResource() resource.Resource { return &secretResource{} }

func (r *secretResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_secret"
}

func (r *secretResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: "Manages a persistent MotherDuck secret. Secret values are write-only and redacted by MotherDuck.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       identifierID("name"),
				MarkdownDescription: "Secret resource ID. This is the secret name.",
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Secret name of at most 255 characters. MotherDuck ignores the case of ASCII letters in secret names, so changing only the case of ASCII letters updates the secret in place. Any other change, including the case of a non-ASCII letter such as `Ä`, names a different secret and replaces it.",
				PlanModifiers:       catalogIdentifierRequiresReplace(),
				Validators:          secretNameValidators(),
			},
			"type": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "DuckDB secret type, such as `s3`, or `flights` for a secret that Flights read as environment variables.",
				Validators:          sqlBareWordValidators(),
			},
			"secret_provider": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Optional DuckDB secret provider.",
				Validators:          sqlBareWordValidators(),
			},
			"params": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Sensitive secret parameters inserted into the CREATE SECRET statement. Not valid for `flights` secrets, which use `flight_params`.",
			},
			"flight_params": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Sensitive key and value pairs of a `flights` secret, sent as `PARAMS MAP {...}`. Required when `type = \"flights\"` unless `secret_sql` supplies `PARAMS`, and only valid for that type. A Flight that attaches the secret receives each pair as the environment variables `<key>` and `<secret name>_<key>`. MotherDuck redacts the values on read, so import cannot recover them.",
			},
			"params_wo": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				WriteOnly:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Write-only form of `params`. Terraform sends the values to MotherDuck and stores them in neither the plan nor the state. Requires Terraform 1.11 or later. Cannot be combined with `params`, and requires `params_wo_version`.",
			},
			"flight_params_wo": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				WriteOnly:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Write-only form of `flight_params`. Terraform sends the values to MotherDuck and stores them in neither the plan nor the state. Requires Terraform 1.11 or later. Cannot be combined with `flight_params`, and requires `params_wo_version`.",
			},
			"params_wo_version": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Version of the write-only values. Terraform cannot detect a change in `params_wo` or `flight_params_wo` because it does not store them, so change this number to write new values to MotherDuck.",
			},
			"storage": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Secret storage backend reported by DuckDB.",
			},
			"scope": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Secret scope reported by DuckDB.",
			},
			"secret_sql": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "Optional raw secret body entries, for advanced provider-specific clauses. Values are inserted inside the CREATE SECRET parentheses after TYPE/PROVIDER.",
			},
		},
	}
}

func (r *secretResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config secretModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateSecretConfig(config, &resp.Diagnostics)
}

func (r *secretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.writeSecret(ctx, req.Plan, secretConfig(req.Config), &resp.State, false, &resp.Diagnostics)
}

func (r *secretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state secretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found := r.readSecret(ctx, &state, &resp.Diagnostics)
	if !found && !resp.Diagnostics.HasError() {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *secretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.writeSecret(ctx, req.Plan, secretConfig(req.Config), &resp.State, true, &resp.Diagnostics)
}

func (r *secretResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.warnMissingSQLToken(req, resp)
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var config, state secretModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	desiredScope, ok := desiredSecretScopeFromParams(config.Params)
	if !ok {
		desiredScope, ok = desiredSecretScopeFromParams(config.ParamsWO)
	}
	if !ok || state.Scope.IsNull() || state.Scope.IsUnknown() {
		return
	}
	// The live scope is DuckDB's rendering of the scope list, whose quoting
	// and escaping depend on the value. Render the configured scope with the
	// same cast instead of predicting it, so an unchanged scope plans no diff.
	var clientDiags diag.Diagnostics
	client := r.sql(ctx, &clientDiags)
	if client == nil {
		return
	}
	rendered, err := renderSecretScope(ctx, client, desiredScope)
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(path.Root("scope"), "Unable to compare MotherDuck secret scope",
			"The provider could not render the configured scope to compare it with the live secret, so this plan does not detect a changed scope. "+err.Error())
		return
	}
	if state.Scope.ValueString() != rendered {
		// Plan the scope as unknown so the update reads back what DuckDB
		// reports instead of a predicted value that could differ.
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("scope"), types.StringUnknown())...)
	}
}

// scopeListCastQuery renders a scope the way duckdb_secrets() reports it,
// as a one-element list cast to VARCHAR.
const scopeListCastQuery = "SELECT [?::VARCHAR]::VARCHAR"

func renderSecretScope(ctx context.Context, client scalarStringer, scope string) (string, error) {
	return client.ScalarString(ctx, scopeListCastQuery, scope)
}

func (r *secretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	var state secretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	query := "DROP SECRET IF EXISTS " + sqlbuild.QuoteIdentifier(state.Name.ValueString()) + " FROM motherduck"
	if err := retry.SQL(ctx, func() error { return client.Exec(ctx, query) }); err != nil && !isSecretAlreadyDropped(err, state.Name.ValueString()) {
		resp.Diagnostics.AddError("Unable to drop MotherDuck secret", err.Error())
	}
}

// isSecretAlreadyDropped treats a missing secret as deleted. DuckDB reports a
// missing secret as invalid input ("Failed to remove non-existent secret"),
// not as a catalog error, and some storage backends report it even with IF
// EXISTS.
func isSecretAlreadyDropped(err error, name string) bool {
	if missingCatalogObject(err, "secret", name) {
		return true
	}
	message := strings.TrimSuffix(withoutSQLContext(err.Error()), "!")
	const absent = "Invalid Input Error: Failed to remove non-existent secret"
	return message == absent ||
		catalogNamesEqual(message, absent+" with name "+sqlbuild.QuoteIdentifier(name)) ||
		catalogNamesEqual(message, absent+" with name "+sqlbuild.StringLiteral(name))
}

func (r *secretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleSQLIdentifier(ctx, req.ID, path.Root("name"), resp)
}

// configAttributeGetter matches *tfsdk.Config, the only place write-only
// values exist.
type configAttributeGetter interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}

// secretConfig returns the configuration as a write-only value source, or
// nil for a request built without one.
func secretConfig(config tfsdk.Config) configAttributeGetter {
	if config.Schema == nil {
		return nil
	}
	return &config
}

func (r *secretResource) createSecret(ctx context.Context, getter stateGetter, setter stateSetter, replace bool, diags *diag.Diagnostics) {
	r.writeSecret(ctx, getter, nil, setter, replace, diags)
}

// writeSecret creates or replaces the secret. config supplies the write-only
// values, which the plan never carries. It is nil when the caller has none.
func (r *secretResource) writeSecret(ctx context.Context, getter stateGetter, config configAttributeGetter, setter stateSetter, replace bool, diags *diag.Diagnostics) {
	client := r.sql(ctx, diags)
	if client == nil {
		return
	}
	var plan secretModel
	diags.Append(getter.Get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	paramsValue, flightParamsValue := plan.Params, plan.FlightParams
	if config != nil {
		var paramsWO, flightParamsWO types.Map
		diags.Append(config.GetAttribute(ctx, path.Root("params_wo"), &paramsWO)...)
		diags.Append(config.GetAttribute(ctx, path.Root("flight_params_wo"), &flightParamsWO)...)
		if diags.HasError() {
			return
		}
		// Re-check on the resolved configuration, because values unknown at
		// plan time skipped the plan-time checks.
		validateSecretWriteOnly(plan.Params, paramsWO, plan.FlightParams, flightParamsWO, plan.ParamsWOVersion, diags)
		if diags.HasError() {
			return
		}
		if !paramsWO.IsNull() {
			paramsValue = paramsWO
		}
		if !flightParamsWO.IsNull() {
			flightParamsValue = flightParamsWO
		}
	}
	paramsName, flightParamsName := "params", "flight_params"
	if plan.Params.IsNull() && !paramsValue.IsNull() {
		paramsName = "params_wo"
	}
	if plan.FlightParams.IsNull() && !flightParamsValue.IsNull() {
		flightParamsName = "flight_params_wo"
	}
	validateSecretParamsNotNull(paramsName, paramsValue, "Invalid MotherDuck secret parameter", diags)
	validateSecretParamsNotNull(flightParamsName, flightParamsValue, "Invalid MotherDuck Flights secret parameter", diags)
	if diags.HasError() {
		return
	}
	params := map[string]string{}
	if !paramsValue.IsNull() {
		diags.Append(paramsValue.ElementsAs(ctx, &params, false)...)
	}
	var flightParams map[string]string
	if !flightParamsValue.IsNull() {
		flightParams = map[string]string{}
		diags.Append(flightParamsValue.ElementsAs(ctx, &flightParams, false)...)
	}
	if diags.HasError() {
		return
	}
	validateFlightSecretValues(flightSecretValues{
		Type:              plan.Type.ValueString(),
		HasParams:         len(params) > 0,
		HasRawSQL:         strings.TrimSpace(plan.SecretSQL.ValueString()) != "",
		HasFlightParams:   flightParams != nil,
		FlightParamsKnown: flightParams != nil,
		FlightParamKeys:   slices.Sorted(maps.Keys(flightParams)),
	}, diags)
	paramKeys := slices.Sorted(maps.Keys(params))
	// Re-validate on the resolved plan: values unknown at plan time skipped the
	// plan-time checks, and everything below is spliced into raw SQL.
	validateSecretValues(secretValidationValues{
		Type:      plan.Type.ValueString(),
		Provider:  plan.SecretProvider.ValueString(),
		ParamKeys: paramKeys,
		RawSQL:    plan.SecretSQL.ValueString(),
	}, diags)
	if diags.HasError() {
		return
	}
	entries := []string{"TYPE " + strings.ToUpper(plan.Type.ValueString())}
	if !plan.SecretProvider.IsNull() && plan.SecretProvider.ValueString() != "" {
		entries = append(entries, "PROVIDER "+strings.ToUpper(plan.SecretProvider.ValueString()))
	}
	for _, key := range paramKeys {
		entries = append(entries, strings.ToUpper(key)+" "+sqlbuild.StringLiteral(params[key]))
	}
	if flightParams != nil {
		entries = append(entries, "PARAMS "+sqlbuild.MapLiteral(flightParams))
	}
	if !plan.SecretSQL.IsNull() && strings.TrimSpace(plan.SecretSQL.ValueString()) != "" {
		entries = append(entries, strings.TrimSpace(plan.SecretSQL.ValueString()))
	}
	createKeyword := "CREATE SECRET"
	if replace {
		createKeyword = "CREATE OR REPLACE SECRET"
	}
	query := fmt.Sprintf("%s %s IN MOTHERDUCK (%s)", createKeyword, sqlbuild.QuoteIdentifier(plan.Name.ValueString()), strings.Join(entries, ", "))
	if err := client.Exec(ctx, query); err != nil {
		diags.AddError("Unable to create MotherDuck secret", createErrorDetail(err, secretWriteDiagnostic(err), "secret", plan.Name.ValueString()))
		return
	}
	// Save the created identity before the catalog readback so a readback
	// failure leaves a tainted resource that Terraform can destroy instead of
	// an untracked remote secret.
	prepareSecretCreateState(&plan)
	diags.Append(setter.Set(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	found := r.readSecret(ctx, &plan, diags)
	if !found && !diags.HasError() {
		diags.AddError("Unable to read MotherDuck secret", "Secret was created but was not visible in duckdb_secrets().")
		return
	}
	diags.Append(setter.Set(ctx, &plan)...)
}

// prepareSecretCreateState replaces unknown computed values with nulls so the
// state saved before readback is fully known.
func prepareSecretCreateState(model *secretModel) {
	model.ID = types.StringValue(model.Name.ValueString())
	model.SecretProvider = knownString(model.SecretProvider)
	model.Storage = knownString(model.Storage)
	model.Scope = knownString(model.Scope)
}

func (r *secretResource) readSecret(ctx context.Context, model *secretModel, diags *diag.Diagnostics) bool {
	client := r.sql(ctx, diags)
	if client == nil {
		return false
	}
	var secretType, provider, storage, scope stdsql.NullString
	err := retry.SQL(ctx, func() error {
		// The stored spelling can differ from the configured one in the case
		// of ASCII letters. DuckDB 1.5 lowered them, even in a quoted name. State
		// keeps the configured spelling.
		query, args := sqlcatalog.SecretByName("type, provider, storage, scope::VARCHAR", model.Name.ValueString())
		return client.QueryRow(ctx, query, args...).Scan(&secretType, &provider, &storage, &scope)
	})
	if errors.Is(err, stdsql.ErrNoRows) {
		return false
	}
	if err != nil {
		diags.AddError("Unable to read MotherDuck secret", err.Error())
		return false
	}
	model.ID = types.StringValue(model.Name.ValueString())
	model.Type = lowerNullString(secretType)
	model.SecretProvider = lowerNullString(provider)
	model.Storage = nullString(storage)
	model.Scope = nullString(scope)
	return true
}

// validateSecretConfig runs the shared secret checks on the values known at
// plan time. `type` and `secret_provider` are covered by their attribute
// validators at plan time, so only params and secret_sql are checked here.
func validateSecretConfig(config secretModel, diags *diag.Diagnostics) {
	validateSecretWriteOnly(config.Params, config.ParamsWO, config.FlightParams, config.FlightParamsWO, config.ParamsWOVersion, diags)
	// The write-only arguments carry the same content as their stored
	// forms, so the remaining checks read whichever one is set.
	paramsName, flightParamsName := "params", "flight_params"
	if config.Params.IsNull() && !config.ParamsWO.IsNull() {
		config.Params, paramsName = config.ParamsWO, "params_wo"
	}
	if config.FlightParams.IsNull() && !config.FlightParamsWO.IsNull() {
		config.FlightParams, flightParamsName = config.FlightParamsWO, "flight_params_wo"
	}
	validateSecretParamsNotNull(paramsName, config.Params, "Invalid MotherDuck secret parameter", diags)
	validateSecretParamsNotNull(flightParamsName, config.FlightParams, "Invalid MotherDuck Flights secret parameter", diags)
	values := secretValidationValues{}
	if !config.Params.IsNull() && !config.Params.IsUnknown() {
		values.ParamKeys = slices.Sorted(maps.Keys(config.Params.Elements()))
	}
	if !config.SecretSQL.IsNull() && !config.SecretSQL.IsUnknown() {
		values.RawSQL = config.SecretSQL.ValueString()
	}
	validateSecretValues(values, diags)
	validateFlightSecretConfig(config, diags)
}

// validateSecretParamsNotNull rejects null values, which cannot be written to
// CREATE SECRET. The diagnostic names the argument the user set.
func validateSecretParamsNotNull(argument string, params types.Map, summary string, diags *diag.Diagnostics) {
	elements := params.Elements()
	for _, key := range slices.Sorted(maps.Keys(elements)) {
		if elements[key].IsNull() {
			diags.AddAttributeError(path.Root(argument).AtMapKey(key), summary, fmt.Sprintf("Values in `%s` must not be null. Remove the entry to leave the parameter unset.", argument))
		}
	}
}

// validateSecretWriteOnly checks the write-only arguments against their
// stored forms. A write-only value and its stored form cannot both be set,
// and a write-only value needs params_wo_version, the only signal Terraform
// has that the value changed.
func validateSecretWriteOnly(params, paramsWO, flightParams, flightParamsWO types.Map, version types.Int64, diags *diag.Diagnostics) {
	// A value that depends on a variable is unknown during validation and can
	// still resolve to null, so only known values decide a conflict.
	isSet := func(value types.Map) bool { return !value.IsNull() && !value.IsUnknown() }
	if isSet(params) && isSet(paramsWO) {
		diags.AddAttributeError(path.Root("params_wo"), "Conflicting MotherDuck secret parameters", "Set either `params` or `params_wo`, not both. `params_wo` keeps the values out of Terraform state.")
	}
	if isSet(flightParams) && isSet(flightParamsWO) {
		diags.AddAttributeError(path.Root("flight_params_wo"), "Conflicting MotherDuck secret parameters", "Set either `flight_params` or `flight_params_wo`, not both. `flight_params_wo` keeps the values out of Terraform state.")
	}
	if paramsWO.IsUnknown() || flightParamsWO.IsUnknown() || version.IsUnknown() {
		return
	}
	usesWriteOnly := isSet(paramsWO) || isSet(flightParamsWO)
	if usesWriteOnly && version.IsNull() {
		diags.AddAttributeError(path.Root("params_wo_version"), "Missing MotherDuck secret write-only version", "`params_wo` and `flight_params_wo` require `params_wo_version`. Terraform does not store write-only values, so it writes new values to MotherDuck only when this number changes.")
	}
	if !usesWriteOnly && !version.IsNull() {
		diags.AddAttributeError(path.Root("params_wo_version"), "Unused MotherDuck secret write-only version", "`params_wo_version` has an effect only with `params_wo` or `flight_params_wo`. Remove it, or move the secret values to a write-only argument.")
	}
}

// flightReservedParamNames are Flight run parameters that MotherDuck sets
// itself. A FLIGHTS secret key with one of these names is exposed to the run
// only under its <secret name>_<key> alias, and a Flight config key with one
// of these names is rejected. MOTHERDUCK_HOST carries the API host of the
// region the run executes in.
var flightReservedParamNames = []string{"MOTHERDUCK_TOKEN", "MOTHERDUCK_FLIGHTS_RUN", "MOTHERDUCK_FLIGHT_ID", "MOTHERDUCK_FLIGHT_RUN_ID", "MOTHERDUCK_HOST"}

// flightSecretValues carries the fields that decide whether a FLIGHTS secret
// is well formed. An empty Type means the type is not known yet.
type flightSecretValues struct {
	Type            string
	HasParams       bool
	HasRawSQL       bool
	HasFlightParams bool
	// FlightParamsKnown is true when flight_params is set and its keys are
	// known, so an empty map can be told apart from an unknown one.
	FlightParamsKnown bool
	FlightParamKeys   []string // sorted, so diagnostics are deterministic
}

func validateFlightSecretConfig(config secretModel, diags *diag.Diagnostics) {
	values := flightSecretValues{
		HasParams:       !config.Params.IsNull() && (config.Params.IsUnknown() || len(config.Params.Elements()) > 0),
		HasRawSQL:       config.SecretSQL.IsUnknown() || strings.TrimSpace(config.SecretSQL.ValueString()) != "",
		HasFlightParams: !config.FlightParams.IsNull(),
	}
	if !config.Type.IsUnknown() {
		values.Type = config.Type.ValueString()
	}
	if !config.FlightParams.IsNull() && !config.FlightParams.IsUnknown() {
		elements := config.FlightParams.Elements()
		values.FlightParamsKnown = true
		values.FlightParamKeys = slices.Sorted(maps.Keys(elements))
		for _, key := range values.FlightParamKeys {
			if slices.Contains(flightReservedParamNames, key) {
				diags.AddAttributeWarning(path.Root("flight_params").AtMapKey(key), "Reserved MotherDuck Flights parameter name",
					fmt.Sprintf("MotherDuck sets %s for every Flight run, so a Flight that attaches this secret receives this value only as <secret name>_%s.", key, key))
			}
		}
	}
	validateFlightSecretValues(values, diags)
}

// validateFlightSecretValues checks a FLIGHTS secret. MotherDuck takes its
// values only from a non-empty PARAMS map, so ordinary params are rejected
// and flight_params is required unless secret_sql supplies PARAMS.
func validateFlightSecretValues(values flightSecretValues, diags *diag.Diagnostics) {
	if values.Type == "" {
		return
	}
	if !strings.EqualFold(values.Type, "flights") {
		if values.HasFlightParams {
			diags.AddAttributeError(path.Root("flight_params"), "Invalid MotherDuck secret parameters", "`flight_params` is only valid when `type = \"flights\"`. Use `params` for other secret types.")
		}
		return
	}
	if values.HasParams {
		diags.AddAttributeError(path.Root("params"), "Invalid MotherDuck Flights secret parameters", "A `flights` secret takes its values from `flight_params`. Move these entries to `flight_params`.")
	}
	if !values.HasFlightParams && !values.HasRawSQL {
		diags.AddAttributeError(path.Root("flight_params"), "Missing MotherDuck Flights secret parameters", "A `flights` secret requires `flight_params` with at least one entry.")
		return
	}
	if values.FlightParamsKnown && len(values.FlightParamKeys) == 0 {
		diags.AddAttributeError(path.Root("flight_params"), "Missing MotherDuck Flights secret parameters", "`flight_params` must contain at least one entry.")
	}
	for _, key := range values.FlightParamKeys {
		if strings.TrimSpace(key) == "" {
			diags.AddAttributeError(path.Root("flight_params"), "Invalid MotherDuck Flights secret parameter", "Flights secret parameter keys must not be empty.")
		}
	}
}

// secretValidationValues carries the secret fields that are spliced into the
// CREATE SECRET statement as raw SQL. Empty values mean "not provided or not
// yet known", so the field is skipped.
type secretValidationValues struct {
	Type      string
	Provider  string
	ParamKeys []string // sorted, so diagnostics are deterministic
	RawSQL    string
}

// validateSecretValues is the single source of truth for what may be spliced
// into CREATE SECRET. Plan-time validation and apply-time re-validation both
// call it, so a value unknown at plan time cannot bypass the checks.
func validateSecretValues(values secretValidationValues, diags *diag.Diagnostics) {
	if values.Type != "" {
		if detail := sqlBareOptionWordError(values.Type); detail != "" {
			diags.AddAttributeError(path.Root("type"), "Invalid MotherDuck SQL option", detail)
		}
	}
	if values.Provider != "" {
		if detail := sqlBareOptionWordError(values.Provider); detail != "" {
			diags.AddAttributeError(path.Root("secret_provider"), "Invalid MotherDuck SQL option", detail)
		}
	}
	for _, key := range values.ParamKeys {
		if !isBareSQLWord(key) {
			diags.AddAttributeError(path.Root("params").AtMapKey(key), "Invalid MotherDuck secret parameter", "Secret parameter keys must be single bare SQL option words containing only letters, numbers, and underscores, starting with a letter or underscore.")
		}
	}
	if strings.Contains(values.RawSQL, ";") {
		diags.AddAttributeError(path.Root("secret_sql"), "Invalid MotherDuck secret SQL", "Raw secret SQL clauses must not contain semicolons.")
	}
}

func desiredSecretScopeFromParams(params types.Map) (string, bool) {
	if params.IsNull() || params.IsUnknown() {
		return "", false
	}
	for key, value := range params.Elements() {
		if !strings.EqualFold(key, "scope") {
			continue
		}
		scope, ok := value.(types.String)
		if !ok || scope.IsNull() || scope.IsUnknown() {
			return "", false
		}
		return scope.ValueString(), true
	}
	return "", false
}
