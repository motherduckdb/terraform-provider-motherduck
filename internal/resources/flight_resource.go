package resources

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlfunc"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/tfvalidators"
)

type flightResource struct{ baseResource }

type flightModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	SourceCode        types.String `tfsdk:"source_code"`
	ScheduleCron      types.String `tfsdk:"schedule_cron"`
	RequirementsTxt   types.String `tfsdk:"requirements_txt"`
	Config            types.Map    `tfsdk:"config"`
	AccessTokenName   types.String `tfsdk:"access_token_name"`
	FlightSecretNames types.List   `tfsdk:"flight_secret_names"`
	MaxRuntimeSec     types.Int64  `tfsdk:"max_runtime_sec"`
	InstanceType      types.String `tfsdk:"instance_type"`
	ScheduleStatus    types.String `tfsdk:"schedule_status"`
	OwnerName         types.String `tfsdk:"owner_name"`
	Status            types.String `tfsdk:"status"`
	CurrentVersion    types.Int64  `tfsdk:"current_version"`
	CreatedAt         types.String `tfsdk:"created_at"`
	UpdatedAt         types.String `tfsdk:"updated_at"`
}

func NewFlightResource() resource.Resource { return &flightResource{} }

func (r *flightResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_flight"
}

func (r *flightResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: "Manages a MotherDuck Flight definition through public SQL table functions.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       stringUseStateForUnknown(),
				MarkdownDescription: "Flight ID assigned by MotherDuck.",
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Nonblank Flight name.",
				Validators:          []validator.String{tfvalidators.StringLength("MotherDuck Flight name", 1, 0)},
			},
			"source_code": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Flight source code sent to MotherDuck. Must not be empty and must be at most 204,800 bytes (200 KiB) of UTF-8.",
				Validators:          []validator.String{flightContentBytes("MotherDuck Flight source code", 1, flightMaxSourceCodeBytes)},
			},
			"schedule_cron": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional cron schedule for the Flight. MotherDuck rejects schedules on plans without scheduled runs, such as the Free plan. An empty string and an omitted value both mean no schedule. Removing the value clears the schedule, which MotherDuck reports as a `DISABLED` `schedule_status`. See `schedule_status` for whether MotherDuck is currently running the schedule.",
			},
			"requirements_txt": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional Python requirements text for the Flight runtime. Must be at most 20,480 bytes (20 KiB) of UTF-8.",
				Validators:          []validator.String{flightContentBytes("MotherDuck Flight requirements", 0, flightMaxRequirementsBytes)},
			},
			"config": schema.MapAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Optional string configuration passed to the Flight. Keys become Flight runtime environment variables and must be valid Flight config names. `MOTHERDUCK_TOKEN`, `MOTHERDUCK_FLIGHTS_RUN`, `MOTHERDUCK_FLIGHT_ID`, `MOTHERDUCK_FLIGHT_RUN_ID`, and `MOTHERDUCK_HOST` are reserved.",
				Validators:          flightConfigMapValidators(),
			},
			"access_token_name": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional MotherDuck access token name for the Flight. When omitted, MotherDuck uses its default Flight token behavior and Terraform keeps this field unset.",
			},
			"flight_secret_names": schema.ListAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Optional MotherDuck secret names available to the Flight.",
			},
			"max_runtime_sec": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Maximum Flight runtime in seconds. MotherDuck enforces a per-plan cap: 3,600 seconds (1 hour) on the Lite and Free plans, 28,800 seconds (8 hours) during a free trial, and no cap on the Business plan. On a capped plan, a value above the cap or `0` is rejected. On the Business plan, `0` removes the runtime limit. When omitted at creation, MotherDuck applies the plan default: 8 hours on the Business plan and during a free trial, and 1 hour on the Lite and Free plans. Removing a configured value keeps the last applied limit, so set the value explicitly to change it.",
				PlanModifiers:       int64UseStateForUnknown(),
				Validators:          []validator.Int64{tfvalidators.Int64Range("MotherDuck Flight maximum runtime", 0, 4294967295)},
			},
			"instance_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Runner size for Flight runs: `F4`, `F16`, or `F32`, with 4, 16, or 32 GB of memory. Each plan offers a subset: `F4`, `F16`, and `F32` on the Business plan and during a free trial, `F4` and `F16` on the Lite plan, and `F4` on the Free plan. An expired free trial gets the Free plan sizes. MotherDuck rejects a size the plan does not offer. When omitted at creation, MotherDuck applies the plan default: `F16` on the Business and Lite plans and during a free trial, and `F4` on the Free plan. Removing a configured value keeps the last applied size, so set the value explicitly to change it. A change creates a new Flight version.",
				PlanModifiers:       stringUseStateForUnknown(),
				Validators:          []validator.String{flightInstanceTypeValidator{}},
			},
			"schedule_status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Schedule status reported by MotherDuck, such as `ACTIVE` or `DISABLED`, or null when the Flight never had a schedule. A cleared schedule reads `DISABLED`. MotherDuck can disable a schedule on its own, for example when the organization moves to a plan without scheduled runs. Terraform reports this status but does not manage it.",
			},
			"owner_name": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Name of the Flight owner reported by MotherDuck.",
			},
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Current Flight status reported by MotherDuck.",
			},
			"current_version": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "Current Flight version number reported by MotherDuck.",
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Flight creation timestamp reported by MotherDuck.",
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Flight update timestamp reported by MotherDuck.",
			},
		},
	}
}

func (r *flightResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	ctx = sqlfunc.WithCache(ctx)
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	if !r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_create_flight", "motherduck_flight") {
		return
	}
	if !r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_get_flight", "motherduck_flight") ||
		!r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_get_flight_version", "motherduck_flight") {
		return
	}
	var plan flightModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	args, ok := flightCreateArgs(ctx, &plan, &resp.Diagnostics)
	if !ok {
		return
	}
	var id string
	query := "SELECT flight_id::VARCHAR FROM MD_CREATE_FLIGHT" + sqlbuild.NamedArgs(args)
	if err := client.QueryRow(ctx, query).Scan(&id); err != nil {
		resp.Diagnostics.AddError("Unable to create MotherDuck Flight", err.Error())
		return
	}
	plan.ID = types.StringValue(id)
	// Persist the ID before the read-back so a failed or empty MD_GET_FLIGHT
	// leaves a tainted resource in state instead of an orphaned remote Flight.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.readFlight(ctx, &plan, &resp.Diagnostics) {
		if !resp.Diagnostics.HasError() {
			resp.Diagnostics.AddError("Unable to read MotherDuck Flight", "Flight was created but could not be read through MD_GET_FLIGHT.")
		}
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *flightResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	ctx = sqlfunc.WithCache(ctx)
	var state flightModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found := r.readFlight(ctx, &state, &resp.Diagnostics)
	if !found {
		if !resp.Diagnostics.HasError() {
			resp.State.RemoveResource(ctx)
		}
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *flightResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	ctx = sqlfunc.WithCache(ctx)
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	if !r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_update_flight", "motherduck_flight") {
		return
	}
	if !r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_get_flight", "motherduck_flight") ||
		!r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_get_flight_version", "motherduck_flight") {
		return
	}
	var plan, state flightModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	args, ok := flightUpdateArgs(ctx, &plan, &state, &resp.Diagnostics)
	if !ok {
		return
	}
	// MotherDuck rejects an update without fields, for example when only
	// schedule_cron switches between "" and unset.
	if len(args) > 0 {
		args["flight_id"] = sqlbuild.StringLiteral(state.ID.ValueString()) + "::UUID"
		if err := client.Exec(ctx, "CALL MD_UPDATE_FLIGHT"+sqlbuild.NamedArgs(args)); err != nil {
			resp.Diagnostics.AddError("Unable to update MotherDuck Flight", err.Error())
			return
		}
	}
	// On a failed read-back keep the prior state, which the framework returns
	// when Update does not set state, rather than writing unknown values.
	if !r.readFlight(ctx, &plan, &resp.Diagnostics) {
		if !resp.Diagnostics.HasError() {
			resp.Diagnostics.AddError("Unable to read MotherDuck Flight", "Flight was updated but could not be read through MD_GET_FLIGHT.")
		}
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *flightResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.deleteFlight(ctx, req, resp, "motherduck_flight")
}

func (r *baseResource) deleteFlight(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse, resourceName string) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() || !validateUUIDString(id.ValueString(), "Flight ID", &resp.Diagnostics) {
		return
	}
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil || !r.sqlFunctionAvailable(ctx, client, &resp.Diagnostics, "md_delete_flight", resourceName) {
		return
	}
	query := "CALL MD_DELETE_FLIGHT(flight_id := " + sqlbuild.StringLiteral(id.ValueString()) + "::UUID)"
	if err := retry.SQL(ctx, func() error { return client.Exec(ctx, query) }); err != nil && !flightMissing(err, id.ValueString()) {
		resp.Diagnostics.AddError("Unable to delete MotherDuck Flight", err.Error())
	}
}

// A missing function or catalog can also produce a not-found error. Only
// forget the Flight when the error identifies this Flight.
func flightMissing(err error, id string) bool {
	if !isNotFound(err) {
		return false
	}
	message := strings.ToLower(withoutSQLContext(err.Error()))
	id = strings.ToLower(id)
	return strings.Contains(message, `flight "`+id+`" not found`) ||
		strings.Contains(message, "flight '"+id+"' not found") ||
		strings.Contains(message, "flight with id '"+id+"' does not exist")
}

func (r *flightResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importUUIDID(ctx, req.ID, resp)
}

func (r *flightResource) readFlight(ctx context.Context, model *flightModel, diags *diag.Diagnostics) bool {
	client := r.sql(ctx, diags)
	if client == nil {
		return false
	}
	if !r.sqlFunctionAvailable(ctx, client, diags, "md_get_flight", "motherduck_flight") {
		return false
	}
	if !r.sqlFunctionAvailable(ctx, client, diags, "md_get_flight_version", "motherduck_flight") {
		return false
	}
	if !readFlightSummary(ctx, client, model, diags) {
		return false
	}
	if !model.CurrentVersion.IsNull() {
		r.readFlightVersion(ctx, model, model.CurrentVersion.ValueInt64(), diags)
	}
	return !diags.HasError()
}

func readFlightSummary(ctx context.Context, client providerctx.SQLClient, model *flightModel, diags *diag.Diagnostics) bool {
	var name, schedule, scheduleStatus, status, created, updated, owner stdsql.NullString
	var currentVersion stdsql.NullInt64
	query := "SELECT flight_name, schedule_cron, schedule_status, status, current_version, created_at::VARCHAR, updated_at::VARCHAR, owner_name FROM MD_GET_FLIGHT(flight_id := " + sqlbuild.StringLiteral(model.ID.ValueString()) + "::UUID)"
	err := retry.SQL(ctx, func() error {
		return client.QueryRow(ctx, query).Scan(&name, &schedule, &scheduleStatus, &status, &currentVersion, &created, &updated, &owner)
	})
	if errors.Is(err, stdsql.ErrNoRows) || flightMissing(err, model.ID.ValueString()) {
		return false
	}
	if err != nil {
		diags.AddError("Unable to read MotherDuck Flight", err.Error())
		return false
	}
	model.Name = nullString(name)
	model.ScheduleCron = flightScheduleCronFromLive(model.ScheduleCron, schedule, scheduleStatus)
	model.ScheduleStatus = nullString(scheduleStatus)
	model.OwnerName = nullString(owner)
	model.Status = nullString(status)
	if currentVersion.Valid {
		model.CurrentVersion = types.Int64Value(currentVersion.Int64)
	} else {
		model.CurrentVersion = types.Int64Null()
	}
	model.CreatedAt = nullString(created)
	model.UpdatedAt = nullString(updated)
	return true
}

// flightScheduleCronFromLive maps the live schedule. Clearing a schedule
// disables it, and MotherDuck keeps the cleared cron string for audit, so a
// DISABLED schedule that the prior value does not set reads as no schedule.
// Import reads a disabled schedule the same way. A configured cron keeps the
// live value, so schedule_status reports a schedule that MotherDuck disabled on
// its own, and an active schedule set outside Terraform plans a clear.
func flightScheduleCronFromLive(prior types.String, live, status stdsql.NullString) types.String {
	if flightScheduleDisabled(status) && !prior.IsUnknown() && prior.ValueString() == "" {
		return prior
	}
	return clearableStringFromLive(prior, live)
}

func flightScheduleDisabled(status stdsql.NullString) bool {
	return status.Valid && strings.HasSuffix(strings.ToUpper(strings.TrimSpace(status.String)), "DISABLED")
}

func (r *flightResource) readFlightVersion(ctx context.Context, model *flightModel, version int64, diags *diag.Diagnostics) {
	client := r.sql(ctx, diags)
	if client == nil {
		return
	}
	var sourceCode, requirements, accessTokenName, secretNamesJSON, configJSON, instanceType stdsql.NullString
	var maxRuntimeSec stdsql.NullInt64
	query := fmt.Sprintf(
		"SELECT source_code, requirements_txt, access_token_name, to_json(flight_secret_names)::VARCHAR, to_json(config)::VARCHAR, max_runtime_sec, instance_type FROM MD_GET_FLIGHT_VERSION(flight_id := %s::UUID, version_number := %d)",
		sqlbuild.StringLiteral(model.ID.ValueString()),
		version,
	)
	if err := retry.SQL(ctx, func() error {
		return client.QueryRow(ctx, query).Scan(&sourceCode, &requirements, &accessTokenName, &secretNamesJSON, &configJSON, &maxRuntimeSec, &instanceType)
	}); err != nil {
		diags.AddError("Unable to read MotherDuck Flight version", err.Error())
		return
	}
	model.SourceCode = nullString(sourceCode)
	model.RequirementsTxt = optionalStringFromLive(model.RequirementsTxt, requirements)
	model.AccessTokenName = optionalConfigOwnedStringFromLive(model.AccessTokenName, accessTokenName)
	model.FlightSecretNames = optionalStringListFromJSON(ctx, model.FlightSecretNames, secretNamesJSON, "flight_secret_names", diags)
	model.Config = optionalStringMapFromJSON(ctx, model.Config, configJSON, "config", diags)
	if maxRuntimeSec.Valid {
		model.MaxRuntimeSec = types.Int64Value(maxRuntimeSec.Int64)
	} else {
		model.MaxRuntimeSec = types.Int64Null()
	}
	model.InstanceType = nullString(instanceType)
}

func flightConfigMapValidators() []validator.Map {
	return []validator.Map{flightConfigMapValidator{}}
}

type flightConfigMapValidator struct{}

func (v flightConfigMapValidator) Description(ctx context.Context) string {
	return "validates MotherDuck Flight config keys and values"
}

func (v flightConfigMapValidator) MarkdownDescription(ctx context.Context) string {
	return "Flight config keys must be non-empty, not reserved, and must not contain `=` or NULL bytes. Values must not contain NULL bytes."
}

func (v flightConfigMapValidator) ValidateMap(ctx context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for key, value := range req.ConfigValue.Elements() {
		if detail := invalidFlightConfigKey(key); detail != "" {
			resp.Diagnostics.AddAttributeError(req.Path.AtMapKey(key), "Invalid MotherDuck Flight config", detail)
			continue
		}
		stringValue, ok := value.(types.String)
		if !ok || stringValue.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtMapKey(key), "Invalid MotherDuck Flight config", "Flight configuration values must be strings. Remove the entry instead of setting its value to null.")
			continue
		}
		if stringValue.IsUnknown() {
			continue
		}
		if strings.Contains(stringValue.ValueString(), "\x00") {
			resp.Diagnostics.AddAttributeError(req.Path.AtMapKey(key), "Invalid MotherDuck Flight config", fmt.Sprintf("Flight config value for key %q must not contain a NULL byte.", key))
		}
	}
}

func invalidFlightConfigKey(key string) string {
	switch {
	case key == "":
		return "Flight config keys must not be empty."
	// The server rejects the run parameters it sets itself as config keys,
	// with an exact, case-sensitive match.
	case slices.Contains(flightReservedParamNames, key):
		return fmt.Sprintf("Flight config key %q is reserved because MotherDuck sets it for every run. Choose a different name.", key)
	case strings.Contains(key, "="):
		return fmt.Sprintf("Flight config key %q must not contain \"=\".", key)
	case strings.Contains(key, "\x00"):
		return fmt.Sprintf("Flight config key %q must not contain a NULL byte.", key)
	default:
		return ""
	}
}

// MotherDuck rejects Flight content above these UTF-8 byte sizes.
const (
	flightMaxSourceCodeBytes   = 200 * 1024
	flightMaxRequirementsBytes = 20 * 1024
)

func flightContentBytes(name string, min, max int) validator.String {
	return flightContentBytesValidator{name: name, min: min, max: max}
}

// flightContentBytesValidator checks the UTF-8 byte length that MotherDuck
// enforces, which is larger than the character count for non-ASCII text.
type flightContentBytesValidator struct {
	name     string
	min, max int
}

func (v flightContentBytesValidator) Description(ctx context.Context) string {
	return fmt.Sprintf("must be between %d and %d bytes of UTF-8", v.min, v.max)
}

func (v flightContentBytesValidator) MarkdownDescription(ctx context.Context) string {
	return fmt.Sprintf("must be between `%d` and `%d` bytes of UTF-8", v.min, v.max)
}

func (v flightContentBytesValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	size := len(req.ConfigValue.ValueString())
	switch {
	case size < v.min && v.min == 1:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, "Value must not be empty.")
	case size < v.min || size > v.max:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, fmt.Sprintf("Value is %d bytes of UTF-8. MotherDuck accepts between %d and %d bytes.", size, v.min, v.max))
	}
}

// flightInstanceTypes lists every size name MotherDuck accepts, smallest to
// largest. MotherDuck rejects other names, and each plan offers a subset, which
// only MotherDuck can check. F8 is a known name that no plan currently offers.
var flightInstanceTypes = []string{"F4", "F8", "F16", "F32"}

type flightInstanceTypeValidator struct{}

func (v flightInstanceTypeValidator) Description(ctx context.Context) string {
	return "must be one of " + strings.Join(flightInstanceTypes, ", ")
}

func (v flightInstanceTypeValidator) MarkdownDescription(ctx context.Context) string {
	return "must be one of `" + strings.Join(flightInstanceTypes, "`, `") + "`"
}

func (v flightInstanceTypeValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if slices.Contains(flightInstanceTypes, req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck Flight instance type", fmt.Sprintf("Flight instance_type %q is not a MotherDuck instance size. Use F4, F16, or F32. Sizes are case-sensitive.", req.ConfigValue.ValueString()))
}

// Repeat the schema checks for values Terraform could not resolve at plan time.
func validateResolvedFlight(ctx context.Context, model *flightModel, diags *diag.Diagnostics) {
	for _, field := range []struct {
		name  string
		value types.String
		check validator.String
	}{
		{"name", model.Name, tfvalidators.StringLength("MotherDuck Flight name", 1, 0)},
		{"source_code", model.SourceCode, flightContentBytes("MotherDuck Flight source code", 1, flightMaxSourceCodeBytes)},
		{"requirements_txt", model.RequirementsTxt, flightContentBytes("MotherDuck Flight requirements", 0, flightMaxRequirementsBytes)},
		{"instance_type", model.InstanceType, flightInstanceTypeValidator{}},
	} {
		var resp validator.StringResponse
		field.check.ValidateString(ctx, validator.StringRequest{Path: path.Root(field.name), ConfigValue: field.value}, &resp)
		diags.Append(resp.Diagnostics...)
	}
	var config validator.MapResponse
	flightConfigMapValidator{}.ValidateMap(ctx, validator.MapRequest{Path: path.Root("config"), ConfigValue: model.Config}, &config)
	diags.Append(config.Diagnostics...)
	var runtime validator.Int64Response
	tfvalidators.Int64Range("MotherDuck Flight maximum runtime", 0, 4294967295).ValidateInt64(ctx, validator.Int64Request{Path: path.Root("max_runtime_sec"), ConfigValue: model.MaxRuntimeSec}, &runtime)
	diags.Append(runtime.Diagnostics...)
}

func flightCreateArgs(ctx context.Context, model *flightModel, diags *diag.Diagnostics) (map[string]string, bool) {
	validateResolvedFlight(ctx, model, diags)
	if diags.HasError() {
		return nil, false
	}
	args := map[string]string{}
	args["name"] = sqlbuild.StringLiteral(model.Name.ValueString())
	args["source_code"] = sqlbuild.StringLiteral(model.SourceCode.ValueString())
	if !model.ScheduleCron.IsNull() {
		args["schedule_cron"] = sqlbuild.StringLiteral(model.ScheduleCron.ValueString())
	}
	if !model.RequirementsTxt.IsNull() {
		args["requirements_txt"] = sqlbuild.StringLiteral(model.RequirementsTxt.ValueString())
	}
	if !model.AccessTokenName.IsNull() {
		args["access_token_name"] = sqlbuild.StringLiteral(model.AccessTokenName.ValueString())
	}
	if !model.Config.IsNull() {
		config := map[string]string{}
		diags.Append(model.Config.ElementsAs(ctx, &config, false)...)
		args["config"] = sqlbuild.MapLiteral(config)
	}
	if !model.FlightSecretNames.IsNull() {
		names := []string{}
		diags.Append(model.FlightSecretNames.ElementsAs(ctx, &names, false)...)
		args["flight_secret_names"] = sqlbuild.ListLiteral(names)
	}
	if !model.MaxRuntimeSec.IsNull() && !model.MaxRuntimeSec.IsUnknown() {
		args["max_runtime_sec"] = fmt.Sprintf("%d", model.MaxRuntimeSec.ValueInt64())
	}
	if !model.InstanceType.IsNull() && !model.InstanceType.IsUnknown() {
		args["instance_type"] = sqlbuild.StringLiteral(model.InstanceType.ValueString())
	}
	return args, !diags.HasError()
}

func flightUpdateArgs(ctx context.Context, plan, state *flightModel, diags *diag.Diagnostics) (map[string]string, bool) {
	validateResolvedFlight(ctx, plan, diags)
	if diags.HasError() {
		return nil, false
	}
	args := map[string]string{}
	if !plan.Name.Equal(state.Name) {
		args["name"] = sqlbuild.StringLiteral(plan.Name.ValueString())
	}
	if !plan.SourceCode.Equal(state.SourceCode) {
		args["source_code"] = sqlbuild.StringLiteral(plan.SourceCode.ValueString())
	}
	// Null and "" both mean no schedule. MotherDuck rejects clearing a
	// schedule that never existed, so only send a change when one side sets a
	// cron.
	if plan.ScheduleCron.ValueString() != "" || state.ScheduleCron.ValueString() != "" {
		addOptionalStringUpdate(args, "schedule_cron", plan.ScheduleCron, state.ScheduleCron, "''")
	}
	addOptionalStringUpdate(args, "requirements_txt", plan.RequirementsTxt, state.RequirementsTxt, "NULL")
	if plan.AccessTokenName.IsNull() && !state.AccessTokenName.IsNull() {
		diags.AddError(
			"Unable to clear MotherDuck Flight access token",
			"The public Flight update API does not currently expose a clear operation for access_token_name. Replace the Flight resource to return to the default Flight token behavior.",
		)
		return nil, false
	}
	addOptionalStringUpdate(args, "access_token_name", plan.AccessTokenName, state.AccessTokenName, "")
	if !plan.Config.Equal(state.Config) {
		if plan.Config.IsNull() {
			args["config"] = "NULL"
		} else {
			config := map[string]string{}
			diags.Append(plan.Config.ElementsAs(ctx, &config, false)...)
			args["config"] = sqlbuild.MapLiteral(config)
		}
	}
	if !plan.FlightSecretNames.Equal(state.FlightSecretNames) {
		if plan.FlightSecretNames.IsNull() {
			args["flight_secret_names"] = "NULL"
		} else {
			names := []string{}
			diags.Append(plan.FlightSecretNames.ElementsAs(ctx, &names, false)...)
			args["flight_secret_names"] = sqlbuild.ListLiteral(names)
		}
	}
	if !plan.MaxRuntimeSec.Equal(state.MaxRuntimeSec) && !plan.MaxRuntimeSec.IsUnknown() {
		args["max_runtime_sec"] = fmt.Sprintf("%d", plan.MaxRuntimeSec.ValueInt64())
	}
	if !plan.InstanceType.Equal(state.InstanceType) && !plan.InstanceType.IsUnknown() && !plan.InstanceType.IsNull() {
		args["instance_type"] = sqlbuild.StringLiteral(plan.InstanceType.ValueString())
	}
	return args, !diags.HasError()
}
