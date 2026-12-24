package resources

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlcatalog"
)

type shareResource struct{ baseResource }

type shareModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	SourceDatabase types.String `tfsdk:"source_database"`
	Access         types.String `tfsdk:"access"`
	Visibility     types.String `tfsdk:"visibility"`
	UpdateMode     types.String `tfsdk:"update_mode"`
	IncludePattern types.List   `tfsdk:"include_pattern"`
	URL            types.String `tfsdk:"url"`
	CreatedTS      types.String `tfsdk:"created_ts"`
}

func NewShareResource() resource.Resource { return &shareResource{} }

func (r *shareResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share"
}

func (r *shareResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: "Manages a MotherDuck database share.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       identifierID("name"),
				MarkdownDescription: "Share resource ID. This is the share name.",
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Share name of at most 254 characters without a forward slash. MotherDuck compares share names case-insensitively, so changing only the letter case updates state in place instead of replacing the share.",
				PlanModifiers:       identifierRequiresReplace(),
				Validators:          catalogNameValidators("share"),
			},
			"source_database": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Database to share. Terraform keeps the configured spelling when MotherDuck reports the same database name in a different letter case, and changing only the letter case updates state in place.",
				PlanModifiers:       databaseIdentifierRequiresReplace(),
				Validators:          sqlIdentifierValidators(),
			},
			"access": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Share access mode: `organization`, `restricted`, or `unrestricted`.",
				PlanModifiers:       stringOptionalComputedRequiresReplaceIfConfigured(),
				Validators:          shareAccessValidators(),
			},
			"visibility": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Share visibility mode: `discoverable` or `hidden`.",
				PlanModifiers:       stringOptionalComputedRequiresReplaceIfConfigured(),
				Validators:          shareVisibilityValidators(),
			},
			"update_mode": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Share update mode: `manual` or `automatic`.",
				PlanModifiers:       stringOptionalComputedRequiresReplaceIfConfigured(),
				Validators:          shareUpdateModeValidators(),
			},
			"include_pattern": schema.ListAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Optional catalog include patterns that limit the share to matching schemas and tables. Null shares the entire database. An empty list shares no objects. Changes are applied in place. Filtered shares require a Business plan or an active free trial. Standard MotherDuck databases and MotherDuck-hosted DuckLake databases can be filtered. DuckLake databases with their own data path reject include patterns, and Iceberg databases cannot be shared.",
			},
			"url": schema.StringAttribute{
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       stringUseStateForUnknown(),
				MarkdownDescription: "Share URL reported by MotherDuck. This is sensitive because unrestricted share URLs can grant access.",
			},
			"created_ts": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       stringUseStateForUnknown(),
				MarkdownDescription: "Share creation timestamp reported by MotherDuck.",
			},
		},
	}
}

func (r *shareResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config shareModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.IncludePattern.IsNull() || config.IncludePattern.IsUnknown() {
		return
	}
	validateShareIncludePattern(config.IncludePattern, &resp.Diagnostics)
}

func validateShareIncludePattern(includePattern types.List, diags *diag.Diagnostics) {
	totalLength := 0
	for _, element := range includePattern.Elements() {
		pattern, ok := element.(types.String)
		if !ok || pattern.IsUnknown() {
			continue
		}
		if pattern.IsNull() {
			diags.AddAttributeError(path.Root("include_pattern"), "Invalid MotherDuck share include pattern", "Include-pattern entries must not be null.")
			return
		}
		// MotherDuck trims each entry and drops blank ones, so such entries
		// would read back differently from the configuration.
		if strings.TrimSpace(pattern.ValueString()) == "" {
			diags.AddAttributeError(path.Root("include_pattern"), "Invalid MotherDuck share include pattern", "Include-pattern entries must not be empty or blank because MotherDuck drops them. Remove the entry. Use an empty list to share no objects.")
			return
		}
		if strings.TrimSpace(pattern.ValueString()) != pattern.ValueString() {
			diags.AddAttributeError(path.Root("include_pattern"), "Invalid MotherDuck share include pattern", fmt.Sprintf("Include-pattern entry %q must not have leading or trailing whitespace because MotherDuck trims it. Remove the surrounding whitespace.", pattern.ValueString()))
			return
		}
		if hasUnquotedComma(pattern.ValueString()) {
			diags.AddAttributeError(path.Root("include_pattern"), "Invalid MotherDuck share include pattern", "Include-pattern entries must not contain commas outside double-quoted identifiers because MotherDuck receives the entries as one comma-separated list. Use separate list entries instead.")
			return
		}
		totalLength += len(pattern.ValueString())
	}
	if totalLength > 16384 {
		diags.AddAttributeError(
			path.Root("include_pattern"),
			"Invalid MotherDuck share include pattern",
			fmt.Sprintf("The combined include-pattern length is %d characters. MotherDuck accepts at most 16384.", totalLength),
		)
	}
}

func (r *shareResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	var plan shareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateShareOptions(plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	options := []string{}
	if !plan.Access.IsNull() && plan.Access.ValueString() != "" {
		options = append(options, "ACCESS "+strings.ToUpper(plan.Access.ValueString()))
	}
	if !plan.Visibility.IsNull() && plan.Visibility.ValueString() != "" {
		options = append(options, "VISIBILITY "+strings.ToUpper(plan.Visibility.ValueString()))
	}
	if !plan.UpdateMode.IsNull() && plan.UpdateMode.ValueString() != "" {
		options = append(options, "UPDATE "+strings.ToUpper(plan.UpdateMode.ValueString()))
	}
	if !plan.IncludePattern.IsNull() {
		pattern, ok := shareIncludePattern(ctx, plan.IncludePattern, &resp.Diagnostics)
		if !ok {
			return
		}
		options = append(options, "INCLUDE_PATTERN "+sqlbuild.StringLiteral(pattern))
	}
	if err := client.AttachDatabase(ctx, plan.SourceDatabase.ValueString()); err != nil {
		resp.Diagnostics.AddError("Unable to attach MotherDuck source database", attachErrorDetail(err, plan.SourceDatabase.ValueString()))
		return
	}
	query := "CREATE SHARE " + sqlbuild.QuoteIdentifier(plan.Name.ValueString()) + " FROM " + sqlbuild.QuoteIdentifier(plan.SourceDatabase.ValueString()) + sqlbuild.Options(options...)
	if err := client.Exec(ctx, query); err != nil {
		resp.Diagnostics.AddError("Unable to create MotherDuck share", createErrorDetail(err, err.Error(), "share", plan.Name.ValueString()))
		return
	}
	prepareShareCreateState(&plan)
	found := r.readShare(ctx, &plan, &resp.Diagnostics)
	if !found && !resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError("Unable to read MotherDuck share", "Share was created but was not visible in MD_INFORMATION_SCHEMA.OWNED_SHARES.")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *shareResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state shareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found := r.readShare(ctx, &state, &resp.Diagnostics)
	if !found && !resp.Diagnostics.HasError() {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *shareResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	var plan, state shareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	if !plan.IncludePattern.Equal(state.IncludePattern) {
		query := "ALTER SHARE " + sqlbuild.QuoteIdentifier(state.Name.ValueString())
		if plan.IncludePattern.IsNull() {
			query += " RESET INCLUDE_PATTERN"
		} else {
			pattern, ok := shareIncludePattern(ctx, plan.IncludePattern, &resp.Diagnostics)
			if !ok {
				return
			}
			query += " SET INCLUDE_PATTERN " + sqlbuild.StringLiteral(pattern)
		}
		if err := client.Exec(ctx, query); err != nil {
			resp.Diagnostics.AddError("Unable to update MotherDuck share include pattern", err.Error())
			return
		}
	}
	if !r.readShare(ctx, &plan, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError("Unable to read MotherDuck share", "Share was updated but was not visible in MD_INFORMATION_SCHEMA.OWNED_SHARES.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *shareResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	client := r.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	var state shareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	query := "DROP SHARE IF EXISTS " + sqlbuild.QuoteIdentifier(state.Name.ValueString())
	if err := retry.SQL(ctx, func() error { return client.Exec(ctx, query) }); err != nil {
		resp.Diagnostics.AddError("Unable to drop MotherDuck share", err.Error())
	}
}

func (r *shareResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleSQLIdentifier(ctx, req.ID, path.Root("name"), resp)
}

func (r *shareResource) readShare(ctx context.Context, model *shareModel, diags *diag.Diagnostics) bool {
	client := r.sql(ctx, diags)
	if client == nil {
		return false
	}
	share, err := sqlcatalog.ReadOwnedShare(ctx, client, model.Name.ValueString())
	if errors.Is(err, stdsql.ErrNoRows) {
		return false
	}
	if err != nil {
		diags.AddError("Unable to read MotherDuck share", err.Error())
		return false
	}
	applyOwnedShare(ctx, model, share, diags)
	return true
}

// applyOwnedShare maps an OWNED_SHARES row onto the share model. Share option
// attributes are optional+computed so imports can discover their live values
// and omitted options can retain the server defaults without planning a
// replacement.
func applyOwnedShare(ctx context.Context, model *shareModel, share sqlcatalog.OwnedShare, diags *diag.Diagnostics) {
	model.ID = types.StringValue(model.Name.ValueString())
	model.URL = nullString(share.URL)
	// MotherDuck resolves the source database case-insensitively and reports
	// the spelling the database was created with. Keep the configured
	// spelling when it names the same database.
	if model.SourceDatabase.IsNull() || model.SourceDatabase.IsUnknown() || !share.SourceDatabase.Valid || !strings.EqualFold(model.SourceDatabase.ValueString(), share.SourceDatabase.String) {
		model.SourceDatabase = nullString(share.SourceDatabase)
	}
	model.Access = lowerNullString(share.Access)
	model.Visibility = lowerNullString(share.Visibility)
	model.UpdateMode = lowerNullString(share.UpdateMode)
	model.IncludePattern = shareIncludePatternFromLive(ctx, model.IncludePattern, share.IncludePattern, diags)
	model.CreatedTS = nullString(share.CreatedTS)
}

// shareIncludePatternFromLive keeps the two unset-looking values apart. NULL
// shares the entire database and an empty list shares nothing, so reading one
// as the other would hide that a share started or stopped exposing its tables.
func shareIncludePatternFromLive(ctx context.Context, current types.List, raw stdsql.NullString, diags *diag.Diagnostics) types.List {
	var patterns []string
	if !decodeNullableJSON(raw, &patterns, "Unable to parse MotherDuck include_pattern", diags) {
		return current
	}
	if patterns == nil {
		return types.ListNull(types.StringType)
	}
	value, valueDiags := types.ListValueFrom(ctx, types.StringType, patterns)
	diags.Append(valueDiags...)
	if valueDiags.HasError() {
		return current
	}
	return value
}

// prepareShareCreateState replaces unknown computed values with nulls so a
// failed catalog readback after CREATE SHARE still saves a fully known state.
// Terraform then taints the share instead of reporting an invalid result.
func prepareShareCreateState(model *shareModel) {
	model.ID = types.StringValue(model.Name.ValueString())
	model.Access = knownString(model.Access)
	model.Visibility = knownString(model.Visibility)
	model.UpdateMode = knownString(model.UpdateMode)
	model.URL = knownString(model.URL)
	model.CreatedTS = knownString(model.CreatedTS)
}

// hasUnquotedComma reports whether value contains a comma outside a
func validateShareOptions(model shareModel, diags *diag.Diagnostics) {
	checks := []struct {
		attribute string
		value     types.String
		allowed   []string
	}{
		{attribute: "access", value: model.Access, allowed: []string{"organization", "restricted", "unrestricted"}},
		{attribute: "visibility", value: model.Visibility, allowed: []string{"hidden", "discoverable"}},
		{attribute: "update_mode", value: model.UpdateMode, allowed: []string{"automatic", "manual"}},
	}
	for _, check := range checks {
		if check.value.IsNull() || check.value.IsUnknown() {
			continue
		}
		if !validateStringEnumValue(check.value.ValueString(), check.allowed) {
			diags.AddAttributeError(
				path.Root(check.attribute),
				"Invalid "+check.attribute,
				"Value must be a lowercase canonical value, one of: "+strings.Join(check.allowed, ", ")+".",
			)
		}
	}
}

// hasUnquotedComma reports whether a share include pattern contains a comma outside a
// double-quoted identifier. Quoted identifiers may contain commas, and a
// doubled quote inside them is an escaped quote.
func hasUnquotedComma(value string) bool {
	quoted := false
	for _, ch := range value {
		switch {
		case ch == '"':
			quoted = !quoted
		case ch == ',' && !quoted:
			return true
		}
	}
	return false
}

func shareIncludePattern(ctx context.Context, value types.List, diags *diag.Diagnostics) (string, bool) {
	var patterns []string
	diags.Append(value.ElementsAs(ctx, &patterns, false)...)
	if diags.HasError() {
		return "", false
	}
	// Re-check on the resolved plan because values unknown at plan time skipped
	// ValidateConfig.
	validateShareIncludePattern(value, diags)
	if diags.HasError() {
		return "", false
	}
	return strings.Join(patterns, ","), true
}
