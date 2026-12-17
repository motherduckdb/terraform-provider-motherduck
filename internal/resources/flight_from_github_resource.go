package resources

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlfunc"
)

const githubFlightType = "motherduck_flight_from_github"

type githubFlightResource struct{ baseResource }

type githubFlightModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	GitHub          types.String `tfsdk:"github"`
	IncludeConfig   types.Bool   `tfsdk:"include_config"`
	IncludeSchedule types.Bool   `tfsdk:"include_schedule"`
	SyncRevision    types.String `tfsdk:"sync_revision"`
	CurrentVersion  types.Int64  `tfsdk:"current_version"`
	CommitSHA       types.String `tfsdk:"commit_sha"`
	TreeSHA         types.String `tfsdk:"tree_sha"`
	ResolvedRef     types.String `tfsdk:"resolved_ref"`
	ScheduleCron    types.String `tfsdk:"schedule_cron"`
	ScheduleStatus  types.String `tfsdk:"schedule_status"`
	OwnerName       types.String `tfsdk:"owner_name"`
	Status          types.String `tfsdk:"status"`
}

func NewFlightFromGitHubResource() resource.Resource { return &githubFlightResource{} }

func (r *githubFlightResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_flight_from_github"
}

func (r *githubFlightResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: "Manages one MotherDuck Flight from a GitHub folder. MotherDuck reads the folder on create and update. Refresh reads the deployed version without contacting GitHub.",
		Attributes: map[string]schema.Attribute{
			"id":               schema.StringAttribute{Computed: true, PlanModifiers: stringUseStateForUnknown(), MarkdownDescription: "Flight UUID assigned by MotherDuck."},
			"name":             schema.StringAttribute{Required: true, MarkdownDescription: "Flight name. Overrides the folder metadata."},
			"github":           schema.StringAttribute{Required: true, MarkdownDescription: "Source folder in the form `owner/repo[@ref][:path]`. Omit the ref for the default branch and the path for the repository root. Pin a commit SHA for reproducible deployments."},
			"include_config":   schema.BoolAttribute{Optional: true, MarkdownDescription: "Apply runtime settings from the folder when syncing. Defaults to false. Turning this off leaves existing settings in place."},
			"include_schedule": schema.BoolAttribute{Optional: true, MarkdownDescription: "Apply the schedule from the folder when syncing. Defaults to false. Turning this off leaves the current schedule in place."},
			"sync_revision":    schema.StringAttribute{Optional: true, MarkdownDescription: "Change this value to read a moving ref again. Terraform keeps this value in state. Only the ref in `github` selects the source."},
			"current_version":  schema.Int64Attribute{Computed: true, MarkdownDescription: "Deployed Flight version."},
			"resolved_ref":     schema.StringAttribute{Computed: true, MarkdownDescription: "GitHub ref recorded on the deployed version."},
			"commit_sha":       schema.StringAttribute{Computed: true, MarkdownDescription: "Commit recorded on the deployed version. A sync that leaves the folder unchanged can keep the earlier commit."},
			"tree_sha":         schema.StringAttribute{Computed: true, MarkdownDescription: "Git tree SHA of the deployed folder."},
			"schedule_cron":    schema.StringAttribute{Computed: true, MarkdownDescription: "Cron expression reported by MotherDuck. Check `schedule_status` to see whether it is active."},
			"schedule_status":  schema.StringAttribute{Computed: true, MarkdownDescription: "Schedule status reported by MotherDuck."},
			"status":           schema.StringAttribute{Computed: true, MarkdownDescription: "Flight status reported by MotherDuck."},
			"owner_name":       schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the Flight owner."},
		},
	}
}

var githubRepoName = regexp.MustCompile(`^[a-zA-Z0-9._-]+/[a-zA-Z0-9._-]+$`)

func validGitHubFolder(spec string) bool {
	location, folder, hasFolder := strings.Cut(spec, ":")
	repo, ref, hasRef := strings.Cut(location, "@")
	if !githubRepoName.MatchString(repo) || strings.TrimSpace(spec) != spec || strings.ContainsAny(spec, "\x00\r\n") ||
		(hasRef && strings.TrimSpace(ref) == "") || (hasFolder && folder == "") {
		return false
	}
	for _, part := range []string{repo, folder} {
		if part == "" {
			continue
		}
		for segment := range strings.SplitSeq(part, "/") {
			if segment == "" || segment == "." || segment == ".." {
				return false
			}
		}
	}
	return true
}

func (m githubFlightModel) validate(diags *diag.Diagnostics) {
	if !m.GitHub.IsUnknown() && !validGitHubFolder(m.GitHub.ValueString()) {
		diags.AddAttributeError(path.Root("github"), "Invalid MotherDuck Flight GitHub folder", "Use owner/repo[@ref][:path] with a relative folder, for example acme/pipelines@main:flights/daily.")
	}
	if !m.Name.IsUnknown() && (strings.TrimSpace(m.Name.ValueString()) == "" || strings.ContainsRune(m.Name.ValueString(), 0)) {
		diags.AddAttributeError(path.Root("name"), "Invalid MotherDuck Flight name", "Use a nonblank Flight name without NULL bytes.")
	}
}

func (r *githubFlightResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config githubFlightModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.validate(&resp.Diagnostics)
	}
}

func (r *githubFlightResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.syncFlight(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *githubFlightResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.syncFlight(ctx, req.Plan, &req.State, &resp.State, &resp.Diagnostics)
}

func (r *githubFlightResource) syncFlight(ctx context.Context, plan tfsdk.Plan, prior *tfsdk.State, state *tfsdk.State, diags *diag.Diagnostics) {
	ctx = sqlfunc.WithCache(ctx)
	var m githubFlightModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	if m.Name.IsUnknown() || m.GitHub.IsUnknown() || m.IncludeSchedule.IsUnknown() || m.IncludeConfig.IsUnknown() || m.SyncRevision.IsUnknown() {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", "Resolve the Flight name, folder and sync options before applying.")
		return
	}
	m.validate(diags)
	if diags.HasError() {
		return
	}
	function := "md_create_flight_from_github"
	args := map[string]string{
		"github":           sqlbuild.StringLiteral(m.GitHub.ValueString()),
		"name":             sqlbuild.StringLiteral(m.Name.ValueString()),
		"include_config":   sqlbuild.BoolLiteral(m.IncludeConfig.ValueBool()),
		"include_schedule": sqlbuild.BoolLiteral(m.IncludeSchedule.ValueBool()),
	}
	if prior != nil {
		function = "md_update_flight_from_github"
		diags.Append(prior.GetAttribute(ctx, path.Root("id"), &m.ID)...)
		if diags.HasError() || !validateUUIDString(m.ID.ValueString(), "Flight ID", diags) {
			return
		}
		args["flight_id"] = sqlbuild.StringLiteral(m.ID.ValueString()) + "::UUID"
	}
	client := r.sql(ctx, diags)
	if client == nil {
		return
	}
	for _, fn := range []string{function, "md_get_flight", "md_get_flight_version"} {
		if !r.sqlFunctionAvailable(ctx, client, diags, fn, githubFlightType) {
			return
		}
	}
	// A lost response can follow a successful write. Never replay it.
	var id string
	query := "SELECT flight_id::VARCHAR FROM " + strings.ToUpper(function) + sqlbuild.NamedArgs(args)
	if err := client.QueryRow(ctx, query).Scan(&id); err != nil {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", err.Error())
		return
	}
	if prior != nil && !strings.EqualFold(id, m.ID.ValueString()) {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", "MotherDuck returned a different Flight ID. Check the deployed Flight before retrying.")
		return
	}
	if prior == nil {
		m.ID = types.StringValue(id)
		diags.Append(state.SetAttribute(ctx, path.Root("id"), id)...)
		if diags.HasError() {
			return
		}
	}
	source, name := m.GitHub, m.Name
	if !r.read(ctx, &m, diags) {
		if !diags.HasError() {
			diags.AddError("Unable to read MotherDuck Flight", "The Flight was synced but could not be read through MD_GET_FLIGHT.")
		}
		return
	}
	if !m.GitHub.Equal(source) || !m.Name.Equal(name) {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", "The deployed Flight name or source differs from the plan. Check the current version and confirm that only one workflow manages this Flight.")
		return
	}
	diags.Append(state.Set(ctx, &m)...)
}

func (r *githubFlightResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m githubFlightModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.read(ctx, &m, &resp.Diagnostics) {
		if !resp.Diagnostics.HasError() {
			resp.State.RemoveResource(ctx)
		}
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *githubFlightResource) read(ctx context.Context, m *githubFlightModel, diags *diag.Diagnostics) bool {
	client := r.sql(ctx, diags)
	if client == nil || !validateUUIDString(m.ID.ValueString(), "Flight ID", diags) {
		return false
	}
	for _, fn := range []string{"md_get_flight", "md_get_flight_version"} {
		if !r.sqlFunctionAvailable(ctx, client, diags, fn, githubFlightType) {
			return false
		}
	}
	// The cron is computed here, so read even a disabled schedule's stored expression.
	summary := flightModel{ID: m.ID, ScheduleCron: types.StringUnknown()}
	if !readFlightSummary(ctx, client, &summary, diags) {
		return false
	}
	if summary.CurrentVersion.IsNull() {
		diags.AddError("Unable to read MotherDuck Flight version", "MotherDuck did not return a current version for the Flight.")
		return false
	}
	// Read only provenance. Python and runtime configuration stay out of state.
	query := fmt.Sprintf("SELECT origin.github.repo_full_name, origin.github.path, origin.github.ref, origin.github.commit_sha, origin.github.tree_sha FROM MD_GET_FLIGHT_VERSION(flight_id := %s::UUID, version_number := %d)", sqlbuild.StringLiteral(m.ID.ValueString()), summary.CurrentVersion.ValueInt64())
	var repo, folder, ref, commit, tree stdsql.NullString
	if err := retry.SQL(ctx, func() error {
		return client.QueryRow(ctx, query).Scan(&repo, &folder, &ref, &commit, &tree)
	}); err != nil {
		diags.AddError("Unable to read MotherDuck Flight version", err.Error())
		return false
	}
	m.Name, m.CurrentVersion, m.Status, m.OwnerName = summary.Name, summary.CurrentVersion, summary.Status, summary.OwnerName
	m.ScheduleCron, m.ScheduleStatus = summary.ScheduleCron, summary.ScheduleStatus
	m.GitHub = m.sourceFromOrigin(repo.String, ref.String, folder.String)
	m.ResolvedRef, m.CommitSHA, m.TreeSHA = nullString(ref), nullString(commit), nullString(tree)
	return true
}

// An omitted ref resolves to a branch. Keep the configured spelling while
// that branch matches. Import records the explicit ref. A direct version has
// no origin, so the next plan restores the configured source in place.
func (m githubFlightModel) sourceFromOrigin(repo, ref, folder string) types.String {
	if repo == "" {
		return types.StringNull()
	}
	location, _, _ := strings.Cut(m.GitHub.ValueString(), ":")
	configuredRepo, _, explicitRef := strings.Cut(location, "@")
	// GitHub treats repository names as case-insensitive. An unchanged
	// folder can keep the spelling recorded on an earlier version.
	spec := repo
	if strings.EqualFold(repo, configuredRepo) {
		spec = configuredRepo
	}
	changedRef := m.ResolvedRef.ValueString() != "" && m.ResolvedRef.ValueString() != ref
	if explicitRef || location == "" || changedRef {
		spec += "@" + ref
	}
	if folder != "" {
		spec += ":" + folder
	}
	return types.StringValue(spec)
}

func (r *githubFlightResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.deleteFlight(ctx, req, resp, githubFlightType)
}

func (r *githubFlightResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importUUIDID(ctx, req.ID, resp)
}
