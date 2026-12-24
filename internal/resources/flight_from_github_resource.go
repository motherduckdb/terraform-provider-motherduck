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
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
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
	Link            types.Bool   `tfsdk:"link"`
	LinkState       types.String `tfsdk:"link_state"`
	LinkError       types.String `tfsdk:"link_error"`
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
		MarkdownDescription: "Manages one MotherDuck Flight from a GitHub folder. MotherDuck reads the folder on create and update. Refresh reads the deployed version without contacting GitHub. Set `link` to let MotherDuck sync the Flight when the folder changes.",
		Attributes: map[string]schema.Attribute{
			"id":               schema.StringAttribute{Computed: true, PlanModifiers: stringUseStateForUnknown(), MarkdownDescription: "Flight UUID assigned by MotherDuck."},
			"name":             schema.StringAttribute{Required: true, MarkdownDescription: "Flight name. Overrides the folder metadata."},
			"github":           schema.StringAttribute{Required: true, MarkdownDescription: "Source folder in the form `owner/repo[@ref][:path]`. Omit the ref for the default branch and the path for the repository root. Pin a commit SHA for reproducible deployments."},
			"include_config":   schema.BoolAttribute{Optional: true, MarkdownDescription: "Apply runtime settings from the folder when syncing. Defaults to false. Turning this off leaves existing settings in place."},
			"include_schedule": schema.BoolAttribute{Optional: true, MarkdownDescription: "Apply the schedule from the folder when syncing. Defaults to false. Turning this off leaves the current schedule in place."},
			"sync_revision":    schema.StringAttribute{Optional: true, MarkdownDescription: "Change this value to read a moving ref again. Terraform keeps this value in state. Only the ref in `github` selects the source."},
			"link":             schema.BoolAttribute{Optional: true, MarkdownDescription: "Link the Flight to the folder so MotherDuck syncs it after each push. Requires a branch or tag, not a commit SHA. `false` removes an existing link and keeps the deployed version. When omitted, Terraform leaves any link as it is, so set `false` to unlink before removing this argument."},
			"link_state":       schema.StringAttribute{Computed: true, MarkdownDescription: "State of the GitHub link: `in_sync`, `syncing`, `sync_failed`, `folder_not_found`, `broken` or `paused`. Null when the Flight is not linked."},
			"link_error":       schema.StringAttribute{Computed: true, MarkdownDescription: "Why the last sync of the link failed. Null when the last sync succeeded or the Flight is not linked."},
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

var githubCommitSHA = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// splitGitHubFolder cuts owner/repo[@ref][:path]. A path can contain @, so the
// path is cut first.
func splitGitHubFolder(spec string) (repo, ref, folder string) {
	location, folder, _ := strings.Cut(spec, ":")
	repo, ref, _ = strings.Cut(location, "@")
	return repo, ref, folder
}

// A link follows a branch or a tag.
func linkableGitHubRef(ref string) bool {
	if strings.HasPrefix(ref, "refs/") {
		return shortGitHubRef(ref) != ref
	}
	return !githubCommitSHA.MatchString(ref)
}

func shortGitHubRef(ref string) string {
	for _, prefix := range []string{"refs/heads/", "refs/tags/"} {
		if short, ok := strings.CutPrefix(ref, prefix); ok && short != "" {
			return short
		}
	}
	return ref
}

// sameGitHubRef treats main and refs/heads/main as one ref. A link and its
// syncs record the qualified form, and a direct read records the ref as typed.
// Two qualified refs must match exactly, because a branch and a tag can share
// a name.
func sameGitHubRef(a, b string) bool {
	if a == b {
		return true
	}
	aShort, bShort := shortGitHubRef(a), shortGitHubRef(b)
	return aShort == bShort && (aShort == a) != (bShort == b)
}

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
	if _, ref, _ := splitGitHubFolder(m.GitHub.ValueString()); m.Link.ValueBool() && !m.GitHub.IsUnknown() && !linkableGitHubRef(ref) {
		diags.AddAttributeError(path.Root("github"), "Invalid MotherDuck Flight GitHub link", "A linked Flight follows a branch or a tag. Replace the commit SHA with a branch or tag, or remove link to keep the Flight on one commit.")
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
	if m.Name.IsUnknown() || m.GitHub.IsUnknown() || m.IncludeSchedule.IsUnknown() || m.IncludeConfig.IsUnknown() || m.SyncRevision.IsUnknown() || m.Link.IsUnknown() {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", "Resolve the Flight name, folder and sync options before applying.")
		return
	}
	m.validate(diags)
	if diags.HasError() {
		return
	}
	client := r.sql(ctx, diags)
	if client == nil {
		return
	}
	functions := []string{"md_create_flight_from_github", "md_get_flight", "md_get_flight_version"}
	if prior != nil {
		functions[0] = "md_update_flight_from_github"
	}
	if m.Link.ValueBool() {
		functions = append(functions, "md_link_flight_to_github", "md_unlink_flight_from_github", "md_update_flight")
	}
	for _, fn := range functions {
		if !r.sqlFunctionAvailable(ctx, client, diags, fn, githubFlightType) {
			return
		}
	}
	if prior == nil {
		id, ok := writeGitHubFlight(ctx, client, "MD_CREATE_FLIGHT_FROM_GITHUB", m.folderArgs(true), diags)
		if !ok {
			return
		}
		// Save the ID before linking or reading, so a later failure leaves a
		// tainted resource instead of an orphaned Flight.
		m.ID = types.StringValue(id)
		diags.Append(state.SetAttribute(ctx, path.Root("id"), id)...)
		if diags.HasError() || (m.Link.ValueBool() && !m.linkFlight(ctx, client, diags)) {
			return
		}
	} else {
		var priorName, priorGitHub types.String
		diags.Append(prior.GetAttribute(ctx, path.Root("id"), &m.ID)...)
		diags.Append(prior.GetAttribute(ctx, path.Root("name"), &priorName)...)
		diags.Append(prior.GetAttribute(ctx, path.Root("github"), &priorGitHub)...)
		if diags.HasError() || !validateUUIDString(m.ID.ValueString(), "Flight ID", diags) ||
			!r.updateGitHubFlight(ctx, client, &m, priorGitHub.ValueString(), !m.Name.Equal(priorName), diags) {
			return
		}
	}
	link := m.Link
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
	if !m.Link.Equal(link) {
		diags.AddError("Unable to link MotherDuck Flight to GitHub", "The GitHub link differs from the plan after the update. Check link_state and confirm that only one workflow manages this Flight.")
		return
	}
	diags.Append(state.Set(ctx, &m)...)
}

// folderArgs names the folder and what to copy from it. The link function
// takes no Flight name.
func (m githubFlightModel) folderArgs(named bool) map[string]string {
	args := map[string]string{
		"github":           sqlbuild.StringLiteral(m.GitHub.ValueString()),
		"include_config":   sqlbuild.BoolLiteral(m.IncludeConfig.ValueBool()),
		"include_schedule": sqlbuild.BoolLiteral(m.IncludeSchedule.ValueBool()),
	}
	if named {
		args["name"] = sqlbuild.StringLiteral(m.Name.ValueString())
	}
	if !m.ID.IsNull() && !m.ID.IsUnknown() {
		args["flight_id"] = m.idArg()
	}
	return args
}

func (m githubFlightModel) idArg() string {
	return sqlbuild.StringLiteral(m.ID.ValueString()) + "::UUID"
}

// A lost response can follow a successful write. Never replay it.
func writeGitHubFlight(ctx context.Context, client providerctx.SQLClient, function string, args map[string]string, diags *diag.Diagnostics) (string, bool) {
	var id string
	if err := client.QueryRow(ctx, "SELECT flight_id::VARCHAR FROM "+function+sqlbuild.NamedArgs(args)).Scan(&id); err != nil {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", err.Error())
		return "", false
	}
	return id, true
}

func (m githubFlightModel) write(ctx context.Context, client providerctx.SQLClient, function string, args map[string]string, diags *diag.Diagnostics) bool {
	id, ok := writeGitHubFlight(ctx, client, function, args, diags)
	if ok && !strings.EqualFold(id, m.ID.ValueString()) {
		diags.AddError("Unable to sync MotherDuck Flight from GitHub", "MotherDuck returned a different Flight ID. Check the deployed Flight before retrying.")
		return false
	}
	return ok
}

// linkFlight syncs the Flight from the folder and links it.
func (m githubFlightModel) linkFlight(ctx context.Context, client providerctx.SQLClient, diags *diag.Diagnostics) bool {
	return m.write(ctx, client, "MD_LINK_FLIGHT_TO_GITHUB", m.folderArgs(false), diags)
}

// updateGitHubFlight picks the write the live link allows. MotherDuck refuses
// to read a named folder into a linked Flight, and a link cannot be edited.
func (r *githubFlightResource) updateGitHubFlight(ctx context.Context, client providerctx.SQLClient, m *githubFlightModel, priorGitHub string, renamed bool, diags *diag.Diagnostics) bool {
	live, ok := readGitHubLink(ctx, client, m.ID.ValueString(), diags)
	if !ok {
		return false
	}
	if live != nil && live.paused() && m.Link.ValueBool() {
		diags.AddAttributeError(path.Root("link"), "MotherDuck Flight GitHub link is paused", "Someone paused this link, and the Flight can hold edits that a sync would replace. Resume it with MD_RESUME_FLIGHT_GITHUB_LINK to sync from GitHub again, or set link to false to manage the folder without a link.")
		return false
	}
	if live != nil && !m.Link.IsNull() && (!m.Link.ValueBool() || !live.matches(*m, priorGitHub)) {
		if !r.sqlFunctionAvailable(ctx, client, diags, "md_unlink_flight_from_github", githubFlightType) ||
			!m.write(ctx, client, "MD_UNLINK_FLIGHT_FROM_GITHUB", map[string]string{"flight_id": m.idArg()}, diags) {
			return false
		}
		live = nil
	}
	switch {
	case live != nil && !live.paused() && live.matches(*m, priorGitHub):
		// Without a folder, MotherDuck syncs from the link.
		return m.write(ctx, client, "MD_UPDATE_FLIGHT_FROM_GITHUB", map[string]string{
			"flight_id": m.idArg(), "name": sqlbuild.StringLiteral(m.Name.ValueString()),
		}, diags)
	case m.Link.ValueBool():
		if !m.linkFlight(ctx, client, diags) {
			return false
		}
		if !renamed {
			return true
		}
		return m.write(ctx, client, "MD_UPDATE_FLIGHT", map[string]string{
			"flight_id": m.idArg(), "name": sqlbuild.StringLiteral(m.Name.ValueString()),
		}, diags)
	default:
		return m.write(ctx, client, "MD_UPDATE_FLIGHT_FROM_GITHUB", m.folderArgs(true), diags)
	}
}

type githubLink struct {
	repo, ref, folder              string
	includeConfig, includeSchedule bool
	state, err                     stdsql.NullString
}

func (l githubLink) paused() bool { return strings.EqualFold(l.state.String, "paused") }

// matches reports whether the link already follows the planned folder with the
// planned options. An omitted ref means the default branch, which the link
// resolved only if the prior source omitted the ref too.
func (l githubLink) matches(m githubFlightModel, priorGitHub string) bool {
	repo, ref, folder := splitGitHubFolder(m.GitHub.ValueString())
	priorRepo, priorRef, _ := splitGitHubFolder(priorGitHub)
	sameRef := sameGitHubRef(l.ref, ref)
	if ref == "" {
		sameRef = priorRepo != "" && priorRef == ""
	}
	return strings.EqualFold(l.repo, repo) && sameRef && l.folder == folder &&
		l.includeConfig == m.IncludeConfig.ValueBool() && l.includeSchedule == m.IncludeSchedule.ValueBool()
}

// readGitHubLink returns nil for a Flight without a link. Clients that cannot
// link a Flight have no github_link column either.
func readGitHubLink(ctx context.Context, client providerctx.SQLClient, id string, diags *diag.Diagnostics) (*githubLink, bool) {
	available, err := sqlFunctionExists(ctx, client, "md_link_flight_to_github")
	if err != nil {
		diags.AddError("Unable to inspect MotherDuck SQL functions", err.Error())
		return nil, false
	}
	if !available {
		return nil, true
	}
	var link githubLink
	var repo, ref, folder stdsql.NullString
	var config, schedule stdsql.NullBool
	query := "SELECT github_link.repo_full_name, github_link.ref, github_link.path, github_link.include_config, github_link.include_schedule, github_link.state, github_link.error FROM MD_GET_FLIGHT(flight_id := " + sqlbuild.StringLiteral(id) + "::UUID)"
	if err := retry.SQL(ctx, func() error {
		return client.QueryRow(ctx, query).Scan(&repo, &ref, &folder, &config, &schedule, &link.state, &link.err)
	}); err != nil {
		diags.AddError("Unable to read MotherDuck Flight GitHub link", err.Error())
		return nil, false
	}
	if repo.String == "" {
		return nil, true
	}
	link.repo, link.ref, link.folder = repo.String, ref.String, folder.String
	link.includeConfig, link.includeSchedule = config.Bool, schedule.Bool
	return &link, true
}

// Null and false both leave an option off, so keep the configured spelling.
func syncOptionFromLink(current types.Bool, live bool) types.Bool {
	if current.ValueBool() == live {
		return current
	}
	return types.BoolValue(live)
}

func (r *githubFlightResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	ctx = sqlfunc.WithCache(ctx)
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
	link, ok := readGitHubLink(ctx, client, m.ID.ValueString(), diags)
	if !ok {
		return false
	}
	m.LinkState, m.LinkError = types.StringNull(), types.StringNull()
	if link != nil {
		m.LinkState, m.LinkError = nullString(link.state), nullString(link.err)
	}
	if link != nil && m.Link.ValueBool() {
		// The link owns the source. A paused Flight can hold a direct edit
		// that no longer records where it came from.
		m.GitHub = m.sourceFromOrigin(link.repo, link.ref, link.folder)
		m.IncludeConfig = syncOptionFromLink(m.IncludeConfig, link.includeConfig)
		m.IncludeSchedule = syncOptionFromLink(m.IncludeSchedule, link.includeSchedule)
	} else {
		m.GitHub = m.sourceFromOrigin(repo.String, ref.String, folder.String)
	}
	if !m.Link.IsNull() {
		m.Link = types.BoolValue(link != nil)
	}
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
	configuredRepo, configuredRef, _ := splitGitHubFolder(m.GitHub.ValueString())
	// GitHub treats repository names as case-insensitive. An unchanged
	// folder can keep the spelling recorded on an earlier version.
	spec := repo
	if strings.EqualFold(repo, configuredRepo) {
		spec = configuredRepo
	}
	resolved := m.ResolvedRef.ValueString()
	changedRef := resolved != "" && !sameGitHubRef(resolved, ref)
	switch {
	case configuredRef != "" && sameGitHubRef(configuredRef, ref):
		spec += "@" + configuredRef
	case ref != "" && (configuredRef != "" || configuredRepo == "" || changedRef):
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
