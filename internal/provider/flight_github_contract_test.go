//go:build contract

package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
)

type githubFlightSQL struct {
	*catalogSQL
	mu                        sync.Mutex
	ref                       string
	version                   int64
	created, updated, deleted int
}

func (c *githubFlightSQL) QueryRow(_ context.Context, query string, _ ...any) mdsql.RowScanner {
	c.mu.Lock()
	defer c.mu.Unlock()
	const idArg = "flight_id := '" + contractInitialFlightID + "'::UUID"
	switch {
	case query == "SELECT flight_id::VARCHAR FROM MD_CREATE_FLIGHT_FROM_GITHUB(github := 'acme/app@main:daily', include_config := false, include_schedule := false, name := 'daily')":
		c.ref, c.version = "main", 1
		c.created++
		return flightDependencyRow{values: []any{contractInitialFlightID}}
	case query == "SELECT flight_id::VARCHAR FROM MD_UPDATE_FLIGHT_FROM_GITHUB("+idArg+", github := 'acme/app@v2:daily', include_config := true, include_schedule := true, name := 'daily')":
		if c.ref != "v2" {
			c.version++
		}
		c.ref = "v2"
		c.updated++
		return flightDependencyRow{values: []any{contractInitialFlightID}}
	case strings.HasSuffix(query, "FROM MD_GET_FLIGHT("+idArg+")"):
		return flightDependencyRow{values: []any{"daily", "0 1 * * *", "DISABLED", "ACTIVE", c.version, "created", "updated", "owner"}}
	case strings.HasPrefix(query, "SELECT origin.github.repo_full_name, origin.github.path, origin.github.ref, origin.github.commit_sha, origin.github.tree_sha FROM MD_GET_FLIGHT_VERSION(") && strings.HasSuffix(query, fmt.Sprintf("(%s, version_number := %d)", idArg, c.version)):
		if c.ref == "" {
			return flightDependencyRow{values: []any{nil, nil, nil, nil, nil}}
		}
		return flightDependencyRow{values: []any{"acme/app", "daily", c.ref, "commit-" + c.ref, "tree-" + c.ref}}
	default:
		return flightDependencyRow{err: fmt.Errorf("unexpected GitHub Flight query %q", query)}
	}
}

func (c *githubFlightSQL) Exec(_ context.Context, query string, _ ...any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if query != "CALL MD_DELETE_FLIGHT(flight_id := '"+contractInitialFlightID+"'::UUID)" {
		return fmt.Errorf("unexpected GitHub Flight exec %q", query)
	}
	c.deleted++
	return nil
}

func TestContractGitHubFlightLifecycle(t *testing.T) {
	client := &githubFlightSQL{catalogSQL: newCatalogSQL()}
	for _, fn := range []string{"md_create_flight_from_github", "md_get_flight", "md_get_flight_version", "md_update_flight_from_github", "md_delete_flight"} {
		client.functions[fn] = true
	}
	const address = "motherduck_flight_from_github.test"
	initial := contractProviderConfig("http://127.0.0.1") + `
resource "motherduck_flight_from_github" "test" {
  name = "daily"
  github = "acme/app@main:daily"
}
`
	updated := contractProviderConfig("http://127.0.0.1") + `
resource "motherduck_flight_from_github" "test" {
  name = "daily"
  github = "acme/app@v2:daily"
  include_config = true
  include_schedule = true
}
`
	resync := strings.Replace(updated, "include_config = true", "include_config = true\n  sync_revision = \"again\"", 1)
	updateChecks := resource.ConfigPlanChecks{
		PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
		PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
	}
	steps := importNoopSteps(address, contractInitialFlightID, initial)
	steps = append(steps, resource.TestStep{
		Config: updated, ConfigPlanChecks: updateChecks,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(address, "id", contractInitialFlightID),
			resource.TestCheckResourceAttr(address, "commit_sha", "commit-v2"),
			resource.TestCheckResourceAttr(address, "schedule_cron", "0 1 * * *"),
			resource.TestCheckResourceAttr(address, "schedule_status", "DISABLED"),
			resource.TestCheckResourceAttr(address, "tree_sha", "tree-v2"),
			resource.TestCheckResourceAttr(address, "current_version", "2"),
		),
	}, resource.TestStep{
		Config: resync, ConfigPlanChecks: updateChecks,
		Check: resource.TestCheckResourceAttr(address, "current_version", "2"),
	}, resource.TestStep{
		// A direct update drops provenance. Restore the GitHub version in place.
		PreConfig: func() {
			client.mu.Lock()
			defer client.mu.Unlock()
			client.ref = ""
			client.version++
		},
		Config: resync, ConfigPlanChecks: updateChecks,
		Check: resource.TestCheckResourceAttr(address, "current_version", "4"),
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(client),
		Steps:                    steps,
		CheckDestroy: func(*terraform.State) error {
			client.mu.Lock()
			defer client.mu.Unlock()
			if client.created != 1 || client.updated != 3 || client.deleted != 1 {
				return fmt.Errorf("create/update/delete counts = %d/%d/%d, want 1/3/1", client.created, client.updated, client.deleted)
			}
			return nil
		},
	})
}

func TestContractFlightUsageAndGitHubCatalog(t *testing.T) {
	client := newCatalogSQL()
	for _, name := range []string{"md_flight_usage", "md_list_github_installations", "md_list_flight_versions"} {
		client.functions[name] = true
	}
	client.rows["SELECT * FROM MD_INFORMATION_SCHEMA.FLIGHT_USAGE WHERE end_time >= '2026-12-01T00:00:00Z'::TIMESTAMPTZ AND end_time < '2026-12-02T00:00:00Z'::TIMESTAMPTZ AND flight_id = '"+contractInitialFlightID+"'::UUID ORDER BY end_time, run_id LIMIT 10"] = `[{"run_id":"019df3f4-27a0-7da6-bdf4-b156ff5971c9","flight_id":"` + contractInitialFlightID + `","flight_hours":0.125,"flight_size":"F16","trigger_type":"scheduled"}]`
	client.rows["SELECT installation_id, account_login, status, repository_selection, list_sort(repositories) AS repositories FROM MD_LIST_GITHUB_INSTALLATIONS() ORDER BY installation_id"] = `[{"installation_id":42,"account_login":"acme","repositories":[{"repo_full_name":"acme/app","default_branch":null}]}]`
	client.rows["SELECT * FROM MD_LIST_FLIGHT_VERSIONS(flight_id := '"+contractInitialFlightID+"'::UUID)"] = `[{"flight_version":1},{"flight_version":2,"origin":{"github":{"ref":"v2","commit_sha":"abc123"}}}]`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(client),
		Steps: []resource.TestStep{{
			Config: contractProviderConfig("http://127.0.0.1") + `
data "motherduck_flight_usage" "test" {
  flight_id = "` + contractInitialFlightID + `"
  start_time = "2026-12-01T01:00:00+01:00"
  end_time = "2026-12-02T00:00:00Z"
  limit = 10
}
data "motherduck_flight_versions" "test" { flight_id = "` + contractInitialFlightID + `" }
data "motherduck_github_installations" "test" {}
output "hours" { value = sum([for row in data.motherduck_flight_usage.test.rows : tonumber(row.flight_hours)]) }
output "source" {
  sensitive = true
  value = jsondecode(data.motherduck_flight_versions.test.rows[0].origin).github.commit_sha
}
output "repository" {
  sensitive = true
  value = jsondecode(data.motherduck_github_installations.test.rows[0].repositories)[0].repo_full_name
}
`,
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckOutput("hours", "0.125"),
				resource.TestCheckOutput("source", "abc123"),
				resource.TestCheckOutput("repository", "acme/app"),
				resource.TestCheckResourceAttr("data.motherduck_flight_usage.test", "rows.0.trigger_type", "scheduled"),
				resource.TestCheckNoResourceAttr("data.motherduck_flight_versions.test", "rows.1.origin"),
			),
		}},
	})
}
