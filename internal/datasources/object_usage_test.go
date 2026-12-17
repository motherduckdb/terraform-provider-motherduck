package datasources

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestAgentUsageQueries(t *testing.T) {
	spec := findSpec(t, "agent_usage")
	const from = "SELECT * EXCLUDE (__md_run_finished_at) FROM (SELECT *, COLUMNS('^(end_time|run_finished_ts)$') AS __md_run_finished_at FROM MD_INFORMATION_SCHEMA.AGENT_USAGE)"
	const order = " ORDER BY __md_run_finished_at, session_id, run_seq"
	cases := []struct {
		model rowsModel
		want  string
	}{
		{rowsModel{}, from + order},
		{
			rowsModel{Username: types.StringValue("O'Brien")},
			from + " WHERE lower(user_name) = lower('O''Brien')" + order,
		},
		{
			// Bounds are sent in UTC, and the end bound is exclusive so
			// consecutive windows never count a run twice.
			rowsModel{StartTime: types.StringValue("2026-11-01T02:00:00+02:00"), EndTime: types.StringValue("2026-12-01T00:00:00Z"), Limit: types.Int64Value(10), Offset: types.Int64Value(20)},
			from + " WHERE __md_run_finished_at >= '2026-11-01T00:00:00Z'::TIMESTAMPTZ AND __md_run_finished_at < '2026-12-01T00:00:00Z'::TIMESTAMPTZ" + order + " LIMIT 10 OFFSET 20",
		},
	}
	for _, tc := range cases {
		query, err := spec.build(tc.model)
		if err != nil || query != tc.want {
			t.Fatalf("agent_usage build = %q, %v, want %q", query, err, tc.want)
		}
	}
	if spec.requiredFunction != "md_agent_usage" {
		t.Fatalf("agent_usage must check md_agent_usage before reading, got %q", spec.requiredFunction)
	}
	if err := spec.validate(rowsModel{StartTime: types.StringValue("2026-11-02T00:00:00Z"), EndTime: types.StringValue("2026-11-01T00:00:00Z")}); err == nil || !strings.Contains(err.Error(), "must be later than start_time") {
		t.Fatalf("an empty window must fail at plan time, got %v", err)
	}
	if summary, ok := spec.permissionError("Invalid Error: MDExternalException: Missing permission for query history. Ask an organization admin to grant you access."); !ok || summary != "MotherDuck query history access required" {
		t.Fatalf("permission error = %q, %t", summary, ok)
	}
}

// The time bounds of agent usage compare the run finish time, so they must not
// carry the compute usage wording about usage windows.
func TestAgentUsageDescribesItsOwnFilters(t *testing.T) {
	var resp datasource.SchemaResponse
	(&rowsDataSource{spec: findSpec(t, "agent_usage")}).Schema(t.Context(), datasource.SchemaRequest{}, &resp)
	for name, want := range map[string]string{"start_time": "finished at or after", "end_time": "finished before", "username": "the user started"} {
		attr, ok := resp.Schema.Attributes[name].(schema.StringAttribute)
		if !ok || !strings.Contains(attr.MarkdownDescription, want) {
			t.Fatalf("%s description = %#v, want it to mention %q", name, resp.Schema.Attributes[name], want)
		}
		if !attr.Optional || len(attr.Validators) != len(rowAttribute(name, false).(schema.StringAttribute).Validators) {
			t.Fatalf("%s lost its optional flag or validators", name)
		}
	}
	(&rowsDataSource{spec: findSpec(t, "compute_usage")}).Schema(t.Context(), datasource.SchemaRequest{}, &resp)
	if got := resp.Schema.Attributes["start_time"].(schema.StringAttribute).MarkdownDescription; !strings.Contains(got, "usage windows") {
		t.Fatalf("compute_usage start_time description changed: %q", got)
	}
}

func TestObjectGranteesQueries(t *testing.T) {
	for name, tc := range map[string]struct {
		model rowsModel
		want  string
	}{
		"dive_grantees":   {rowsModel{DiveID: types.StringValue(testUUID)}, "SELECT grantee_name, grantee_type, privilege FROM MD_LIST_DIVE_GRANTEES('" + testUUID + "'::UUID) ORDER BY lower(grantee_type), lower(grantee_name), grantee_name, lower(privilege)"},
		"flight_grantees": {rowsModel{FlightID: types.StringValue(testUUID)}, "SELECT grantee_name, grantee_type, privilege FROM MD_LIST_FLIGHT_GRANTEES('" + testUUID + "'::UUID) ORDER BY lower(grantee_type), lower(grantee_name), grantee_name, lower(privilege)"},
	} {
		spec := findSpec(t, name)
		query, err := spec.build(tc.model)
		if err != nil || query != tc.want {
			t.Fatalf("%s build = %q, %v, want %q", name, query, err, tc.want)
		}
		// The ID of the other object kind must not satisfy the lookup.
		if _, err := spec.build(rowsModel{GuideID: types.StringValue(testUUID)}); err == nil {
			t.Fatalf("%s built a query without its object ID", name)
		}
	}
}

// MotherDuck clients that negotiate the updated agent usage schema report
// start_time and end_time instead of run_finished_ts. Both attributes carry the
// finish time with either schema.
func TestAgentUsageFillsFinishTimeForBothSchemas(t *testing.T) {
	rows := fillAgentUsageFinishTime([]map[string]any{
		{"run_finished_ts": "2026-11-03T10:00:00Z"},
		{"start_time": "2026-11-03T09:59:00Z", "end_time": "2026-11-03T10:05:00Z"},
	})
	if rows[0]["end_time"] != "2026-11-03T10:00:00Z" || rows[0]["start_time"] != nil {
		t.Fatalf("legacy row = %#v, want end_time copied from run_finished_ts and no start_time", rows[0])
	}
	if rows[1]["run_finished_ts"] != "2026-11-03T10:05:00Z" || rows[1]["start_time"] != "2026-11-03T09:59:00Z" {
		t.Fatalf("updated row = %#v, want run_finished_ts copied from end_time", rows[1])
	}
}

func TestFlightUsageQueries(t *testing.T) {
	spec := findSpec(t, "flight_usage")
	const from = "SELECT * FROM MD_INFORMATION_SCHEMA.FLIGHT_USAGE"
	const order = " ORDER BY end_time, run_id"
	if query := buildSpec(t, spec.name, rowsModel{}); query != from+order || spec.requiredFunction != "md_flight_usage" {
		t.Fatalf("unexpected Flight usage query %q or function %q", query, spec.requiredFunction)
	}
	m := rowsModel{
		Username: types.StringValue("O'Brien"), FlightID: types.StringValue(testUUID),
		StartTime: types.StringValue("2026-12-01T01:00:00+01:00"), EndTime: types.StringValue("2026-12-02T00:00:00Z"),
		Limit: types.Int64Value(5), Offset: types.Int64Value(10),
	}
	want := from + " WHERE lower(user_name) = lower('O''Brien') AND end_time >= '2026-12-01T00:00:00Z'::TIMESTAMPTZ AND end_time < '2026-12-02T00:00:00Z'::TIMESTAMPTZ AND flight_id = '" + testUUID + "'::UUID" + order + " LIMIT 5 OFFSET 10"
	if got := buildSpec(t, spec.name, m); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	m.FlightID = types.StringValue("bad")
	if _, err := spec.build(m); err == nil {
		t.Fatal("invalid resolved Flight ID must fail before SQL")
	}
	m.StartTime = m.EndTime
	if err := spec.validate(m); err == nil || err.attribute != "end_time" {
		t.Fatalf("empty window error = %v", err)
	}
	for _, message := range []string{"Missing permission for query history", "Query History is not available on your plan"} {
		if summary, ok := spec.permissionError(message); !ok || summary != "MotherDuck query history access required" {
			t.Fatalf("permission error = %q, %t", summary, ok)
		}
	}
}

func TestGitHubCatalogRows(t *testing.T) {
	spec := findSpec(t, "github_installations")
	got := buildSpec(t, spec.name, rowsModel{Limit: types.Int64Value(2), Offset: types.Int64Value(1)})
	if spec.requiredFunction != "md_list_github_installations" || !strings.HasSuffix(got, "FROM MD_LIST_GITHUB_INSTALLATIONS() ORDER BY installation_id LIMIT 2 OFFSET 1") {
		t.Fatalf("unexpected installations query %q or function %q", got, spec.requiredFunction)
	}
	row := typedRow(t, spec, `[{"installation_id":9007199254740993,"status":"disconnected","repository_selection":null,"repositories":[]}]`)
	if !row["repository_selection"].IsNull() || row["installation_id"].ValueString() != "9007199254740993" || row["repositories"].ValueString() != "[]" {
		t.Fatalf("installation lost precision or nulls: %v", row)
	}
	versions := findSpec(t, "flight_versions")
	for _, raw := range []string{`[{"flight_version":1}]`, `[{"flight_version":2,"origin":null}]`} {
		if !typedRow(t, versions, raw)["origin"].IsNull() {
			t.Fatalf("expected null origin for %s", raw)
		}
	}
}
