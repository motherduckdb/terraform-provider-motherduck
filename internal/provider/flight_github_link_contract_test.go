//go:build contract

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
)

const linkedFlightAddress = "motherduck_flight_from_github.test"

// linkedFlightSQL follows the MotherDuck link rules: a linked Flight refuses a
// named folder, a link cannot be edited, and a link needs a branch or a tag.
type linkedFlightSQL struct {
	*catalogSQL
	mu           sync.Mutex
	name, origin string
	version      int64
	link         string
	config       bool
	state        string
	linkErr      any
	failLink     bool
	writes       []string
}

func newLinkedFlightSQL() *linkedFlightSQL {
	c := &linkedFlightSQL{catalogSQL: newCatalogSQL()}
	for _, fn := range []string{"md_create_flight_from_github", "md_update_flight_from_github", "md_update_flight", "md_get_flight", "md_get_flight_version", "md_delete_flight", "md_link_flight_to_github", "md_unlink_flight_from_github"} {
		c.functions[fn] = true
	}
	return c
}

var flightSQLArg = regexp.MustCompile(`(\w+) := ('[^']*'|true|false|\d+)`)

func (c *linkedFlightSQL) deploy(ref string) {
	if c.origin != ref {
		c.version++
	}
	c.origin = ref
}

func (c *linkedFlightSQL) QueryRow(_ context.Context, query string, _ ...any) mdsql.RowScanner {
	c.mu.Lock()
	defer c.mu.Unlock()
	args := map[string]string{}
	for _, match := range flightSQLArg.FindAllStringSubmatch(query, -1) {
		args[match[1]] = strings.Trim(match[2], "'")
	}
	function := regexp.MustCompile(`FROM (MD_\w+)\(`).FindStringSubmatch(query)[1]
	fail := func(message string) mdsql.RowScanner { return flightDependencyRow{err: errors.New(message)} }
	ref := ""
	if args["github"] != "" {
		ref = strings.TrimPrefix(strings.TrimSuffix(strings.TrimPrefix(args["github"], "acme/app"), ":daily"), "@")
		if ref == "" {
			ref = "main"
		}
	}
	switch function {
	case "MD_GET_FLIGHT":
		if !strings.HasPrefix(query, "SELECT github_link.") {
			return flightDependencyRow{values: []any{c.name, nil, nil, "ACTIVE", c.version, "created", "updated", "owner"}}
		}
		if c.link == "" {
			return flightDependencyRow{values: make([]any, 7)}
		}
		return flightDependencyRow{values: []any{"acme/app", c.link, "daily", c.config, false, c.state, c.linkErr}}
	case "MD_GET_FLIGHT_VERSION":
		if c.origin == "" {
			return flightDependencyRow{values: make([]any, 5)}
		}
		return flightDependencyRow{values: []any{"acme/app", "daily", c.origin, "commit", "tree"}}
	case "MD_CREATE_FLIGHT_FROM_GITHUB":
		c.name = args["name"]
		c.deploy(ref)
	case "MD_LINK_FLIGHT_TO_GITHUB":
		if c.link != "" {
			return fail("Flight is already linked")
		}
		if c.failLink {
			return fail("folder not found")
		}
		c.link, c.config, c.state = "refs/heads/"+ref, args["include_config"] == "true", "in_sync"
		c.deploy(c.link)
	case "MD_UNLINK_FLIGHT_FROM_GITHUB":
		c.link, c.state = "", ""
	case "MD_UPDATE_FLIGHT":
		c.name = args["name"]
	case "MD_UPDATE_FLIGHT_FROM_GITHUB":
		linked := c.link != "" && c.state != "paused"
		if linked && ref != "" {
			return fail("Flight is linked to acme/app. Sync it from its link without naming a folder")
		}
		if !linked && ref == "" {
			return fail("an unlinked sync must name its folder")
		}
		if linked {
			ref = c.link
		}
		c.name = args["name"]
		c.deploy(ref)
	default:
		return fail("unexpected linked Flight query " + query)
	}
	c.writes = append(c.writes, function)
	return flightDependencyRow{values: []any{contractInitialFlightID}}
}

func (c *linkedFlightSQL) Exec(context.Context, string, ...any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, "MD_DELETE_FLIGHT")
	return nil
}

func (c *linkedFlightSQL) change(edit func()) func() {
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.writes = nil
		edit()
	}
}

func (c *linkedFlightSQL) wrote(want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !slices.Equal(c.writes, want) {
			return fmt.Errorf("writes = %v, want %v", c.writes, want)
		}
		return nil
	}
}

func linkedFlightConfig(name, ref, extra string) string {
	return contractProviderConfig("http://127.0.0.1") + fmt.Sprintf(`
resource "motherduck_flight_from_github" "test" {
  name   = %q
  github = "acme/app@%s:daily"
  %s
}
`, name, ref, extra)
}

func TestContractGitHubFlightLink(t *testing.T) {
	c := newLinkedFlightSQL()
	inPlace := resource.ConfigPlanChecks{
		PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction(linkedFlightAddress, plancheck.ResourceActionUpdate)},
		PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
	}
	attr := func(name, value string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr(linkedFlightAddress, name, value)
	}
	nothing := func() {}
	step := func(edit func(), config string, checks ...resource.TestCheckFunc) resource.TestStep {
		return resource.TestStep{PreConfig: c.change(edit), Config: config, ConfigPlanChecks: inPlace, Check: resource.ComposeAggregateTestCheckFunc(checks...)}
	}
	unchanged := func(edit func(), config string, checks ...resource.TestCheckFunc) resource.TestStep {
		s := step(edit, config, checks...)
		s.ConfigPlanChecks = resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
		return s
	}
	linked := linkedFlightConfig("daily", "main", "link = true")
	renamed := linkedFlightConfig("renamed", "main", "link = true")
	next := linkedFlightConfig("next", "next", "link = true\n  include_config = true")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(c),
		Steps: []resource.TestStep{
			{
				Config: linked,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					c.wrote("MD_CREATE_FLIGHT_FROM_GITHUB", "MD_LINK_FLIGHT_TO_GITHUB"),
					attr("github", "acme/app@main:daily"), attr("link_state", "in_sync"), attr("resolved_ref", "refs/heads/main"),
				),
			},
			// A push deploys a version without a Terraform change.
			unchanged(func() { c.version++ }, linked, attr("current_version", "3"), c.wrote()),
			unchanged(func() { c.state, c.linkErr = "sync_failed", "main.py is missing" }, linked, attr("link_error", "main.py is missing")),
			// A linked Flight syncs from its link, which also takes a rename.
			step(func() { c.state, c.linkErr = "in_sync", nil }, renamed, c.wrote("MD_UPDATE_FLIGHT_FROM_GITHUB"), attr("name", "renamed")),
			// Another folder or option needs a new link, which takes no name.
			step(nothing, next, c.wrote("MD_UNLINK_FLIGHT_FROM_GITHUB", "MD_LINK_FLIGHT_TO_GITHUB", "MD_UPDATE_FLIGHT"),
				attr("resolved_ref", "refs/heads/next"), attr("include_config", "true"), attr("name", "next")),
			// Omitting the ref returns to the default branch.
			step(nothing, strings.Replace(next, "@next", "", 1), c.wrote("MD_UNLINK_FLIGHT_FROM_GITHUB", "MD_LINK_FLIGHT_TO_GITHUB"),
				attr("resolved_ref", "refs/heads/main"), attr("github", "acme/app:daily")),
			// Without a ref in either configuration, the link stays.
			step(nothing, strings.Replace(strings.Replace(next, "@next", "", 1), "link = true", "link = true\n  sync_revision = \"again\"", 1), c.wrote("MD_UPDATE_FLIGHT_FROM_GITHUB")),
			step(nothing, next, c.wrote("MD_UNLINK_FLIGHT_FROM_GITHUB", "MD_LINK_FLIGHT_TO_GITHUB")),
			// Restore a link and an option changed outside Terraform.
			step(func() { c.link = "" }, next, c.wrote("MD_LINK_FLIGHT_TO_GITHUB")),
			step(func() { c.config = false }, next, c.wrote("MD_UNLINK_FLIGHT_FROM_GITHUB", "MD_LINK_FLIGHT_TO_GITHUB")),
			// A pause can protect a direct edit, which records no origin.
			unchanged(func() { c.state, c.origin = "paused", "" }, next, attr("link_state", "paused"), c.wrote()),
			{
				Config:      linkedFlightConfig("next", "main", "link = true\n  include_config = true"),
				ExpectError: regexp.MustCompile(`GitHub link is paused`),
			},
			// Omitting link leaves it alone, and false removes it.
			step(func() { c.state, c.origin = "in_sync", c.link }, linkedFlightConfig("next", "next", "include_config = true"), c.wrote("MD_UPDATE_FLIGHT_FROM_GITHUB"), attr("link_state", "in_sync")),
			step(nothing, linkedFlightConfig("next", "next", "link = false\n  include_config = true"), c.wrote("MD_UNLINK_FLIGHT_FROM_GITHUB", "MD_UPDATE_FLIGHT_FROM_GITHUB"),
				resource.TestCheckNoResourceAttr(linkedFlightAddress, "link_state")),
			// A link added in the app must not survive link = false.
			step(func() { c.link, c.state = "refs/heads/next", "in_sync" }, linkedFlightConfig("next", "next", "link = false\n  include_config = true"),
				c.wrote("MD_UNLINK_FLIGHT_FROM_GITHUB", "MD_UPDATE_FLIGHT_FROM_GITHUB")),
		},
		CheckDestroy: func(s *terraform.State) error {
			if c.writes[len(c.writes)-1] != "MD_DELETE_FLIGHT" {
				return fmt.Errorf("Flight was not deleted: %v", c.writes)
			}
			return nil
		},
	})
}

// v0.4.8 planned an update that MotherDuck refuses once someone linked the
// Flight in the app, because the link records refs/heads/main for main.
func TestContractGitHubFlightLinkedOutsideTerraform(t *testing.T) {
	c := newLinkedFlightSQL()
	config := linkedFlightConfig("daily", "main", "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(c),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckNoResourceAttr(linkedFlightAddress, "link_state")},
			{
				PreConfig: c.change(func() { c.link, c.origin, c.state = "refs/heads/main", "refs/heads/main", "in_sync" }),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					c.wrote(), resource.TestCheckResourceAttr(linkedFlightAddress, "link_state", "in_sync"),
					resource.TestCheckNoResourceAttr(linkedFlightAddress, "link"),
				),
			},
			// Terraform does not own this link, so a different folder stops.
			{Config: linkedFlightConfig("daily", "next", ""), ExpectError: regexp.MustCompile(`without\s+naming\s+a\s+folder`)},
			// Adopting the same link syncs without replacing it.
			{
				PreConfig: c.change(func() {}), Config: linkedFlightConfig("daily", "main", "link = true"),
				Check: c.wrote("MD_UPDATE_FLIGHT_FROM_GITHUB"),
			},
		},
	})
}

func TestContractGitHubFlightLinkFailures(t *testing.T) {
	c := newLinkedFlightSQL()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: contractProviderFactories(c),
		Steps: []resource.TestStep{
			{
				Config:      linkedFlightConfig("daily", "0123456789abcdef0123456789abcdef01234567", "link = true"),
				ExpectError: regexp.MustCompile(`Invalid MotherDuck Flight GitHub link`),
			},
			{Config: linkedFlightConfig("daily", "main", "link = true")},
			{
				PreConfig: c.change(func() { c.failLink = true }), Config: linkedFlightConfig("daily", "missing", "link = true"),
				ExpectError: regexp.MustCompile(`folder not found`),
			},
			// The failed update left the Flight unlinked, so the next plan links it.
			{
				PreConfig: c.change(func() { c.failLink = false }), Config: linkedFlightConfig("daily", "main", "link = true"),
				Check: c.wrote("MD_LINK_FLIGHT_TO_GITHUB"),
			},
		},
	})
}
