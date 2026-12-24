package resources

import (
	stdsql "database/sql"
	"errors"
	"strings"
	"testing"

	duckdb "github.com/duckdb/duckdb-go/v2"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
)

func TestGitHubFlightFolder(t *testing.T) {
	for _, spec := range []string{"acme/app", "acme/pipelines@fix/login:flights/daily", "org-1/my.repo@v2", "acme/app:Bob's files/a@b:c"} {
		if !validGitHubFolder(spec) {
			t.Errorf("rejected %q", spec)
		}
	}
	for _, spec := range []string{"", "org", "org/.", "../repo", "org/repo@", "org/repo@ref:", "org/repo:/abs", "org/repo:a//b", "org/repo:a/../b", "org/repo:a/", " org/repo", "org/repo:a\x00b", "https://github.com/acme/app"} {
		if validGitHubFolder(spec) {
			t.Errorf("accepted %q", spec)
		}
	}
	var diags diag.Diagnostics
	githubFlightModel{GitHub: types.StringUnknown(), Name: types.StringUnknown()}.validate(&diags)
	if diags.HasError() {
		t.Fatalf("defer unknown values until apply: %v", diags)
	}
}

func TestGitHubFlightOriginDrift(t *testing.T) {
	m := githubFlightModel{GitHub: types.StringValue("acme/repo:daily"), ResolvedRef: types.StringValue("main")}
	if got := m.sourceFromOrigin("Acme/Repo", "main", "daily"); !got.Equal(m.GitHub) {
		t.Fatalf("omitted default ref changed to %s", got)
	}
	if got := m.sourceFromOrigin("acme/repo", "next", "daily"); got.ValueString() != "acme/repo@next:daily" {
		t.Fatalf("ref drift hidden: %s", got)
	}
	if got := (githubFlightModel{}).sourceFromOrigin("acme/repo", "", "daily"); got.ValueString() != "acme/repo:daily" {
		t.Fatalf("source without a recorded ref = %s", got)
	}
	if got := m.sourceFromOrigin("", "", ""); !got.IsNull() {
		t.Fatalf("direct update drift hidden: %s", got)
	}
	if got := (githubFlightModel{}).sourceFromOrigin("acme/repo", "main", ""); got.ValueString() != "acme/repo@main" {
		t.Fatalf("import lost explicit ref: %s", got)
	}
}

func TestGitHubFlightRefs(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"main", "main", true},
		{"main", "refs/heads/main", true},
		{"refs/tags/v2", "v2", true},
		{"refs/heads/v2", "refs/tags/v2", false},
		{"main", "refs/heads/next", false},
		{"", "refs/heads/main", false},
	} {
		if got := sameGitHubRef(tc.a, tc.b); got != tc.want {
			t.Errorf("sameGitHubRef(%q, %q) = %t, want %t", tc.a, tc.b, got, tc.want)
		}
	}
	for ref, want := range map[string]bool{
		"": true, "main": true, "refs/tags/v2": true, "abc1234": true,
		"refs/pull/1/head": false, "refs/heads/": false, "0123456789abcdef0123456789abcdef01234567": false,
	} {
		if got := linkableGitHubRef(ref); got != want {
			t.Errorf("linkableGitHubRef(%q) = %t, want %t", ref, got, want)
		}
	}
	for configured, want := range map[string]string{
		"acme/repo@main:daily":            "acme/repo@main:daily",
		"acme/repo:daily":                 "acme/repo:daily",
		"acme/repo@refs/heads/main:daily": "acme/repo@refs/heads/main:daily",
		"acme/repo@next:daily":            "acme/repo@refs/heads/main:daily",
	} {
		m := githubFlightModel{GitHub: types.StringValue(configured), ResolvedRef: types.StringValue("main")}
		if got := m.sourceFromOrigin("acme/repo", "refs/heads/main", "daily"); got.ValueString() != want {
			t.Errorf("source for %q = %s, want %q", configured, got, want)
		}
	}
}

func TestGitHubFlightCreateFailures(t *testing.T) {
	for _, tc := range []struct {
		name, folder, missing string
		createErr             error
		writes                int
		keepID                bool
	}{
		{name: "invalid resolved source", folder: "acme/app:../bad"},
		{name: "missing write", folder: "acme/app", missing: "md_create_flight_from_github"},
		{name: "missing read", folder: "acme/app", missing: "md_get_flight_version"},
		{name: "no retry after ambiguous write", folder: "acme/app", createErr: errors.New("rpc error: code = Unavailable desc = request timed out"), writes: 1},
		{name: "failed readback saves ID", folder: "acme/app:Bob's", writes: 1, keepID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			client := &scriptedAppSQL{
				functionOK: func(name string) bool { return !strings.EqualFold(name, tc.missing) },
				queryRow: func(query string) mdsql.RowScanner {
					if strings.Contains(query, "MD_CREATE_FLIGHT_FROM_GITHUB(") {
						if !strings.Contains(query, "name := 'Bob''s Flight'") || (tc.keepID && !strings.Contains(query, "github := 'acme/app:Bob''s'")) {
							t.Fatalf("unquoted input in %q", query)
						}
						return scannedRow{values: []any{testFlightID}, err: tc.createErr}
					}
					return scannedRow{err: stdsql.ErrNoRows}
				},
			}
			res := &githubFlightResource{baseResource: baseResource{provider: &providerctx.Context{SQL: client}}}
			s := resourceSchema(t, res)
			plan := tfsdk.Plan{Schema: s}
			m := githubFlightModel{Name: types.StringValue("Bob's Flight"), GitHub: types.StringValue(tc.folder)}
			if d := plan.Set(ctx, &m); d.HasError() {
				t.Fatal(d)
			}
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
			res.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() || client.count("MD_CREATE_FLIGHT_FROM_GITHUB(") != tc.writes {
				t.Fatalf("diagnostics %v queries %v", resp.Diagnostics, client.queries)
			}
			if tc.keepID {
				var id types.String
				if d := resp.State.GetAttribute(ctx, path.Root("id"), &id); d.HasError() || id.ValueString() != testFlightID {
					t.Fatalf("lost Flight ID after failed read: %s, %v", id, d)
				}
			}
		})
	}
}

func TestFlightRefreshKeepsStateOnUnrelatedCatalogError(t *testing.T) {
	err := &duckdb.Error{Type: duckdb.ErrorTypeCatalog, Msg: "Catalog Error: Table Function with name md_get_flight does not exist!\nLINE 1: SELECT * FROM MD_GET_FLIGHT(flight_id := '" + testFlightID + "')"}
	client := &scriptedAppSQL{queryRow: func(string) mdsql.RowScanner { return scannedRow{err: err} }}
	res := &flightResource{baseResource: baseResource{provider: &providerctx.Context{SQL: client}}}
	var diags diag.Diagnostics
	if res.readFlight(t.Context(), &flightModel{ID: types.StringValue(testFlightID)}, &diags) || !diags.HasError() {
		t.Fatal("an unavailable dependency was treated as a deleted Flight")
	}
	if !flightMissing(flightNotVisibleError(), testFlightID) || flightMissing(flightNotVisibleError(), testAppID) {
		t.Fatal("Flight not-found error must match its own UUID only")
	}
}
