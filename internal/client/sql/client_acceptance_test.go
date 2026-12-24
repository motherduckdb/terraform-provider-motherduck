//go:build acceptance

package sql

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

func TestIntegrationCreateQueryDropDatabase(t *testing.T) {
	requireLiveSQL(t)
	token := os.Getenv("MOTHERDUCK_TOKEN")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client, err := New(ctx, Config{
		Token:           token,
		CustomUserAgent: "terraform-provider-motherduck-integration-test",
	})
	if err != nil {
		t.Fatal(err)
	}

	database := fmt.Sprintf("tf_go_integration_%d", time.Now().UTC().UnixNano())
	quotedDatabase := sqlbuild.QuoteIdentifier(database)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
		defer cleanupCancel()
		if err := client.Exec(cleanupCtx, "DROP DATABASE IF EXISTS "+quotedDatabase+" CASCADE"); err != nil {
			t.Errorf("cleanup database %q: %v", database, err)
		}
		if err := client.Close(); err != nil {
			t.Errorf("close SQL client: %v", err)
		}
	})

	if err := client.Exec(ctx, "CREATE DATABASE "+quotedDatabase); err != nil {
		t.Fatal(err)
	}
	if err := client.Exec(ctx, "CREATE SCHEMA "+quotedDatabase+".app"); err != nil {
		t.Fatal(err)
	}
	if err := client.Exec(ctx, "CREATE TABLE "+quotedDatabase+".app.facts (id INTEGER, label VARCHAR)"); err != nil {
		t.Fatal(err)
	}
	if err := client.Exec(ctx, "INSERT INTO "+quotedDatabase+".app.facts VALUES (1, 'created from go integration')"); err != nil {
		t.Fatal(err)
	}

	rowsJSON, err := client.QueryRowsJSON(ctx, "SELECT id, label FROM "+quotedDatabase+".app.facts ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rowsJSON, `"label":"created from go integration"`) {
		t.Fatalf("rowsJSON = %s", rowsJSON)
	}

	exists, err := client.Exists(ctx, "SELECT count(*) FROM MD_INFORMATION_SCHEMA.DATABASES WHERE name = ?", database)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatalf("database %q not found in MD_INFORMATION_SCHEMA.DATABASES", database)
	}
}

func TestIntegrationReconnectAfterInitialOperationContextEnds(t *testing.T) {
	requireLiveSQL(t)
	token := os.Getenv("MOTHERDUCK_TOKEN")

	initialCtx, cancelInitial := context.WithTimeout(context.Background(), 2*time.Minute)
	client, err := New(initialCtx, Config{
		Token:           token,
		CustomUserAgent: "terraform-provider-motherduck-reconnect-test",
	})
	if err != nil {
		cancelInitial()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("closing client: %v", err)
		}
	})

	if err := client.Exec(initialCtx, "SELECT 1"); err != nil {
		cancelInitial()
		t.Fatal(err)
	}
	cancelInitial()
	initialUser, err := client.ScalarString(context.Background(), "SELECT md_user()")
	if err != nil {
		t.Fatalf("initial MotherDuck identity: %v", err)
	}

	client.db.SetMaxIdleConns(0)
	client.db.SetMaxIdleConns(1)

	reconnectCtx, cancelReconnect := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelReconnect()
	if err := client.Exec(reconnectCtx, "SELECT 1"); err != nil {
		t.Fatalf("reconnect after initial operation context ended: %v", err)
	}
	reconnectUser, err := client.ScalarString(reconnectCtx, "SELECT md_user()")
	if err != nil {
		t.Fatalf("reconnect MotherDuck identity: %v", err)
	}
	if reconnectUser != initialUser || reconnectUser == "duckdb" {
		t.Fatalf("reconnect md_user() = %q, want authenticated identity %q", reconnectUser, initialUser)
	}
}

func TestIntegrationCurrentUserUsesMotherDuckSessionOnFirstOperation(t *testing.T) {
	requireLiveSQL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client, err := New(ctx, Config{
		Token:           os.Getenv("MOTHERDUCK_TOKEN"),
		CustomUserAgent: "terraform-provider-motherduck-current-user-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("closing client: %v", err)
		}
	}()

	currentUser, err := client.ScalarString(ctx, "SELECT md_user()")
	if err != nil {
		t.Fatal(err)
	}
	if currentUser == "" || currentUser == "duckdb" {
		t.Fatalf("md_user() returned local or empty identity on first operation: %q", currentUser)
	}
}

func requireLiveSQL(t *testing.T) {
	t.Helper()
	if os.Getenv("MD_TF_ACC") != "1" {
		t.Fatal("MD_TF_ACC=1 is required for live SQL integration tests")
	}
	if strings.TrimSpace(os.Getenv("MOTHERDUCK_TOKEN")) == "" {
		t.Fatal("MOTHERDUCK_TOKEN is required for live SQL integration tests")
	}
}

// Bind the deployed schemas without reading repository contents or syncing a
// Flight. The release gate must use an up-to-date extension.
func TestIntegrationFlightSQLSurfaces(t *testing.T) {
	requireLiveSQL(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	client, err := New(ctx, Config{Token: os.Getenv("MOTHERDUCK_TOKEN")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, tc := range []struct{ name, query string }{
		{"md_flight_usage", "SELECT run_id, start_time, end_time, user_id, user_name, flight_id, flight_name, flight_size, trigger_type, flight_hours FROM md_information_schema.flight_usage ORDER BY end_time, run_id"},
		{"md_list_github_installations", "SELECT installation_id, account_login, status, repository_selection, list_sort(repositories) AS repositories FROM md_list_github_installations() ORDER BY installation_id"},
		{"md_create_flight_from_github", "SELECT flight_id::VARCHAR FROM md_create_flight_from_github(github := 'example/app@main', name := 'example', include_config := false, include_schedule := false)"},
		{"md_update_flight_from_github", "SELECT flight_id::VARCHAR FROM md_update_flight_from_github(flight_id := '00000000-0000-0000-0000-000000000001'::UUID, github := 'example/app@main', name := 'example', include_config := false, include_schedule := false)"},
		{"md_link_flight_to_github", "SELECT flight_id::VARCHAR FROM md_link_flight_to_github(flight_id := '00000000-0000-0000-0000-000000000001'::UUID, github := 'example/app@main', include_config := false, include_schedule := false)"},
		{"md_unlink_flight_from_github", "SELECT flight_id::VARCHAR FROM md_unlink_flight_from_github(flight_id := '00000000-0000-0000-0000-000000000001'::UUID)"},
		{"sync_linked_flight", "SELECT flight_id::VARCHAR FROM md_update_flight_from_github(flight_id := '00000000-0000-0000-0000-000000000001'::UUID, name := 'example')"},
		{"rename_linked_flight", "SELECT flight_id::VARCHAR FROM md_update_flight(flight_id := '00000000-0000-0000-0000-000000000001'::UUID, name := 'example')"},
		{"github_link", "SELECT github_link.repo_full_name, github_link.ref, github_link.path, github_link.include_config, github_link.include_schedule, github_link.state, github_link.error FROM md_get_flight(flight_id := '00000000-0000-0000-0000-000000000001'::UUID)"},
		{"flight_log_scan", "SELECT * FROM md_get_flight_logs(flight_id := '00000000-0000-0000-0000-000000000001'::UUID, run_number := 1, \"filter\" := ['ERROR'], after_line_number := 1, with_markers := true)"},
		{"flight_origin", "SELECT origin.github.repo_full_name, origin.github.path, origin.github.ref, origin.github.commit_sha, origin.github.tree_sha FROM md_get_flight_version(flight_id := '00000000-0000-0000-0000-000000000001'::UUID, version_number := 1)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.QueryRowsJSON(ctx, "DESCRIBE "+tc.query); err != nil {
				t.Fatal(err)
			}
		})
	}
}
