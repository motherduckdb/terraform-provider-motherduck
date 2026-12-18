package resources

import (
	"context"
	stdsql "database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"

	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/tfvalidators"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type deadlineFlightClient struct {
	providerctx.SQLClient
	t       *testing.T
	queried bool
}

func TestFlightRunWaitPolicyDoesNotReplaceExecution(t *testing.T) {
	var resp resource.SchemaResponse
	NewFlightRunResource().Schema(t.Context(), resource.SchemaRequest{}, &resp)
	if resp.Schema.DeprecationMessage == "" {
		t.Fatal("run resource must explain its deprecation")
	}
	if len(resp.Schema.Attributes["wait_for_status"].(schema.StringAttribute).PlanModifiers) != 0 {
		t.Fatal("wait status must not replace an execution")
	}
	for _, name := range []string{"poll_interval_seconds", "timeout_seconds"} {
		if len(resp.Schema.Attributes[name].(schema.Int64Attribute).PlanModifiers) != 0 {
			t.Fatalf("%s must not replace an execution", name)
		}
	}
	if len(resp.Schema.Attributes["flight_id"].(schema.StringAttribute).PlanModifiers) == 0 {
		t.Fatal("changing Flight identity must still replace the run")
	}
}

func (c *deadlineFlightClient) Available() bool { return true }
func (c *deadlineFlightClient) QueryRow(ctx context.Context, _ string, _ ...any) mdsql.RowScanner {
	c.queried = true
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 2*time.Second {
		c.t.Error("Flight status query must inherit the configured two-second deadline")
	}
	return failedFlightRow{}
}

type failedFlightRow struct{}

func (failedFlightRow) Scan(...any) error { return context.DeadlineExceeded }

func TestFlightWaitBoundsStatusQuery(t *testing.T) {
	client := &deadlineFlightClient{t: t}
	r := &flightRunResource{baseResource: baseResource{provider: &providerctx.Context{SQL: client}}}
	model := flightRunModel{
		Status: types.StringValue("RUNNING"), WaitForStatus: types.StringValue("succeeded"),
		TimeoutSeconds: types.Int64Value(2), PollIntervalSeconds: types.Int64Value(1),
	}
	var diags diag.Diagnostics
	r.waitForFlightRun(context.Background(), &model, flightRunLookup{listing: true}, &diags)
	if !client.queried || !diags.HasError() {
		t.Fatal("expected failed status query")
	}
}

type recordingDiveStatusClient struct {
	query string
	err   error
}

func (c *recordingDiveStatusClient) QueryRowsJSON(_ context.Context, query string, _ ...any) (string, error) {
	c.query = query
	return "[]", c.err
}

func TestAppResourceUUIDValidator(t *testing.T) {
	ctx := context.Background()
	v := tfvalidators.UUID()

	tests := map[string]struct {
		value   types.String
		wantErr bool
	}{
		"uuid":                {value: types.StringValue("123e4567-e89b-42d3-a456-426614174000"), wantErr: false},
		"leading whitespace":  {value: types.StringValue(" 123e4567-e89b-42d3-a456-426614174000"), wantErr: true},
		"trailing whitespace": {value: types.StringValue("123e4567-e89b-42d3-a456-426614174000 "), wantErr: true},
		"bad":                 {value: types.StringValue("not-a-uuid"), wantErr: true},
		"unknown":             {value: types.StringUnknown(), wantErr: false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var resp validator.StringResponse
			v.ValidateString(ctx, validator.StringRequest{
				Path:        path.Root("id"),
				ConfigValue: tc.value,
			}, &resp)
			if gotErr := resp.Diagnostics.HasError(); gotErr != tc.wantErr {
				t.Fatalf("diagnostics error = %t, want %t: %v", gotErr, tc.wantErr, resp.Diagnostics)
			}
		})
	}
}

func TestAppResourceImportsRejectInvalidUUIDs(t *testing.T) {
	for name, res := range map[string]resource.Resource{
		"dive":               NewDiveResource(),
		"flight":             NewFlightResource(),
		"flight_from_github": NewFlightFromGitHubResource(),
	} {
		t.Run(name, func(t *testing.T) {
			for _, id := range []string{"not-a-uuid", " 123e4567-e89b-42d3-a456-426614174000", "123e4567-e89b-42d3-a456-426614174000 "} {
				var resp resource.ImportStateResponse
				res.(resource.ResourceWithImportState).ImportState(context.Background(), resource.ImportStateRequest{ID: id}, &resp)
				if !resp.Diagnostics.HasError() {
					t.Fatalf("expected import diagnostics for %q", id)
				}
			}
		})
	}
}

func TestFlightRunSchemaValidatesFlightID(t *testing.T) {
	var schemaResp resource.SchemaResponse
	NewFlightRunResource().Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
	}

	flightID, ok := schemaResp.Schema.Attributes["flight_id"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("flight_id attribute = %T, want schema.StringAttribute", schemaResp.Schema.Attributes["flight_id"])
	}
	if len(flightID.Validators) == 0 {
		t.Fatal("flight_id should have UUID validators")
	}

	var validatorResp validator.StringResponse
	for _, v := range flightID.Validators {
		v.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("flight_id"),
			ConfigValue: types.StringValue("not-a-uuid"),
		}, &validatorResp)
	}
	if !validatorResp.Diagnostics.HasError() {
		t.Fatal("expected invalid flight_id diagnostics")
	}
}

func TestDiveRequiredResourcesAreSensitive(t *testing.T) {
	var schemaResp resource.SchemaResponse
	NewDiveResource().Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
	}

	resources, ok := schemaResp.Schema.Attributes["required_resources"].(schema.ListNestedAttribute)
	if !ok {
		t.Fatalf("required_resources attribute = %T, want schema.ListNestedAttribute", schemaResp.Schema.Attributes["required_resources"])
	}
	if !resources.Sensitive {
		t.Fatal("required_resources should be sensitive because it contains share URLs")
	}
	url, ok := resources.NestedObject.Attributes["url"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("required_resources.url attribute = %T, want schema.StringAttribute", resources.NestedObject.Attributes["url"])
	}
	if !url.Sensitive {
		t.Fatal("required_resources.url should be sensitive so motherduck_share.url can flow into it")
	}
}

type diveReadbackClient struct{}

func (diveReadbackClient) Available() bool                                      { return true }
func (diveReadbackClient) AttachDatabase(context.Context, string) error         { return nil }
func (diveReadbackClient) Close() error                                         { return nil }
func (diveReadbackClient) Exists(context.Context, string, ...any) (bool, error) { return true, nil }
func (diveReadbackClient) QueryRowsJSON(context.Context, string, ...any) (string, error) {
	return "[]", nil
}
func (diveReadbackClient) Exec(context.Context, string, ...any) error { return nil }
func (diveReadbackClient) ScalarString(context.Context, string, ...any) (string, error) {
	return "", nil
}
func (diveReadbackClient) WithDatabaseUse(context.Context, string, func(func(string, ...any) error) error) error {
	return nil
}
func (diveReadbackClient) QueryRow(context.Context, string, ...any) mdsql.RowScanner {
	return diveReadbackRow{}
}

type diveReadbackRow struct{}

// diveLiveResourcesJSON is MD_GET_DIVE version_required_resources for one
// share mounted under the alias wiki. MotherDuck rewrites the share URL to use
// the share name.
const diveLiveResourcesJSON = `[{"name":"wiki_share","alias":"wiki","url":"md:_share/wiki_share/0f1e2d3c","id":"00000000-0000-4000-8000-000000000001","resource_type":"share"}]`

func (diveReadbackRow) Scan(dest ...any) error {
	values := []any{"Audit Dive", "", int64(2), "created", "updated", "00000000-0000-4000-8000-0000000000aa", "owner", "content", "Release notes", "version-created", int64(3), diveLiveResourcesJSON, "ready", "changed", "00000000-0000-4000-8000-000000000000", int64(2)}
	for i, value := range values {
		switch target := dest[i].(type) {
		case *stdsql.NullString:
			target.Valid = true
			target.String = value.(string)
		case *stdsql.NullInt64:
			target.Valid = true
			target.Int64 = value.(int64)
		}
	}
	return nil
}

func TestReadDiveRecoversAPIVersionAndRequiredResources(t *testing.T) {
	ctx := context.Background()
	resource := &diveResource{baseResource: baseResource{provider: &providerctx.Context{SQL: diveReadbackClient{}}}}
	objectType := diveRequiredResourceObjectType()
	imported := diveModel{ID: types.StringValue("123e4567-e89b-42d3-a456-426614174000"), APIVersion: types.Int64Null(), RequiredResources: types.ListNull(objectType)}
	var diags diag.Diagnostics
	if !resource.readDive(ctx, &imported, &diags) || diags.HasError() {
		t.Fatalf("readDive diagnostics: %v", diags)
	}
	if got := imported.APIVersion.ValueInt64(); got != 3 {
		t.Fatalf("imported api_version = %d, want 3 from MD_GET_DIVE", got)
	}
	want, _ := types.ListValueFrom(ctx, objectType, []diveRequiredResourceModel{{Alias: types.StringValue("wiki"), URL: types.StringValue("md:_share/wiki_share/0f1e2d3c"), ResourceType: types.StringValue("share")}})
	if !imported.RequiredResources.Equal(want) {
		t.Fatalf("imported required_resources = %s, want %s", imported.RequiredResources, want)
	}
	if imported.VersionDescription.ValueString() != "Release notes" || imported.OwnerID.ValueString() != "00000000-0000-4000-8000-0000000000aa" || imported.VersionCreatedAt.ValueString() != "version-created" {
		t.Fatalf("imported version_description %s, owner_id %s, version_created_at %s", imported.VersionDescription, imported.OwnerID, imported.VersionCreatedAt)
	}

	configuredURL := "md:_share/wiki_db/0F1E2D3C"
	configured, _ := types.ListValueFrom(ctx, objectType, []diveRequiredResourceModel{{Alias: types.StringValue("wiki"), URL: types.StringValue(configuredURL)}})
	managed := diveModel{ID: imported.ID, APIVersion: types.Int64Value(3), RequiredResources: configured}
	if !resource.readDive(ctx, &managed, &diags) || diags.HasError() {
		t.Fatalf("readDive diagnostics: %v", diags)
	}
	wantManaged, _ := types.ListValueFrom(ctx, objectType, []diveRequiredResourceModel{{Alias: types.StringValue("wiki"), URL: types.StringValue(configuredURL), ResourceType: types.StringValue("share")}})
	if !managed.RequiredResources.Equal(wantManaged) {
		t.Fatalf("an equivalent share URL should keep its configured spelling and read its type, got %s", managed.RequiredResources)
	}
}

func TestDiveRequiredResourcesFromLiveReportsDrift(t *testing.T) {
	ctx := context.Background()
	objectType := diveRequiredResourceObjectType()
	prior, _ := types.ListValueFrom(ctx, objectType, []diveRequiredResourceModel{{Alias: types.StringValue("wiki"), URL: types.StringValue("md:_share/wiki_share/other-token")}})
	var diags diag.Diagnostics
	got, ok := diveRequiredResourcesFromLive(ctx, prior, stdsql.NullString{String: diveLiveResourcesJSON, Valid: true}, &diags)
	if !ok || diags.HasError() {
		t.Fatal(diags)
	}
	if got.Equal(prior) {
		t.Fatal("a different share token must surface as drift")
	}
	emptyPrior := types.ListValueMust(objectType, []attr.Value{})
	for name, tc := range map[string]struct {
		prior types.List
		want  types.List
	}{
		"unset stays null":        {prior: types.ListNull(objectType), want: types.ListNull(objectType)},
		"empty list stays empty":  {prior: emptyPrior, want: emptyPrior},
		"removed mounts go empty": {prior: prior, want: emptyPrior},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := diveRequiredResourcesFromLive(ctx, tc.prior, stdsql.NullString{String: "[]", Valid: true}, &diags)
			if !ok || !got.Equal(tc.want) {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
	alias, _ := diveRequiredResourcesFromLive(ctx, types.ListNull(objectType), stdsql.NullString{String: `[{"name":"analytics","alias":null,"url":"md:analytics"}]`, Valid: true}, &diags)
	wantAlias, _ := types.ListValueFrom(ctx, objectType, []diveRequiredResourceModel{{Alias: types.StringValue("analytics"), URL: types.StringValue("md:analytics")}})
	if !alias.Equal(wantAlias) {
		t.Fatalf("a mount without an alias should read its name, got %s", alias)
	}
}

func TestDiveResourceURLsEquivalent(t *testing.T) {
	for _, tc := range []struct {
		configured, live string
		want             bool
	}{
		{"md:analytics", "md:analytics", true},
		{"md:Analytics", "md:analytics", true},
		{"md:analytics", "md:other", false},
		{"md:_share/db/abc", "md:_share/share_name/ABC", true},
		{"md:_share/db/abc", "md:_share/db/def", false},
		{"md:_share/db/", "md:_share/other/", false},
		{"md:abc", "md:_share/db/abc", false},
	} {
		if got := diveResourceURLsEquivalent(tc.configured, tc.live); got != tc.want {
			t.Fatalf("diveResourceURLsEquivalent(%q, %q) = %v, want %v", tc.configured, tc.live, got, tc.want)
		}
	}
}

func TestDiveContentArgsIgnoresUnknownAPIVersion(t *testing.T) {
	plan := &diveModel{Content: types.StringValue("content"), APIVersion: types.Int64Unknown()}
	state := &diveModel{Content: types.StringValue("content"), APIVersion: types.Int64Value(1)}
	if _, update := diveContentArgs(context.Background(), plan, state, &diag.Diagnostics{}); update {
		t.Fatal("an unconfigured api_version must not trigger a content update")
	}
	plan.Content = types.StringValue("new content")
	args, update := diveContentArgs(context.Background(), plan, state, &diag.Diagnostics{})
	if !update {
		t.Fatal("changed content should update")
	}
	if _, sent := args["api_version"]; sent {
		t.Fatalf("an unconfigured api_version must be left to MotherDuck, got %v", args)
	}
}

func TestDiveImportedAPIVersionGetsOneCorrectiveUpdateThenConverges(t *testing.T) {
	plan := &diveModel{Content: types.StringValue("content"), APIVersion: types.Int64Value(1)}
	imported := &diveModel{Content: types.StringValue("content"), APIVersion: types.Int64Null()}
	args, update := diveContentArgs(context.Background(), plan, imported, &diag.Diagnostics{})
	if !update || args["api_version"] != "1" {
		t.Fatalf("imported api_version correction = %#v, update=%v. Want one update with api_version 1", args, update)
	}
	refreshed := &diveModel{Content: types.StringValue("content"), APIVersion: types.Int64Value(1)}
	if _, update = diveContentArgs(context.Background(), plan, refreshed, &diag.Diagnostics{}); update {
		t.Fatal("matching api_version after corrective update should converge to no update")
	}
}

func TestDiveStatusSchemaValidatesLifecycleValues(t *testing.T) {
	var schemaResp resource.SchemaResponse
	NewDiveResource().Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
	}

	status, ok := schemaResp.Schema.Attributes["status"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("status attribute = %T, want schema.StringAttribute", schemaResp.Schema.Attributes["status"])
	}
	if !status.Optional || !status.Computed {
		t.Fatal("status should be optional and computed so omitted configuration uses the live default")
	}
	if len(status.PlanModifiers) == 0 {
		t.Fatal("status should preserve live state when the planned value is unknown")
	}

	for _, tc := range []struct {
		value   string
		wantErr bool
	}{
		{value: "draft"},
		{value: "ready"},
		{value: "endorsed"},
		{value: "archived"},
		{value: "published", wantErr: true},
	} {
		var validatorResp validator.StringResponse
		for _, v := range status.Validators {
			v.ValidateString(context.Background(), validator.StringRequest{
				Path:        path.Root("status"),
				ConfigValue: types.StringValue(tc.value),
			}, &validatorResp)
		}
		if gotErr := validatorResp.Diagnostics.HasError(); gotErr != tc.wantErr {
			t.Fatalf("status %q diagnostics error = %t, want %t: %v", tc.value, gotErr, tc.wantErr, validatorResp.Diagnostics)
		}
	}
}

func TestDiveStatusChanged(t *testing.T) {
	if diveStatusChanged(types.StringNull(), types.StringValue("draft")) {
		t.Fatal("unconfigured status should not trigger an update")
	}
	if diveStatusChanged(types.StringUnknown(), types.StringValue("draft")) {
		t.Fatal("unknown status should not trigger an update")
	}
	if diveStatusChanged(types.StringValue("ready"), types.StringValue("ready")) {
		t.Fatal("equal status should not trigger an update")
	}
	if !diveStatusChanged(types.StringValue("archived"), types.StringValue("ready")) {
		t.Fatal("changed configured status should trigger an update")
	}
}

func TestUpdateDiveStatusBuildsPublicFunctionCall(t *testing.T) {
	client := &recordingDiveStatusClient{}
	var diags diag.Diagnostics
	resource := &diveResource{}
	if !resource.updateDiveStatus(context.Background(), client, "123e4567-e89b-42d3-a456-426614174000", "ready", &diags) {
		t.Fatalf("updateDiveStatus diagnostics: %v", diags)
	}
	want := "SELECT * FROM MD_UPDATE_DIVE_STATUS(id := '123e4567-e89b-42d3-a456-426614174000'::UUID, status := 'ready')"
	if client.query != want {
		t.Fatalf("updateDiveStatus query = %q, want %q", client.query, want)
	}

	client.err = errors.New("permission denied")
	if resource.updateDiveStatus(context.Background(), client, "123e4567-e89b-42d3-a456-426614174000", "endorsed", &diags) {
		t.Fatal("updateDiveStatus should report client errors")
	}
	if !diags.HasError() {
		t.Fatal("expected updateDiveStatus diagnostics")
	}
}

func TestDiveRequiredResourcesArg(t *testing.T) {
	ctx := context.Background()
	objectType := diveRequiredResourceObjectType()
	resourceValue, objectDiags := types.ObjectValue(objectType.AttrTypes, map[string]attr.Value{
		"alias":         types.StringValue("wiki'pageviews"),
		"url":           types.StringValue("md:_share/abc'def"),
		"resource_type": types.StringNull(),
	})
	if objectDiags.HasError() {
		t.Fatalf("object diagnostics: %v", objectDiags)
	}
	listValue, listDiags := types.ListValue(objectType, []attr.Value{resourceValue})
	if listDiags.HasError() {
		t.Fatalf("list diagnostics: %v", listDiags)
	}

	var diags diag.Diagnostics
	got, ok := diveRequiredResourcesArg(ctx, listValue, &diags)
	if !ok || diags.HasError() {
		t.Fatalf("diveRequiredResourcesArg diagnostics: %v", diags)
	}
	want := "[{alias: 'wiki''pageviews', url: 'md:_share/abc''def'}]"
	if got != want {
		t.Fatalf("diveRequiredResourcesArg() = %q, want %q", got, want)
	}
}

func TestDiveRequiredResourcesArgTypesEmptyList(t *testing.T) {
	ctx := context.Background()
	objectType := diveRequiredResourceObjectType()
	listValue, listDiags := types.ListValue(objectType, nil)
	if listDiags.HasError() {
		t.Fatalf("list diagnostics: %v", listDiags)
	}

	var diags diag.Diagnostics
	got, ok := diveRequiredResourcesArg(ctx, listValue, &diags)
	if !ok || diags.HasError() {
		t.Fatalf("diveRequiredResourcesArg diagnostics: %v", diags)
	}
	want := "[]::STRUCT(alias VARCHAR, url VARCHAR)[]"
	if got != want {
		t.Fatalf("diveRequiredResourcesArg() = %q, want %q", got, want)
	}
}

func TestFlightRunSchemaValidatesWaitOptions(t *testing.T) {
	var schemaResp resource.SchemaResponse
	NewFlightRunResource().Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
	}

	waitForStatus, ok := schemaResp.Schema.Attributes["wait_for_status"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("wait_for_status attribute = %T, want schema.StringAttribute", schemaResp.Schema.Attributes["wait_for_status"])
	}
	pollInterval, ok := schemaResp.Schema.Attributes["poll_interval_seconds"].(schema.Int64Attribute)
	if !ok {
		t.Fatalf("poll_interval_seconds attribute = %T, want schema.Int64Attribute", schemaResp.Schema.Attributes["poll_interval_seconds"])
	}
	timeout, ok := schemaResp.Schema.Attributes["timeout_seconds"].(schema.Int64Attribute)
	if !ok {
		t.Fatalf("timeout_seconds attribute = %T, want schema.Int64Attribute", schemaResp.Schema.Attributes["timeout_seconds"])
	}

	var waitResp validator.StringResponse
	for _, v := range waitForStatus.Validators {
		v.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("wait_for_status"),
			ConfigValue: types.StringValue("done"),
		}, &waitResp)
	}
	if !waitResp.Diagnostics.HasError() {
		t.Fatal("expected invalid wait_for_status diagnostics")
	}

	for _, attr := range []struct {
		name       string
		validators []validator.Int64
	}{
		{name: "poll_interval_seconds", validators: pollInterval.Validators},
		{name: "timeout_seconds", validators: timeout.Validators},
	} {
		var intResp validator.Int64Response
		for _, v := range attr.validators {
			v.ValidateInt64(context.Background(), validator.Int64Request{
				Path:        path.Root(attr.name),
				ConfigValue: types.Int64Value(0),
			}, &intResp)
		}
		if !intResp.Diagnostics.HasError() {
			t.Fatalf("expected invalid %s diagnostics", attr.name)
		}
	}
}

func TestNormalizeFlightRunStatus(t *testing.T) {
	tests := map[string]string{
		"succeeded":              "succeeded",
		" RUN_STATUS_SUCCEEDED ": "succeeded",
		"RUN_STATUS_FAILED":      "failed",
	}
	for input, want := range tests {
		if got := normalizeFlightRunStatus(input); got != want {
			t.Fatalf("normalizeFlightRunStatus(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestFlightRunFailedAcceptsRemoteEnumStatus(t *testing.T) {
	if !flightRunFailed("RUN_STATUS_FAILED") {
		t.Fatal("RUN_STATUS_FAILED should be treated as failed")
	}
	if flightRunFailed("RUN_STATUS_SUCCEEDED") {
		t.Fatal("RUN_STATUS_SUCCEEDED should not be treated as failed")
	}
}

func TestFlightConfigSchemasHaveValidators(t *testing.T) {
	for name, res := range map[string]resource.Resource{
		"flight":     NewFlightResource(),
		"flight_run": NewFlightRunResource(),
	} {
		t.Run(name, func(t *testing.T) {
			var schemaResp resource.SchemaResponse
			res.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
			if schemaResp.Diagnostics.HasError() {
				t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
			}

			config, ok := schemaResp.Schema.Attributes["config"].(schema.MapAttribute)
			if !ok {
				t.Fatalf("config attribute = %T, want schema.MapAttribute", schemaResp.Schema.Attributes["config"])
			}
			if len(config.Validators) == 0 {
				t.Fatal("config should validate Flight runtime parameter names")
			}
		})
	}
}

func TestFlightConfigMapValidator(t *testing.T) {
	ctx := context.Background()
	v := flightConfigMapValidator{}

	tests := map[string]struct {
		values  map[string]attr.Value
		wantErr bool
	}{
		"valid": {
			values:  map[string]attr.Value{"RUN_OVERRIDE": types.StringValue("2026-07-06")},
			wantErr: false,
		},
		"null value":    {values: map[string]attr.Value{"mode": types.StringNull()}, wantErr: true},
		"unknown value": {values: map[string]attr.Value{"mode": types.StringUnknown()}},
		"empty key": {
			values:  map[string]attr.Value{"": types.StringValue("value")},
			wantErr: true,
		},
		"reserved token": {
			values:  map[string]attr.Value{"MOTHERDUCK_TOKEN": types.StringValue("value")},
			wantErr: true,
		},
		"reserved flight marker": {
			values:  map[string]attr.Value{"MOTHERDUCK_FLIGHTS_RUN": types.StringValue("value")},
			wantErr: true,
		},
		"key with equals": {
			values:  map[string]attr.Value{"BAD=KEY": types.StringValue("value")},
			wantErr: true,
		},
		"key with null byte": {
			values:  map[string]attr.Value{"BAD\x00KEY": types.StringValue("value")},
			wantErr: true,
		},
		"value with null byte": {
			values:  map[string]attr.Value{"BAD_KEY": types.StringValue("bad\x00value")},
			wantErr: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			config, configDiags := types.MapValue(types.StringType, tc.values)
			if configDiags.HasError() {
				t.Fatalf("map diagnostics: %v", configDiags)
			}
			var resp validator.MapResponse
			v.ValidateMap(ctx, validator.MapRequest{
				Path:        path.Root("config"),
				ConfigValue: config,
			}, &resp)
			if gotErr := resp.Diagnostics.HasError(); gotErr != tc.wantErr {
				t.Fatalf("diagnostics error = %t, want %t: %v", gotErr, tc.wantErr, resp.Diagnostics)
			}
		})
	}
}

func TestOptionalConfigOwnedStringFromLiveKeepsNullWhenUnconfigured(t *testing.T) {
	got := optionalConfigOwnedStringFromLive(types.StringNull(), stdsql.NullString{
		String: "MotherDuck Flights",
		Valid:  true,
	})
	if !got.IsNull() {
		t.Fatalf("optionalConfigOwnedStringFromLive() = %q, want null", got.ValueString())
	}

	got = optionalConfigOwnedStringFromLive(types.StringValue("custom-token"), stdsql.NullString{
		String: "custom-token",
		Valid:  true,
	})
	if got.ValueString() != "custom-token" {
		t.Fatalf("optionalConfigOwnedStringFromLive() = %q, want custom-token", got.ValueString())
	}
}

// diveCreateOrphanClient answers MD_CREATE_DIVE with an ID and then reports
// that MD_GET_DIVE returned no row, simulating an eventually consistent read.
type diveCreateOrphanClient struct{ diveReadbackClient }

func (diveCreateOrphanClient) QueryRow(_ context.Context, query string, _ ...any) mdsql.RowScanner {
	if strings.Contains(query, "MD_CREATE_DIVE") {
		return diveCreatedRow{}
	}
	return errRowScanner{err: stdsql.ErrNoRows}
}

type diveCreatedRow struct{}

func (diveCreatedRow) Scan(dest ...any) error {
	*(dest[0].(*string)) = "123e4567-e89b-42d3-a456-426614174000"
	return nil
}

func TestDiveCreatePersistsIDWhenReadbackFails(t *testing.T) {
	ctx := context.Background()
	res := &diveResource{baseResource: baseResource{provider: &providerctx.Context{SQL: diveCreateOrphanClient{}}}}
	var schemaResp resource.SchemaResponse
	res.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", schemaResp.Diagnostics)
	}
	s := schemaResp.Schema

	planModel := diveModel{
		ID:                types.StringUnknown(),
		Title:             types.StringValue("Audit Dive"),
		Content:           types.StringValue("content"),
		RequiredResources: types.ListNull(diveRequiredResourceObjectType()),
		Status:            types.StringUnknown(),
		StatusChangedAt:   types.StringUnknown(),
		StatusSetBy:       types.StringUnknown(),
		StatusVersion:     types.Int64Unknown(),
		CurrentVersion:    types.Int64Unknown(),
		CreatedAt:         types.StringUnknown(),
		UpdatedAt:         types.StringUnknown(),
		OwnerName:         types.StringUnknown(),
	}
	plan := tfsdk.Plan{Schema: s}
	if diags := plan.Set(ctx, &planModel); diags.HasError() {
		t.Fatalf("plan set: %v", diags)
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	resp.State.Raw = tftypes.NewValue(s.Type().TerraformType(ctx), nil)
	res.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("create should fail when the Dive cannot be read back")
	}
	var id types.String
	if diags := resp.State.GetAttribute(ctx, path.Root("id"), &id); diags.HasError() {
		t.Fatalf("state id: %v", diags)
	}
	if id.ValueString() != "123e4567-e89b-42d3-a456-426614174000" {
		t.Fatalf("state id = %q, want the created Dive ID so the resource is tainted rather than orphaned", id.ValueString())
	}
}

// The live MD_GET_DIVE/MD_DELETE_DIVE surface reports absence as an Invalid
// Error, rather than DuckDB's Catalog Error.
type missingDiveClient struct {
	diveReadbackClient
	err error
}

func (c missingDiveClient) QueryRow(context.Context, string, ...any) mdsql.RowScanner {
	return errRowScanner{err: c.err}
}
func (c missingDiveClient) QueryRowsJSON(context.Context, string, ...any) (string, error) {
	return "", c.err
}
func TestDiveMissingRemoteLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		missing bool
	}{
		{"deleted", &duckdb.Error{Type: duckdb.ErrorTypeInvalid, Msg: "Invalid Error: MDExternalException: Could not find Dive"}, true},
		{"permission", &duckdb.Error{Type: duckdb.ErrorTypeInvalid, Msg: "Invalid Error: MDExternalException: Permission denied for Dive"}, false},
		{"other missing dependency", &duckdb.Error{Type: duckdb.ErrorTypeInvalid, Msg: "Invalid Error: MDExternalException: Could not find Dive dependency"}, false},
		{"missing function", &duckdb.Error{Type: duckdb.ErrorTypeCatalog, Msg: "Catalog Error: Table Function with name md_get_dive does not exist!"}, false},
		{"missing dependency", &duckdb.Error{Type: duckdb.ErrorTypeCatalog, Msg: "Catalog Error: Database reports not found"}, false},
		{"untyped", errors.New("Invalid Error: MDExternalException: Could not find Dive"), false},
		{"transport", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			res := &diveResource{baseResource: baseResource{provider: &providerctx.Context{SQL: missingDiveClient{err: tc.err}}}}
			var schemaResp resource.SchemaResponse
			res.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
			state := tfsdk.State{Schema: schemaResp.Schema}
			model := diveModel{ID: types.StringValue("123e4567-e89b-42d3-a456-426614174000"), Title: types.StringValue("test"), Content: types.StringValue("content"), RequiredResources: types.ListNull(diveRequiredResourceObjectType())}
			if d := state.Set(ctx, &model); d.HasError() {
				t.Fatal(d)
			}
			read := resource.ReadResponse{State: state}
			res.Read(ctx, resource.ReadRequest{State: state}, &read)
			if read.Diagnostics.HasError() == tc.missing {
				t.Fatalf("read diagnostics: %v", read.Diagnostics)
			}
			if read.State.Raw.IsNull() != tc.missing {
				t.Fatalf("state removed = %t, want %t", read.State.Raw.IsNull(), tc.missing)
			}
			deleted := resource.DeleteResponse{State: state}
			res.Delete(ctx, resource.DeleteRequest{State: state}, &deleted)
			if deleted.Diagnostics.HasError() == tc.missing {
				t.Fatalf("delete diagnostics: %v", deleted.Diagnostics)
			}
		})
	}
}

// TestDiveUpdateStatusFailureKeepsWrittenContent proves that a failed apply
// records a content write that succeeded before the status write failed. The
// prior state would make an apply without refresh write the same content as
// another Dive version.
func TestDiveUpdateStatusFailureKeepsWrittenContent(t *testing.T) {
	ctx := t.Context()
	content := "v1"
	var version int64 = 1
	client := &scriptedAppSQL{
		queryRow: func(query string) mdsql.RowScanner {
			if !strings.Contains(query, "FROM MD_GET_DIVE(") {
				return scannedRow{err: errors.New("unexpected query " + query)}
			}
			return scannedRow{values: []any{
				"Dive", nil, version, "c", "u", "owner-id", "owner", content, nil, "vc", int64(1), "[]",
				"draft", nil, nil, nil,
			}}
		},
		queryJSON: func(query string) (string, error) {
			switch {
			case strings.Contains(query, "FROM MD_UPDATE_DIVE_CONTENT("):
				content, version = "v2", version+1
				return "[]", nil
			case strings.Contains(query, "FROM MD_UPDATE_DIVE_STATUS("):
				return "", errors.New("Permission Error: Only organization admins can endorse a Dive")
			}
			return "", errors.New("unexpected JSON query " + query)
		},
	}
	res := &diveResource{baseResource: baseResource{provider: &providerctx.Context{SQL: client}}}
	var schemaResp resource.SchemaResponse
	res.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	prior := diveModel{
		ID: types.StringValue(testAppID), Title: types.StringValue("Dive"), Content: types.StringValue("v1"),
		APIVersion: types.Int64Value(1), Status: types.StringValue("draft"), CurrentVersion: types.Int64Value(1),
		RequiredResources: types.ListNull(diveRequiredResourceObjectType()),
	}
	planned := prior
	planned.Content = types.StringValue("v2")
	planned.Status = types.StringValue("endorsed")
	planned.CurrentVersion = types.Int64Unknown()
	state := tfsdk.State{Schema: schemaResp.Schema}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if d := state.Set(ctx, &prior); d.HasError() {
		t.Fatal(d)
	}
	if d := plan.Set(ctx, &planned); d.HasError() {
		t.Fatal(d)
	}
	// The framework starts an Update response from the prior state.
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: state.Raw.Copy()}}
	res.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Unable to update MotherDuck Dive status" {
		t.Fatalf("expected the status error, got %v", resp.Diagnostics)
	}
	var got diveModel
	if d := resp.State.Get(ctx, &got); d.HasError() {
		t.Fatal(d)
	}
	if got.Content.ValueString() != "v2" || got.CurrentVersion.ValueInt64() != 2 || got.Status.ValueString() != "draft" {
		t.Fatalf("state content = %s, version = %s, status = %s, want the written v2 at version 2 with the draft status MotherDuck kept", got.Content, got.CurrentVersion, got.Status)
	}
}

// An access failure after a successful version write records the written
// content in state, so an apply that skips refresh does not append the same
// content as another Guide version.
func TestGuideUpdateAccessFailureKeepsWrittenVersion(t *testing.T) {
	ctx := t.Context()
	content := "v1"
	var version int64 = 1
	client := &scriptedAppSQL{
		queryRow: func(query string) mdsql.RowScanner {
			if !strings.Contains(query, "FROM MD_GET_GUIDE(") {
				return scannedRow{err: errors.New("unexpected query " + query)}
			}
			return scannedRow{values: []any{
				nil, "Guide", nil, content, nil, nil, "user", "owner-id", "owner",
				version, "c", "u", "vc", "[]",
			}}
		},
		queryJSON: func(query string) (string, error) {
			switch {
			case strings.Contains(query, "FROM MD_UPDATE_GUIDE("):
				content, version = "v2", version+1
				return "[]", nil
			case strings.Contains(query, "FROM MD_SET_GUIDE_ACCESS("):
				return "", errors.New("Permission Error: Only organization admins can share a Guide with the organization")
			}
			return "", errors.New("unexpected JSON query " + query)
		},
	}
	res := &guideResource{baseResource: baseResource{provider: &providerctx.Context{SQL: client}}}
	var schemaResp resource.SchemaResponse
	res.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	prior := guideModel{
		ID: types.StringValue(testAppID), Title: types.StringValue("Guide"), Content: types.StringValue("v1"),
		Access: types.StringValue("user"), CurrentVersion: types.Int64Value(1),
		References: types.ListNull(types.ObjectType{AttrTypes: guideReferenceAttrTypes()}),
		RoleNames:  types.SetNull(types.StringType),
	}
	planned := prior
	planned.Content = types.StringValue("v2")
	planned.Access = types.StringValue("organization")
	planned.CurrentVersion = types.Int64Unknown()
	state := tfsdk.State{Schema: schemaResp.Schema}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if d := state.Set(ctx, &prior); d.HasError() {
		t.Fatal(d)
	}
	if d := plan.Set(ctx, &planned); d.HasError() {
		t.Fatal(d)
	}
	// The framework starts an Update response from the prior state.
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: state.Raw.Copy()}}
	res.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Unable to update MotherDuck Guide access" {
		t.Fatalf("expected the access error, got %v", resp.Diagnostics)
	}
	var got guideModel
	if d := resp.State.Get(ctx, &got); d.HasError() {
		t.Fatal(d)
	}
	if got.Content.ValueString() != "v2" || got.CurrentVersion.ValueInt64() != 2 || got.Access.ValueString() != "user" {
		t.Fatalf("state content = %s, version = %s, access = %s, want the written v2 at version 2 with the user access MotherDuck kept", got.Content, got.CurrentVersion, got.Access)
	}
}

func TestFlightWaitReportsConfiguredTimeout(t *testing.T) {
	res := &flightRunResource{}
	model := flightRunModel{
		Status: types.StringValue("RUNNING"), WaitForStatus: types.StringValue("succeeded"),
		TimeoutSeconds: types.Int64Value(1), PollIntervalSeconds: types.Int64Value(10),
		RunNumber: types.Int64Value(42),
	}
	var diags diag.Diagnostics
	res.waitForFlightRun(t.Context(), &model, flightRunLookup{listing: true}, &diags)
	// The run is already in state, so the timeout must not fail the apply
	// and taint it, which would start a second run on the next apply.
	if len(diags) != 1 || diags[0].Severity() != diag.SeverityWarning || diags[0].Summary() != "Timed out waiting for MotherDuck Flight run" {
		t.Fatalf("expected configured timeout warning, got %v", diags)
	}
	if !strings.Contains(diags[0].Detail(), "Flight run 42") || !strings.Contains(diags[0].Detail(), "RUNNING") {
		t.Fatalf("timeout must identify the run and last status: %v", diags)
	}
}

func TestFlightWaitCancelledDuringReadKeepsRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &scriptedAppSQL{queryRow: func(string) mdsql.RowScanner {
		cancel()
		return scannedRow{err: context.Canceled}
	}}
	res := &flightRunResource{baseResource: baseResource{provider: &providerctx.Context{SQL: client}}}
	model := flightRunModel{
		FlightID: types.StringValue(testAppID), Status: types.StringValue("QUEUED"), WaitForStatus: types.StringValue("succeeded"),
		TimeoutSeconds: types.Int64Value(60), PollIntervalSeconds: types.Int64Value(1), RunNumber: types.Int64Value(7),
	}
	var diags diag.Diagnostics
	res.waitForFlightRun(ctx, &model, flightRunLookup{direct: true}, &diags)
	if diags.HasError() || len(diags) != 1 || diags[0].Summary() != "Interrupted while waiting for MotherDuck Flight run" {
		t.Fatalf("expected one interruption warning, got %v", diags)
	}
	if model.Status.ValueString() != "QUEUED" {
		t.Fatalf("status = %s, want the last observed QUEUED", model.Status)
	}
}

// When the wait stops early the apply succeeds, so dependent resources go
// ahead. The warning must say so and tell the user how to check `status` and
// gate dependents on success.
func TestFlightWaitStopWarningsSayDependentsWereNotGated(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tc := range map[string]struct {
		ctx     context.Context
		timeout int64
	}{
		"timeout":   {ctx: t.Context(), timeout: 1},
		"interrupt": {ctx: cancelled, timeout: 60},
	} {
		t.Run(name, func(t *testing.T) {
			model := flightRunModel{
				Status: types.StringValue("RUNNING"), WaitForStatus: types.StringValue("succeeded"),
				TimeoutSeconds: types.Int64Value(tc.timeout), PollIntervalSeconds: types.Int64Value(10),
				RunNumber: types.Int64Value(42),
			}
			var diags diag.Diagnostics
			(&flightRunResource{}).waitForFlightRun(tc.ctx, &model, flightRunLookup{listing: true}, &diags)
			if diags.HasError() || len(diags) != 1 {
				t.Fatalf("expected one warning, got %v", diags)
			}
			detail := diags[0].Detail()
			for _, want := range []string{
				"depend on this run were not held back",
				"`status`",
				"terraform apply -refresh-only",
				"lifecycle precondition",
				`status == "SUCCEEDED"`,
			} {
				if !strings.Contains(detail, want) {
					t.Errorf("warning detail does not mention %q: %s", want, detail)
				}
			}
		})
	}
}

func TestFlightWaitPreservesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := &flightRunResource{}
	model := flightRunModel{
		Status: types.StringValue("RUNNING"), WaitForStatus: types.StringValue("succeeded"),
		TimeoutSeconds: types.Int64Value(60), PollIntervalSeconds: types.Int64Value(10),
	}
	var diags diag.Diagnostics
	res.waitForFlightRun(ctx, &model, flightRunLookup{listing: true}, &diags)
	if len(diags) != 1 || diags[0].Severity() != diag.SeverityWarning || diags[0].Summary() != "Interrupted while waiting for MotherDuck Flight run" {
		t.Fatalf("expected caller cancellation warning, got %v", diags)
	}
	if model.Status.ValueString() != "RUNNING" {
		t.Fatalf("status = %s, want the last observed RUNNING", model.Status)
	}
}
