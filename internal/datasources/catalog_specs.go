package datasources

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/guideref"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlcatalog"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/tfvalidators"
)

type rowSpec struct {
	name             string
	description      string
	requiredFunction string
	attrs            []string
	requiredAttrs    []string
	// attrDescriptions replaces the shared description of an attribute
	// whose meaning depends on the data source.
	attrDescriptions map[string]string
	typedRows        []typedRowAttribute
	// permissionHint, when set, replaces the generic read error for
	// MotherDuck functions that only some principals can call.
	permissionHint string
	// permissionSummary and permissionMarkers describe the permission error
	// that permissionHint explains. They default to the organization admin
	// error that MotherDuck reports as "admin only".
	permissionSummary string
	permissionMarkers []string
	// pagingMax caps limit and offset at the largest value the MotherDuck
	// function accepts, so a larger value fails at plan time instead of in
	// MotherDuck. Zero leaves them uncapped.
	pagingMax int64
	// validate, when set, checks a configuration at plan time beyond what
	// the attribute validators can see.
	validate    func(rowsModel) *attributeConfigError
	build       func(rowsModel) (string, error)
	postProcess func([]map[string]any) []map[string]any
}

type typedRowAttribute struct {
	name        string
	source      string
	description string
	sensitive   bool
	deprecation string
}

func rowSpecs() []rowSpec {
	return []rowSpec{
		{name: "databases", description: "Reads MotherDuck database metadata from MD_INFORMATION_SCHEMA.DATABASES.", attrs: []string{"name", "limit", "offset"}, typedRows: []typedRowAttribute{
			{name: "name", description: "Database name."},
			{name: "uuid", description: "Database UUID."},
			{name: "created_ts", description: "Database creation timestamp."},
			{name: "database_type", source: "type", description: "Database type reported by MotherDuck."},
			{name: "transient", description: "Whether the database is transient."},
			{name: "historical_snapshot_retention", description: "Historical snapshot retention reported by MotherDuck."},
		}, build: func(m rowsModel) (string, error) {
			query := "SELECT * FROM MD_INFORMATION_SCHEMA.DATABASES"
			if !m.Name.IsNull() {
				query += " WHERE lower(name) = lower(" + sqlbuild.StringLiteral(m.Name.ValueString()) + ")"
			}
			return appendRowLimitOffset(query+" ORDER BY name", m), nil
		}},
		{name: "attached_databases", description: "Reads databases attached to the current MotherDuck SQL session. Rows are sorted by alias and name.", requiredFunction: "md_attached_databases", typedRows: []typedRowAttribute{
			{name: "alias", description: "Alias of the attached database in the current session."},
			{name: "is_share", description: "Whether the attached database is a share."},
			{name: "is_readonly", description: "Whether the attached database is read only."},
			{name: "is_error_catalog", description: "Whether MotherDuck could not attach the database and reports it as an error catalog."},
			{name: "error_message", description: "Attach error reported for an error catalog."},
			{name: "is_ducklake", description: "Whether the attached database is a DuckLake database."},
		}, postProcess: sortRowsByKeys(rowSortKey{field: "alias"}, rowSortKey{field: "name"}), build: func(m rowsModel) (string, error) {
			return "SELECT * FROM md_attached_databases()", nil
		}},
		{name: "database_snapshots", description: "Reads MotherDuck database snapshot metadata from public SQL catalog tables.", attrs: []string{"database_name", "limit", "offset"}, typedRows: []typedRowAttribute{
			{name: "database_name", description: "Database that owns the snapshot."},
			{name: "snapshot_id", description: "MotherDuck snapshot ID."},
			{name: "snapshot_name", description: "Snapshot name when the snapshot is named."},
			{name: "created_ts", description: "Snapshot creation timestamp."},
			{name: "database_id", description: "UUID of the database that owns the snapshot."},
			{name: "active_bytes", description: "Bytes referenced by the snapshot."},
			{name: "bytes_written", description: "Bytes written by the change that produced the snapshot."},
			{name: "bytes_deleted", description: "Bytes deleted by the change that produced the snapshot."},
			{name: "user_name", description: "User that produced the snapshot."},
			{name: "user_id", description: "ID of the user that produced the snapshot."},
		}, build: func(m rowsModel) (string, error) {
			query := "SELECT * FROM MD_INFORMATION_SCHEMA.DATABASE_SNAPSHOTS"
			if !m.DatabaseName.IsNull() {
				query += " WHERE lower(database_name) = lower(" + sqlbuild.StringLiteral(m.DatabaseName.ValueString()) + ")"
			}
			return appendRowLimitOffset(query+" ORDER BY database_name, created_ts, snapshot_id", m), nil
		}},
		{name: "owned_shares", description: "Reads metadata for shares owned by the current MotherDuck account.", attrs: []string{"name", "limit", "offset"}, typedRows: []typedRowAttribute{
			{name: "name", description: "Share name."},
			{name: "source_database", source: "source_db_name", description: "Database backing the share."},
			{name: "source_database_uuid", source: "source_db_uuid", description: "UUID of the database backing the share."},
			{name: "access", description: "Share access mode."},
			{name: "visibility", description: "Share visibility mode."},
			{name: "update_mode", source: "update", description: "Share update mode."},
			{name: "include_pattern", description: "Catalog include patterns applied to the share."},
			{name: "url", description: "Share URL. This is sensitive because unrestricted share URLs can grant access.", sensitive: true},
			{name: "created_ts", description: "Share creation timestamp."},
		}, build: func(m rowsModel) (string, error) {
			query := "SELECT * FROM MD_INFORMATION_SCHEMA.OWNED_SHARES"
			if !m.Name.IsNull() {
				query += " WHERE lower(name) = lower(" + sqlbuild.StringLiteral(m.Name.ValueString()) + ")"
			}
			return appendRowLimitOffset(query+" ORDER BY name", m), nil
		}},
		{name: "shared_with_me", description: "Reads metadata for shares discoverable by the current MotherDuck account. Hidden shares can be accessed by URL but are not listed.", attrs: []string{"name", "limit", "offset"}, typedRows: []typedRowAttribute{
			{name: "name", description: "Share name."},
			{name: "source_database", source: "source_db_name", description: "Always null. MotherDuck does not report the source database for received shares. Read it with the `motherduck_share` data source and the share `url`.", deprecation: "MotherDuck does not report the source database for received shares, so this attribute is always null. Use the motherduck_share data source with the share url instead."},
			{name: "owner", description: "Share owner when exposed by MotherDuck."},
			{name: "url", description: "Share URL. This is sensitive because unrestricted share URLs can grant access.", sensitive: true},
			{name: "access", description: "Share access mode."},
			{name: "visibility", description: "Share visibility mode."},
			{name: "update_mode", description: "Share update mode."},
			{name: "created_ts", description: "Share creation timestamp."},
			{name: "updated_ts", description: "Timestamp of the latest share update."},
		}, build: func(m rowsModel) (string, error) {
			query := "SELECT * FROM MD_INFORMATION_SCHEMA.SHARED_WITH_ME"
			if !m.Name.IsNull() {
				query += " WHERE lower(name) = lower(" + sqlbuild.StringLiteral(m.Name.ValueString()) + ")"
			}
			return appendRowLimitOffset(query+" ORDER BY name, owner, url", m), nil
		}},
		{name: "share_grants", description: "Lists direct user and role grants and whole-audience access on one MotherDuck share. Does not expand role membership.", requiredFunction: "md_list_share_grantees", attrs: []string{"share_name"}, requiredAttrs: []string{"share_name"}, typedRows: []typedRowAttribute{
			{name: "share_owner", description: "Account that owns the share."},
			{name: "grantee_name", description: "Role name, username, or the ENTIRE_ORGANIZATION or ALL_USERS keyword reported for an organization-wide or public share."},
			{name: "grantee_type", description: "Grantee type: role, user, organization, or domain."},
			{name: "privilege", description: "Granted share privilege."},
			{name: "granted_at", description: "Grant creation timestamp."},
		}, build: func(m rowsModel) (string, error) {
			if m.ShareName.IsNull() {
				return "", fmt.Errorf("share_name is required")
			}
			return "SELECT * FROM MD_LIST_SHARE_GRANTEES(" + sqlbuild.StringLiteral(m.ShareName.ValueString()) + ") ORDER BY grantee_type, grantee_name", nil
		}},
		{name: "share_secure_views", description: "Lists the secure views on one MotherDuck share, including views that Terraform does not manage. Only the share's owner can list them. Rows are sorted by schema and view name.", attrs: []string{"share_name"}, requiredAttrs: []string{"share_name"}, typedRows: []typedRowAttribute{
			{name: "schema_name", description: "Schema of the secure view."},
			{name: "view_name", description: "Name consumers query."},
			{name: "sql", description: "SELECT body of the secure view."},
			{name: "replaces_table", description: "`true` when the secure view stands in for the table or view of the same name, `false` for a derived relation."},
			{name: "columns", description: "JSON array of the columns the secure view returns."},
		}, postProcess: sortRowsByKeys(rowSortKey{field: "schema_name"}, rowSortKey{field: "view_name"}), build: func(m rowsModel) (string, error) {
			if m.ShareName.IsNull() {
				return "", fmt.Errorf("share_name is required")
			}
			return "SHOW SECURE VIEWS ON SHARE " + sqlbuild.QuoteIdentifier(m.ShareName.ValueString()), nil
		}},
		{name: "secrets", description: "Reads MotherDuck-managed secret metadata without exposing secret values.", attrs: []string{"name", "limit", "offset"}, typedRows: []typedRowAttribute{
			{name: "name", description: "Secret name."},
			{name: "type", description: "Secret type."},
			{name: "provider", description: "Secret provider."},
			{name: "persistent", description: "Whether the secret is persistent."},
			{name: "storage", description: "Secret storage backend."},
			{name: "scope", description: "Secret scope."},
		}, build: func(m rowsModel) (string, error) {
			query := "SELECT name, type, provider, persistent, storage, scope::VARCHAR FROM duckdb_secrets() WHERE storage = 'motherduck'"
			if !m.Name.IsNull() {
				// lower() also folds non-ASCII letters, so it matches secrets
				// such as "äpfel" for the name "Äpfel" that DuckDB keeps apart.
				query += " AND " + sqlcatalog.SecretNameFilter(m.Name.ValueString())
			}
			return appendRowLimitOffset(query+" ORDER BY name", m), nil
		}},
		{name: "buckets_for_secret", description: "Lists object-storage buckets accessible through a MotherDuck secret. Rows are sorted by bucket name. Set `limit` and `offset` to page through large listings. Paging follows bucket name order, so pages are stable. Paging reads the full bucket listing, because MotherDuck filters buckets by the secret scope after listing them and cannot stop the listing early.", requiredFunction: "md_list_buckets_for_secret", attrs: []string{"secret_name", "limit", "offset"}, requiredAttrs: []string{"secret_name"}, typedRows: []typedRowAttribute{
			{name: "name", description: "Bucket name."},
			{name: "creation_date", description: "Bucket creation date reported by the object store."},
			{name: "region", description: "Bucket region."},
			{name: "arn", description: "Bucket ARN."},
		}, postProcess: sortRowsByKeys(rowSortKey{field: "bucket_name"}, rowSortKey{field: "name"}, rowSortKey{field: "bucket"}), build: func(m rowsModel) (string, error) {
			if m.SecretName.IsNull() {
				return "", fmt.Errorf("secret_name is required")
			}
			return appendOrderedRowLimitOffset("SELECT * FROM md_list_buckets_for_secret("+sqlbuild.StringLiteral(m.SecretName.ValueString())+")", "ALL", m), nil
		}},
		{name: "files", description: "Lists files and folders for an object-storage path through MotherDuck SQL. Rows are sorted by name. Set `limit` and `offset` to page through large listings. Paging follows object key order, where a folder sorts as its name followed by a slash, so pages are stable. MotherDuck stops listing once it has returned one entry more than `limit` plus `offset`, or lists everything when that sum exceeds 4294967294.", requiredFunction: "md_list_files", attrs: []string{"path", "limit", "offset"}, requiredAttrs: []string{"path"}, typedRows: []typedRowAttribute{
			{name: "name", description: "File or folder name relative to `path`."},
			{name: "type", description: "Entry type: `file` or `folder`."},
			{name: "size", description: "File size in bytes. Null for folders."},
			{name: "last_modified", description: "File modification timestamp. Null for folders."},
		}, postProcess: sortRowsByKeys(rowSortKey{field: "path"}, rowSortKey{field: "name"}, rowSortKey{field: "key"}), build: func(m rowsModel) (string, error) {
			if m.Path.IsNull() {
				return "", fmt.Errorf("path is required")
			}
			return appendOrderedRowLimitOffset("SELECT * FROM md_list_files("+sqlbuild.StringLiteral(m.Path.ValueString())+nativeListLimit(m)+")", objectKeyOrder, m), nil
		}},
		{name: "roles", description: "Lists MotherDuck roles visible to the current account.", typedRows: []typedRowAttribute{
			{name: "role_name", description: "Role name."},
			{name: "role_type", description: "Role type."},
			{name: "included_roles", description: "Roles directly included in this role."},
			{name: "created_at", description: "Role creation timestamp."},
		}, postProcess: sortRowsBy("role_name"), build: func(m rowsModel) (string, error) {
			return "SHOW ALL ROLES", nil
		}},
		{name: "role_members", description: "Lists users and roles directly granted to one MotherDuck role using SHOW USERS OF ROLE and SHOW ROLES OF ROLE.", attrs: []string{"role_name"}, requiredAttrs: []string{"role_name"}, typedRows: []typedRowAttribute{
			{name: "member_name", description: "User or role principal name."},
			{name: "member_type", description: "Principal type: user or role."},
			{name: "email", description: "User email when the member is a user. Null for service accounts and role members."},
			{name: "is_service_account", description: "Whether the user member is a service account."},
			{name: "granted_at", description: "Grant creation timestamp."},
		}, build: func(m rowsModel) (string, error) {
			if m.RoleName.IsNull() {
				return "", fmt.Errorf("role_name is required")
			}
			role := sqlbuild.QuoteIdentifier(m.RoleName.ValueString())
			return "SHOW USERS OF ROLE " + role, nil
		}},
		{name: "roles_for_user", description: "Lists roles granted to one MotherDuck user, including inherited membership.", attrs: []string{"username"}, requiredAttrs: []string{"username"}, typedRows: roleMembershipRows(), postProcess: sortRowsBy("role_name"), build: func(m rowsModel) (string, error) {
			if m.Username.IsNull() {
				return "", fmt.Errorf("username is required")
			}
			return "SHOW ROLES TO USER " + sqlbuild.QuoteIdentifier(m.Username.ValueString()), nil
		}},
		{name: "roles_for_role", description: "Lists roles granted to one MotherDuck role, including inherited membership.", attrs: []string{"role_name"}, requiredAttrs: []string{"role_name"}, typedRows: roleMembershipRows(), postProcess: sortRowsBy("role_name"), build: func(m rowsModel) (string, error) {
			if m.RoleName.IsNull() {
				return "", fmt.Errorf("role_name is required")
			}
			return "SHOW ROLES TO ROLE " + sqlbuild.QuoteIdentifier(m.RoleName.ValueString()), nil
		}},
		{name: "dives", description: "Lists MotherDuck Dives available to the current account. Rows in the returned page are sorted by Dive ID.", requiredFunction: "md_list_dives", pagingMax: maxInteger, attrs: []string{"limit", "offset", "include_org_shares"}, typedRows: diveSummaryRows(), postProcess: sortRowsByKeys(rowSortKey{field: "id"}), build: func(m rowsModel) (string, error) {
			args := map[string]string{}
			suffix := nativePaging(args, `"limit"`, `"offset"`, m)
			if !m.IncludeOrgShares.IsNull() {
				args["include_org_shares"] = sqlbuild.BoolLiteral(m.IncludeOrgShares.ValueBool())
			}
			return "SELECT * FROM MD_LIST_DIVES" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "dive", description: "Reads metadata for one MotherDuck Dive, including its current version and content.", requiredFunction: "md_get_dive", attrs: []string{"dive_id"}, requiredAttrs: []string{"dive_id"}, typedRows: append(diveRowsWithRequiredResourcesFrom("version_required_resources"),
			typedRowAttribute{name: "version_id", description: "ID of the current Dive version."},
			typedRowAttribute{name: "version_storage_url", description: "Storage URL of the current Dive version. Sensitive because it locates the Dive content.", sensitive: true},
			typedRowAttribute{name: "version_description", description: "Description of the current Dive version."},
			typedRowAttribute{name: "version_created_at", description: "Creation timestamp of the current Dive version."},
			typedRowAttribute{name: "version_api_version", description: "Dive API version of the current Dive version."},
			typedRowAttribute{name: "version_required_resources", description: "JSON list of resources the current Dive version requires. Sensitive because entries can include share URLs.", sensitive: true},
			typedRowAttribute{name: "content", description: "Dive source code of the current version. Sensitive because it can embed queries and account details.", sensitive: true},
		), build: func(m rowsModel) (string, error) {
			if m.DiveID.IsNull() {
				return "", fmt.Errorf("dive_id is required")
			}
			return "SELECT * FROM MD_GET_DIVE(id := " + sqlbuild.StringLiteral(m.DiveID.ValueString()) + "::UUID)", nil
		}},
		{name: "dive_versions", description: "Lists versions for one MotherDuck Dive. Set `limit` and `offset` to page through the version history. Rows in the returned page are sorted newest version first.", requiredFunction: "md_list_dive_versions", pagingMax: maxInteger, attrs: []string{"dive_id", "limit", "offset"}, requiredAttrs: []string{"dive_id"}, typedRows: []typedRowAttribute{
			{name: "id", description: "Dive ID."},
			{name: "version", description: "Dive version number."},
			{name: "storage_url", description: "Storage URL of the version. Sensitive because it locates the Dive content.", sensitive: true},
			{name: "description", description: "Version description."},
			{name: "created_at", description: "Version creation timestamp."},
			{name: "api_version", description: "Dive API version of the version."},
			{name: "required_resources", description: "JSON list of resources the version requires. Sensitive because entries can include share URLs.", sensitive: true},
		}, postProcess: sortRowsByKeys(newestVersionFirst()...), build: func(m rowsModel) (string, error) {
			if m.DiveID.IsNull() {
				return "", fmt.Errorf("dive_id is required")
			}
			args := map[string]string{"id": sqlbuild.StringLiteral(m.DiveID.ValueString()) + "::UUID"}
			suffix := diveVersionPaging(args, m)
			return "SELECT * FROM MD_LIST_DIVE_VERSIONS" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "flights", description: "Lists MotherDuck Flights available to the current account. Callers with organization-wide Flight visibility can restrict results to their own Flights. MotherDuck returns up to 5,000 Flights when `limit` is omitted. Set `limit` and `offset` to page through larger accounts. Rows in the returned page are sorted by Flight ID.", requiredFunction: "md_list_flights", pagingMax: maxUInteger, attrs: []string{"limit", "offset", "owner_only"}, typedRows: flightSummaryRows(), postProcess: sortRowsByKeys(rowSortKey{field: "flight_id"}), build: func(m rowsModel) (string, error) {
			args := map[string]string{}
			suffix := nativePaging(args, `"LIMIT"`, `"OFFSET"`, m)
			if !m.OwnerOnly.IsNull() {
				args["owner_only"] = fmt.Sprintf("%t", m.OwnerOnly.ValueBool())
			}
			return "SELECT * FROM MD_LIST_FLIGHTS" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "flight", description: "Reads metadata for one MotherDuck Flight.", requiredFunction: "md_get_flight", attrs: []string{"flight_id"}, requiredAttrs: []string{"flight_id"}, typedRows: flightSummaryRows(), build: func(m rowsModel) (string, error) {
			if m.FlightID.IsNull() {
				return "", fmt.Errorf("flight_id is required")
			}
			return "SELECT * FROM MD_GET_FLIGHT(flight_id := " + sqlbuild.StringLiteral(m.FlightID.ValueString()) + "::UUID)", nil
		}},
		{name: "github_installations", description: "Lists the organization's GitHub App installations and the repositories each installation can read. Rows are ordered by installation ID.", requiredFunction: "md_list_github_installations", attrs: []string{"limit", "offset"}, typedRows: []typedRowAttribute{
			{name: "installation_id", description: "GitHub App installation ID as a decimal string."},
			{name: "account_login", description: "GitHub user or organization that installed the app."},
			{name: "status", description: "Installation status, such as `active`, `suspended`, or `disconnected`."},
			{name: "repository_selection", description: "Whether the installation can read `all` or `selected` repositories. Can be null."},
			{name: "repositories", description: "JSON array of repositories with `repo_full_name` and nullable `default_branch`. Sensitive because it can list private repositories.", sensitive: true},
		}, build: func(m rowsModel) (string, error) {
			return appendRowLimitOffset("SELECT installation_id, account_login, status, repository_selection, list_sort(repositories) AS repositories FROM MD_LIST_GITHUB_INSTALLATIONS() ORDER BY installation_id", m), nil
		}},
		{name: "flight_versions", description: "Lists versions for one MotherDuck Flight. MotherDuck returns up to 5,000 versions when `limit` is omitted. Set `limit` and `offset` to page through more. Rows in the returned page are sorted newest version first and include the `instance_type` of each version.", requiredFunction: "md_list_flight_versions", pagingMax: maxUInteger, attrs: []string{"flight_id", "limit", "offset"}, requiredAttrs: []string{"flight_id"}, typedRows: []typedRowAttribute{
			{name: "version_id", description: "Flight version ID."},
			{name: "flight_id", description: "Flight ID."},
			{name: "flight_version", description: "Flight version number."},
			{name: "created_at", description: "Version creation timestamp."},
			{name: "access_token_name", description: "Name of the access token the version runs with."},
			{name: "flight_secret_names", description: "JSON list of secret names available to the version."},
			{name: "config", description: "JSON object of configuration values for the version. Sensitive because configuration can carry credentials.", sensitive: true},
			{name: "max_runtime_sec", description: "Maximum run time in seconds."},
			{name: "instance_type", description: "Instance type the version runs on."},
			{name: "origin", description: "JSON object with the GitHub repository, path, ref, commit SHA, commit subject and tree SHA under `github`. Null for direct versions and clients without origin metadata. Sensitive because it can identify private code.", sensitive: true},
		}, postProcess: sortRowsByKeys(newestVersionFirst()...), build: func(m rowsModel) (string, error) {
			if m.FlightID.IsNull() {
				return "", fmt.Errorf("flight_id is required")
			}
			args := map[string]string{"flight_id": sqlbuild.StringLiteral(m.FlightID.ValueString()) + "::UUID"}
			suffix := nativePaging(args, `"LIMIT"`, `"OFFSET"`, m)
			return "SELECT * FROM MD_LIST_FLIGHT_VERSIONS" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "flight_runs", description: "Lists runs for one MotherDuck Flight, newest first. MotherDuck skips `offset` runs and returns up to `limit` runs, defaulting to 50. New runs can shift the results between page requests.", requiredFunction: "md_list_flight_runs", pagingMax: maxUInteger, attrs: []string{"flight_id", "limit", "offset"}, requiredAttrs: []string{"flight_id"}, typedRows: []typedRowAttribute{
			{name: "run_id", description: "Flight run ID."},
			{name: "flight_id", description: "Flight ID."},
			{name: "flight_name", description: "Flight name."},
			{name: "flight_version", description: "Flight version the run used."},
			{name: "config", description: "JSON object of configuration values for the run. Sensitive because configuration can carry credentials.", sensitive: true},
			{name: "run_number", description: "Flight run number."},
			{name: "is_scheduled", description: "Whether the run was started by the Flight schedule."},
			{name: "status", description: "Flight run status."},
			{name: "created_at", description: "Run creation timestamp."},
			{name: "started_at", description: "Run start timestamp."},
			{name: "ended_at", description: "Run end timestamp."},
			{name: "scheduled_at", description: "Scheduled run timestamp."},
			{name: "cancelled_at", description: "Run cancellation timestamp."},
			{name: "exit_code", description: "Process exit code of the run."},
			{name: "started_by_id", description: "ID of the user or service account that started the run, when available."},
			{name: "started_by_name", description: "Name of the user or service account that started the run, when available."},
		}, postProcess: sortRowsByKeys(rowSortKey{field: "run_number", descending: true}), build: func(m rowsModel) (string, error) {
			if m.FlightID.IsNull() {
				return "", fmt.Errorf("flight_id is required")
			}
			args := map[string]string{"flight_id": sqlbuild.StringLiteral(m.FlightID.ValueString()) + "::UUID"}
			suffix := nativePaging(args, `"LIMIT"`, `"OFFSET"`, m)
			return "SELECT * FROM MD_LIST_FLIGHT_RUNS" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "flight_logs", description: "Reads line-oriented logs for one MotherDuck Flight run, in ascending line order. Without `limit`, MotherDuck returns only the most recent 100 lines. Set `limit` to read a window of lines from the start of the log, add `offset` to skip lines, and set `order = \"desc\"` to count the window from the end of the log instead. MotherDuck applies the window on the server, so large logs are not transferred in full. An `offset` without `limit` skips lines within the most recent 100. Set `limit` to read more of a long log. Set `filter` or `after_line_number` to search forward through the whole log instead. One such read covers up to 20,000 matching lines and can stop early on a very long log, which `with_markers` reveals.", requiredFunction: "md_get_flight_logs", pagingMax: maxUInteger, validate: validateFlightLogScan, attrs: []string{"flight_id", "run_number", "limit", "offset", "order", "filter", "after_line_number", "with_markers"}, requiredAttrs: []string{"flight_id", "run_number"}, typedRows: []typedRowAttribute{
			{name: "line_number", description: "Absolute zero-based position of the line in the Flight run log."},
			{name: "reported_at", description: "Timestamp reported for the Flight log line."},
			{name: "line", description: "Flight stdout or stderr line.", sensitive: true},
		}, build: flightLogsQuery},
		{name: "guides", description: "Lists MotherDuck Guides visible to the current account, optionally filtered by topic or referenced object. Rows in the returned page are sorted by Guide ID.", requiredFunction: "md_list_guides", pagingMax: maxUInteger, postProcess: sortRowsByKeys(rowSortKey{field: "id"}), attrs: []string{"topic", "reference_type", "reference_url", "reference_schema", "reference_table", "reference_column", "reference_view", "reference_macro", "reference_uuid", "limit", "offset"}, typedRows: guideSummaryRows(), build: func(m rowsModel) (string, error) {
			args := map[string]string{}
			if !m.Topic.IsNull() {
				args["topic"] = sqlbuild.StringLiteral(m.Topic.ValueString())
			}
			reference, hasReference, err := guideReferenceFilterArg(m)
			if err != nil {
				return "", err
			}
			if hasReference {
				args["reference"] = reference
			}
			suffix := nativePaging(args, `"limit"`, `"offset"`, m)
			return "SELECT * FROM MD_LIST_GUIDES" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "guide", description: "Reads one MotherDuck Guide, including its content and references. Reads the current version unless `version` is set.", requiredFunction: "md_get_guide", attrs: []string{"guide_id", "version"}, requiredAttrs: []string{"guide_id"}, typedRows: append(guideSummaryRows(),
			typedRowAttribute{name: "version", description: "Guide version returned in this row."},
			typedRowAttribute{name: "version_change_comment", description: "Change comment of the returned version."},
			typedRowAttribute{name: "version_external_id", description: "External ID of the returned version."},
			typedRowAttribute{name: "version_created_at", description: "Creation timestamp of the returned version."},
			typedRowAttribute{name: "references", description: "JSON list of objects the Guide references. Sensitive because catalog references can include share URLs.", sensitive: true},
			typedRowAttribute{name: "content", description: "Guide Markdown content of the returned version. Sensitive because it can include account details.", sensitive: true},
		), build: func(m rowsModel) (string, error) {
			if m.GuideID.IsNull() {
				return "", fmt.Errorf("guide_id is required")
			}
			args := map[string]string{"id": sqlbuild.StringLiteral(m.GuideID.ValueString()) + "::UUID"}
			if !m.Version.IsNull() && !m.Version.IsUnknown() {
				args["version"] = fmt.Sprintf("%d", m.Version.ValueInt64())
			}
			return "SELECT * FROM MD_GET_GUIDE" + sqlbuild.NamedArgs(args), nil
		}},
		{name: "guide_versions", description: "Lists version history for one MotherDuck Guide without returning content. Rows in the returned page are sorted newest version first.", requiredFunction: "md_list_guide_versions", pagingMax: maxUInteger, attrs: []string{"guide_id", "limit", "offset"}, requiredAttrs: []string{"guide_id"}, typedRows: []typedRowAttribute{
			{name: "version", description: "Guide version number."},
			{name: "change_comment", description: "Version change comment."},
			{name: "external_id", description: "External ID recorded for the version."},
			{name: "created_at", description: "Version creation timestamp."},
		}, postProcess: sortRowsByKeys(newestVersionFirst()...), build: func(m rowsModel) (string, error) {
			if m.GuideID.IsNull() {
				return "", fmt.Errorf("guide_id is required")
			}
			args := map[string]string{"id": sqlbuild.StringLiteral(m.GuideID.ValueString()) + "::UUID"}
			suffix := nativePaging(args, `"limit"`, `"offset"`, m)
			return "SELECT * FROM MD_LIST_GUIDE_VERSIONS" + sqlbuild.NamedArgs(args) + suffix, nil
		}},
		{name: "current_user_tokens", description: "Lists access token metadata for the principal of the current MotherDuck SQL session. Works without organization admin permission. Rows carry no token IDs or token values. Use `motherduck_user_tokens` with an admin token when you need token IDs. Rows are sorted by token name.", requiredFunction: "md_access_tokens", typedRows: []typedRowAttribute{
			{name: "token_name", description: "Access token name."},
			{name: "token_type", description: "Access token type."},
			{name: "created_ts", description: "Token creation timestamp."},
			{name: "expire_at", description: "Token expiration timestamp. Null when the token does not expire."},
		}, postProcess: sortRowsByKeys(rowSortKey{field: "token_name"}, rowSortKey{field: "created_ts"}), build: func(m rowsModel) (string, error) {
			return "SELECT * FROM md_access_tokens()", nil
		}},
		{name: "storage_info", description: "Reads storage usage for the databases in the organization from `MD_INFORMATION_SCHEMA.STORAGE_INFO`, or from `STORAGE_INFO_HISTORY` when `include_history` is true. Requires an organization admin token. Rows are sorted by database name, database ID, and computation time.", attrs: []string{"database_name", "include_history", "limit", "offset"}, permissionHint: "motherduck_storage_info reads organization storage usage, which only organization admins can query. Use a MotherDuck token for an organization admin.", typedRows: []typedRowAttribute{
			{name: "database_name", description: "Database name."},
			{name: "database_id", description: "Database UUID."},
			{name: "created_ts", description: "Database creation timestamp."},
			{name: "deleted_ts", description: "Database deletion timestamp. Null for databases that still exist."},
			{name: "user_name", description: "User that owns the database."},
			{name: "active_bytes", description: "Bytes referenced by the current database state."},
			{name: "historical_bytes", description: "Bytes kept for historical snapshots."},
			{name: "retained_for_clone_bytes", description: "Bytes retained because other databases were cloned from this one."},
			{name: "failsafe_bytes", description: "Bytes kept in failsafe storage."},
			{name: "transient", description: "Whether the database is transient."},
			{name: "historical_snapshot_retention", description: "Historical snapshot retention as server interval text."},
			{name: "computed_ts", description: "Timestamp at which MotherDuck computed the storage figures."},
		}, build: func(m rowsModel) (string, error) {
			table := "MD_INFORMATION_SCHEMA.STORAGE_INFO"
			if !m.IncludeHistory.IsNull() && !m.IncludeHistory.IsUnknown() && m.IncludeHistory.ValueBool() {
				table = "MD_INFORMATION_SCHEMA.STORAGE_INFO_HISTORY"
			}
			query := "SELECT * FROM " + table
			if !m.DatabaseName.IsNull() {
				query += " WHERE lower(database_name) = lower(" + sqlbuild.StringLiteral(m.DatabaseName.ValueString()) + ")"
			}
			return appendRowLimitOffset(query+" ORDER BY database_name, database_id, computed_ts", m), nil
		}},
		{name: "compute_usage", description: "Reads Duckling compute usage for the organization from `MD_INFORMATION_SCHEMA.COMPUTE_USAGE`. Each row covers one Duckling for one user in one 30-second window and reports its billable uptime and query count. Requires a Business plan and query history access, which organization admins have. Rows are sorted by window start, user name, and Duckling ID. Set `start_time` to bound long histories.", requiredFunction: "md_compute_usage", attrs: []string{"username", "start_time", "end_time", "limit", "offset"},
			permissionSummary: "MotherDuck query history access required",
			permissionMarkers: []string{"missing permission for query history", "query history is not available on your plan"},
			permissionHint:    "motherduck_compute_usage reads query history, which needs a Business plan and query history access. Organization admins have that access. Use a MotherDuck token for a principal with query history access.",
			typedRows: []typedRowAttribute{
				{name: "start_time", description: "Start of the 30-second usage window, inclusive."},
				{name: "end_time", description: "End of the 30-second usage window, exclusive."},
				{name: "user_id", description: "UUID of the user or service account that used the Duckling."},
				{name: "user_name", description: "Name of the user or service account that used the Duckling."},
				{name: "duckling_size", description: "Duckling size name, for example `Pulse` or `Standard`."},
				{name: "duckling_id", description: "Duckling ID. Can be empty when MotherDuck did not record one."},
				{name: "is_read_scaling", description: "Whether the Duckling is a read-scaling replica, as `true` or `false`. Null when MotherDuck did not record it."},
				{name: "uptime_seconds", description: "Billable Duckling uptime in the window, in seconds, as a decimal string."},
				{name: "duckling_size_multiplier", description: "Billing multiplier of the Duckling size, for example `0.25` for Pulse and `1` for Standard."},
				{name: "queries", description: "Number of queries the Duckling ran in the window."},
			},
			validate: validateUsageWindow("Invalid MotherDuck compute usage window"),
			build: func(m rowsModel) (string, error) {
				filters, err := usageFilters(m, "start_time >= ", "end_time <= ")
				if err != nil {
					return "", err
				}
				query := "SELECT * FROM MD_INFORMATION_SCHEMA.COMPUTE_USAGE"
				if len(filters) > 0 {
					query += " WHERE " + strings.Join(filters, " AND ")
				}
				return appendRowLimitOffset(query+" ORDER BY start_time, user_name, duckling_id, is_read_scaling", m), nil
			}},
		{name: "flight_usage", description: "Reads organization Flight usage from `MD_INFORMATION_SCHEMA.FLIGHT_USAGE`. Each row reports Flight hours for one successful run. Requires query history access. Rows are sorted by finish time and run ID.", requiredFunction: "md_flight_usage", attrs: []string{"flight_id", "username", "start_time", "end_time", "limit", "offset"},
			attrDescriptions: map[string]string{
				"username":   "Optional user or service account recorded on the usage row. Matches without regard to case.",
				"start_time": "Optional RFC 3339 timestamp. Returns only runs that finished at or after this time.",
				"end_time":   "Optional RFC 3339 timestamp. Returns only runs that finished before this time. Must be later than `start_time` when both are set.",
			},
			permissionSummary: "MotherDuck query history access required",
			permissionMarkers: []string{"missing permission for query history", "query history is not available on your plan"},
			permissionHint:    "motherduck_flight_usage requires a Business plan and a SQL token with query history access, such as an organization admin's token.",
			typedRows: []typedRowAttribute{
				{name: "run_id", description: "Flight run UUID."},
				{name: "start_time", description: "When the run started."},
				{name: "end_time", description: "When the run finished."},
				{name: "user_id", description: "UUID of the user or service account recorded for usage."},
				{name: "user_name", description: "Name of the user or service account recorded for usage."},
				{name: "flight_id", description: "Flight UUID."},
				{name: "flight_name", description: "Flight name."},
				{name: "flight_size", description: "Runner size, for example `F16`."},
				{name: "trigger_type", description: "How the run started, either `manual` or `scheduled`."},
				{name: "flight_hours", description: "Usage in Flight hours as a numeric string. Use `tonumber()` for arithmetic."},
			},
			validate: validateUsageWindow("Invalid MotherDuck Flight usage window"),
			build: func(m rowsModel) (string, error) {
				filters, err := usageFilters(m, "end_time >= ", "end_time < ")
				if err != nil {
					return "", err
				}
				if !m.FlightID.IsNull() {
					if detail, ok := tfvalidators.ValidateUUIDValue(m.FlightID.ValueString(), "flight_id"); !ok {
						return "", fmt.Errorf("%s", detail)
					}
					filters = append(filters, "flight_id = "+sqlbuild.StringLiteral(m.FlightID.ValueString())+"::UUID")
				}
				query := "SELECT * FROM MD_INFORMATION_SCHEMA.FLIGHT_USAGE"
				if len(filters) > 0 {
					query += " WHERE " + strings.Join(filters, " AND ")
				}
				return appendRowLimitOffset(query+" ORDER BY end_time, run_id", m), nil
			}},
		{name: "agent_usage", description: "Reads agent usage for the organization from `MD_INFORMATION_SCHEMA.AGENT_USAGE`. Each row covers one agent run, which is one turn of a MotherDuck agent chat, and reports the AI units it used. Requires a Business plan and query history access, which organization admins have. Rows are sorted by run finish time, session ID, and run sequence. Set `start_time` to bound long histories.", requiredFunction: "md_agent_usage", attrs: []string{"username", "start_time", "end_time", "limit", "offset"},
			attrDescriptions: map[string]string{
				"username":   "Optional MotherDuck user name. Returns only runs that the user started.",
				"start_time": "Optional RFC 3339 timestamp, for example `2026-11-01T00:00:00Z`. Returns only runs that finished at or after it.",
				"end_time":   "Optional RFC 3339 timestamp, for example `2026-11-02T00:00:00Z`. Returns only runs that finished before it. Must be later than `start_time` when both are set.",
			},
			permissionSummary: "MotherDuck query history access required",
			permissionMarkers: []string{"missing permission for query history", "query history is not available on your plan"},
			permissionHint:    "motherduck_agent_usage reads the organization usage database, which needs a Business plan and query history access. Organization admins have that access. Use a MotherDuck token for a principal with query history access.",
			typedRows: []typedRowAttribute{
				{name: "start_time", description: "Start of the first billed step of the run, excluding agent setup time. For runs recorded before MotherDuck stored step times, it is the same as `end_time`. Null when the MotherDuck client reports only `run_finished_ts`."},
				{name: "end_time", description: "End of the last billed step of the run, which is when the run finished."},
				{name: "run_finished_ts", description: "When the run finished. The same value as `end_time`.", deprecation: "MotherDuck replaced run_finished_ts with start_time and end_time. Use end_time, which holds the same value."},
				{name: "user_id", description: "UUID of the user who started the run."},
				{name: "user_name", description: "Name of the user who started the run."},
				{name: "surface", description: "Product surface the run came from, for example `chat`. Null for runs recorded before MotherDuck stored it."},
				{name: "session_id", description: "UUID of the agent session. For the `chat` surface it is the chat ID."},
				{name: "run_seq", description: "Sequence number of the run within its session."},
				{name: "ai_units", description: "AI units the run used, as a decimal string. Current MotherDuck clients report nine decimal places."},
			},
			validate:    validateUsageWindow("Invalid MotherDuck agent usage window"),
			postProcess: fillAgentUsageFinishTime,
			build: func(m rowsModel) (string, error) {
				filters, err := usageFilters(m, agentUsageFinishedAt+" >= ", agentUsageFinishedAt+" < ")
				if err != nil {
					return "", err
				}
				query := "SELECT * EXCLUDE (" + agentUsageFinishedAt + ") FROM (SELECT *, COLUMNS('^(end_time|run_finished_ts)$') AS " + agentUsageFinishedAt + " FROM MD_INFORMATION_SCHEMA.AGENT_USAGE)"
				if len(filters) > 0 {
					query += " WHERE " + strings.Join(filters, " AND ")
				}
				return appendRowLimitOffset(query+" ORDER BY "+agentUsageFinishedAt+", session_id, run_seq", m), nil
			}},
		objectGranteesSpec("dive", "Dive", "read", "md_list_dive_grantees"),
		objectGranteesSpec("flight", "Flight", "run", "md_list_flight_grantees"),
		objectGranteesSpec("guide", "Guide", "read", "md_list_guide_grantees"),
	}
}

// objectGranteesSpec lists who holds a grant on one Dive, Flight, or Guide.
func objectGranteesSpec(object, label, privilege, function string) rowSpec {
	idAttr := object + "_id"
	return rowSpec{
		name:             object + "_grantees",
		description:      fmt.Sprintf("Lists the users, roles, and organization that hold a grant on one MotherDuck %s, read from `%s`. Ownership alone does not appear as a grant. The %s must be visible to the current principal. Rows are sorted by grantee type and grantee name.", label, strings.ToUpper(function), label),
		requiredFunction: function,
		attrs:            []string{idAttr},
		requiredAttrs:    []string{idAttr},
		typedRows: []typedRowAttribute{
			{name: "grantee_name", description: "User name, role name, or organization name. Null when the caller cannot see grantee names."},
			{name: "grantee_type", description: "Grantee type: `user`, `role`, or `organization`."},
			{name: "privilege", description: fmt.Sprintf("Granted %s privilege. Currently always `%s`.", label, privilege)},
		},
		build: func(m rowsModel) (string, error) {
			id, ok := m.attribute(idAttr).(*types.String)
			if !ok || id.IsNull() || id.IsUnknown() {
				return "", fmt.Errorf("%s is required", idAttr)
			}
			if detail, valid := tfvalidators.ValidateUUIDValue(id.ValueString(), idAttr); !valid {
				return "", fmt.Errorf("%s", detail)
			}
			return "SELECT grantee_name, grantee_type, privilege FROM " + strings.ToUpper(function) + "(" + sqlbuild.StringLiteral(id.ValueString()) + "::UUID) ORDER BY lower(grantee_type), lower(grantee_name), grantee_name, lower(privilege)", nil
		},
	}
}

// usageFilters builds the user and time window filters shared by the usage
// data sources. Time bounds are sent in UTC.
func usageFilters(m rowsModel, startSQL, endSQL string) ([]string, error) {
	var filters []string
	if !m.Username.IsNull() && !m.Username.IsUnknown() {
		filters = append(filters, "lower(user_name) = lower("+sqlbuild.StringLiteral(m.Username.ValueString())+")")
	}
	for _, bound := range []struct {
		value types.String
		sql   string
	}{{m.StartTime, startSQL}, {m.EndTime, endSQL}} {
		if bound.value.IsNull() || bound.value.IsUnknown() {
			continue
		}
		at, err := time.Parse(time.RFC3339, bound.value.ValueString())
		if err != nil {
			return nil, err
		}
		filters = append(filters, bound.sql+sqlbuild.StringLiteral(at.UTC().Format(time.RFC3339Nano))+"::TIMESTAMPTZ")
	}
	return filters, nil
}

// agentUsageFinishedAt names the run finish time in agent usage queries.
// MotherDuck clients that negotiate the updated agent usage schema report
// start_time and end_time. Older clients report run_finished_ts instead.
// COLUMNS() picks whichever of the two the connected client returns, so one
// query filters and orders by finish time with either schema.
const agentUsageFinishedAt = "__md_run_finished_at"

// fillAgentUsageFinishTime copies the run finish time between end_time and the
// deprecated run_finished_ts, so both attributes hold it whichever schema the
// connected MotherDuck client reports.
func fillAgentUsageFinishTime(rows []map[string]any) []map[string]any {
	for _, row := range rows {
		end, hasEnd := row["end_time"]
		finished, hasFinished := row["run_finished_ts"]
		switch {
		case hasEnd && !hasFinished:
			row["run_finished_ts"] = end
		case hasFinished && !hasEnd:
			row["end_time"] = finished
		}
	}
	return rows
}

// validateUsageWindow rejects an empty time window at plan time.
func validateUsageWindow(summary string) func(rowsModel) *attributeConfigError {
	return func(m rowsModel) *attributeConfigError {
		if m.StartTime.IsNull() || m.StartTime.IsUnknown() || m.EndTime.IsNull() || m.EndTime.IsUnknown() {
			return nil
		}
		start, startErr := time.Parse(time.RFC3339, m.StartTime.ValueString())
		end, endErr := time.Parse(time.RFC3339, m.EndTime.ValueString())
		if startErr != nil || endErr != nil || end.After(start) {
			return nil
		}
		return &attributeConfigError{
			attribute: "end_time",
			summary:   summary,
			detail:    fmt.Sprintf("end_time %s must be later than start_time %s.", m.EndTime.ValueString(), m.StartTime.ValueString()),
		}
	}
}

// attributeConfigError is a validate error that belongs to one attribute.
type attributeConfigError struct {
	attribute string
	summary   string
	detail    string
}

func (e attributeConfigError) Error() string { return e.detail }

// permissionError reports whether a MotherDuck error is the permission error
// that permissionHint explains, and the diagnostic summary for it.
func (s rowSpec) permissionError(message string) (string, bool) {
	if s.permissionHint == "" {
		return "", false
	}
	markers := s.permissionMarkers
	if len(markers) == 0 {
		markers = []string{"admin only"}
	}
	lower := strings.ToLower(message)
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			if s.permissionSummary != "" {
				return s.permissionSummary, true
			}
			return "MotherDuck organization admin permission required", true
		}
	}
	return "", false
}

// diveSummaryRows mirrors the summary columns of MD_LIST_DIVES.
func diveSummaryRows() []typedRowAttribute {
	return diveRowsWithRequiredResourcesFrom("")
}

// diveRowsWithRequiredResourcesFrom returns the Dive summary rows with
// required_resources read from the source column. MD_GET_DIVE reports the
// resources of the current version only as version_required_resources.
func diveRowsWithRequiredResourcesFrom(source string) []typedRowAttribute {
	return []typedRowAttribute{
		{name: "id", description: "Dive ID."},
		{name: "title", description: "Dive title."},
		{name: "description", description: "Dive description."},
		{name: "owner_id", description: "Dive owner ID."},
		{name: "owner_name", description: "Dive owner name."},
		{name: "current_version", description: "Current Dive version."},
		{name: "status", description: "Dive status."},
		{name: "status_changed_at", description: "Timestamp of the latest status change."},
		{name: "status_set_by", description: "ID of the user that set the status."},
		{name: "status_applies_to_version", description: "Dive version the status applies to."},
		{name: "created_at", description: "Dive creation timestamp."},
		{name: "updated_at", description: "Dive update timestamp."},
		{name: "required_resources", source: source, description: "JSON list of resources the current Dive version requires. Sensitive because entries can include share URLs.", sensitive: true},
	}
}

func roleMembershipRows() []typedRowAttribute {
	return []typedRowAttribute{
		{name: "role_name", description: "Role name."},
		{name: "role_type", description: "Role type."},
		{name: "is_direct", description: "Whether the membership was granted directly."},
		{name: "granted_at", description: "Direct grant creation timestamp when available."},
	}
}

func guideSummaryRows() []typedRowAttribute {
	return []typedRowAttribute{
		{name: "id", description: "Guide ID."},
		{name: "topic", description: "Optional slash-separated guide topic."},
		{name: "title", description: "Guide title."},
		{name: "description", description: "Guide description."},
		{name: "owner_id", description: "Guide owner ID."},
		{name: "owner_name", description: "Guide owner name."},
		{name: "access", description: "Guide access mode."},
		{name: "current_version", description: "Current guide version."},
		{name: "created_at", description: "Guide creation timestamp."},
		{name: "updated_at", description: "Guide update timestamp."},
	}
}

func flightSummaryRows() []typedRowAttribute {
	return []typedRowAttribute{
		{name: "flight_id", description: "Flight ID."},
		{name: "flight_name", description: "Flight name."},
		{name: "schedule_cron", description: "Flight cron schedule."},
		{name: "schedule_status", description: "Flight schedule status."},
		{name: "status", description: "Flight status."},
		{name: "current_version", description: "Current Flight version."},
		{name: "created_at", description: "Flight creation timestamp."},
		{name: "updated_at", description: "Flight update timestamp."},
		{name: "owner_name", description: "Flight owner name when exposed to the caller."},
		{name: "github_link", description: "JSON object with the `repo_full_name`, `ref`, `path`, `include_config`, `include_schedule`, `state`, `last_synced_sha` and `error` of the GitHub link. Null when the Flight is not linked. Sensitive because it can identify private code.", sensitive: true},
	}
}

func guideReferenceFilterArg(model rowsModel) (string, bool, error) {
	values := []types.String{
		model.ReferenceType, model.ReferenceURL, model.ReferenceSchema, model.ReferenceTable,
		model.ReferenceColumn, model.ReferenceView, model.ReferenceMacro, model.ReferenceUUID,
	}
	hasValue := false
	for _, value := range values {
		if !value.IsNull() && !value.IsUnknown() {
			hasValue = true
			break
		}
	}
	if !hasValue {
		return "", false, nil
	}
	if model.ReferenceType.IsNull() || model.ReferenceType.IsUnknown() {
		return "", false, fmt.Errorf("reference_type is required when filtering Guides by a reference")
	}
	reference := guideref.Reference{
		Type: model.ReferenceType, URL: model.ReferenceURL, Schema: model.ReferenceSchema, Table: model.ReferenceTable,
		Column: model.ReferenceColumn, View: model.ReferenceView, Macro: model.ReferenceMacro, UUID: model.ReferenceUUID,
	}
	refType := model.ReferenceType.ValueString()
	switch guideref.Validate(reference) {
	case guideref.Valid:
		return guideref.StructLiteral(reference, types.StringNull()), true, nil
	case guideref.MissingURL:
		return "", false, fmt.Errorf("catalog Guide reference filters require reference_url beginning with the MotherDuck md scheme")
	case guideref.MultipleNarrowings:
		return "", false, fmt.Errorf("catalog Guide reference filters may set at most one of reference_table, reference_view, or reference_macro")
	case guideref.ColumnWithoutTable:
		return "", false, fmt.Errorf("catalog Guide reference filters require reference_table when reference_column is set")
	case guideref.MissingSchema:
		return "", false, fmt.Errorf("catalog Guide reference filters require reference_schema when narrowing to a table, view, or macro")
	case guideref.MissingUUID:
		return "", false, fmt.Errorf("%s Guide reference filters require reference_uuid", refType)
	default:
		return "", false, fmt.Errorf("reference_type must be catalog, dive, flight, or guide")
	}
}

// newestVersionFirst orders version listings by their version number. The
// candidate columns cover the naming used across Dive, Flight, and Guide
// version functions.
func newestVersionFirst() []rowSortKey {
	return []rowSortKey{
		{field: "version_number", descending: true},
		{field: "version", descending: true},
		{field: "flight_version", descending: true},
	}
}

// objectKeyOrder orders MD_LIST_FILES rows the way object stores list keys.
// Folders are listed as their name with the trailing slash removed, so the
// slash is restored for ordering. The order then matches the server listing,
// and a natively limited listing holds exactly the first rows of the full one.
const objectKeyOrder = "CASE WHEN type = 'folder' THEN name || '/' ELSE name END"

// nativeListLimit passes the paging window to MD_LIST_FILES, whose `limit`
// argument stops the object-store listing early. The server cannot skip rows,
// so the native limit covers the offset too and SQL paging trims the window.
//
// The window holds one entry more than the page needs. The server drops the
// key named exactly like the listed prefix and ends the listing at the first
// object-store page that yields no rows, so a first page of only that key
// would end the listing early. Keys are unique and that key sorts first, so it
// is the only one dropped and later pages always yield rows. A window above
// the UINTEGER maximum is not pushed down, because the server narrows it to
// UINTEGER. Without a limit the whole listing is needed and nothing is pushed.
func nativeListLimit(model rowsModel) string {
	if !pagingSet(model.Limit) {
		return ""
	}
	limit, offset := model.Limit.ValueInt64(), int64(0)
	if pagingSet(model.Offset) {
		offset = model.Offset.ValueInt64()
	}
	if limit > maxUInteger-1 || offset > maxUInteger-1-limit {
		return ""
	}
	return fmt.Sprintf(`, "limit" := %d`, limit+offset+1)
}

func pagingSet(value types.Int64) bool {
	return !value.IsNull() && !value.IsUnknown()
}

// nativePaging passes limit and offset to a MotherDuck function that applies
// both on the server, and returns the SQL suffix the query needs. These
// functions read a zero limit as no limit or reject it, so a zero limit reads
// one row and SQL returns none.
func nativePaging(args map[string]string, limitArg, offsetArg string, model rowsModel) string {
	if pagingSet(model.Limit) && model.Limit.ValueInt64() == 0 {
		args[limitArg] = "1"
		return " LIMIT 0"
	}
	if pagingSet(model.Limit) {
		args[limitArg] = fmt.Sprintf("%d", model.Limit.ValueInt64())
	}
	if pagingSet(model.Offset) {
		args[offsetArg] = fmt.Sprintf("%d", model.Offset.ValueInt64())
	}
	return ""
}

// MotherDuck treats a Dive version page past the last version as a missing
// Dive. Read enough leading versions and apply the offset in SQL instead.
// An omitted limit or a window too large for INTEGER reads all versions.
func diveVersionPaging(args map[string]string, model rowsModel) string {
	if !pagingSet(model.Offset) || model.Offset.ValueInt64() == 0 ||
		(pagingSet(model.Limit) && model.Limit.ValueInt64() == 0) {
		return nativePaging(args, `"limit"`, `"offset"`, model)
	}
	if pagingSet(model.Limit) && model.Limit.ValueInt64() <= maxInteger-model.Offset.ValueInt64() {
		args[`"limit"`] = fmt.Sprintf("%d", model.Limit.ValueInt64()+model.Offset.ValueInt64())
	}
	return appendRowLimitOffset(" ORDER BY version DESC", model)
}

// appendOrderedRowLimitOffset applies SQL paging to a table function that has
// no paging arguments. Paging needs a total order, so the query is ordered
// only when limit or offset is set, which keeps the unpaged query unchanged.
func appendOrderedRowLimitOffset(query, orderBy string, model rowsModel) string {
	limited := !model.Limit.IsNull() && !model.Limit.IsUnknown()
	offset := !model.Offset.IsNull() && !model.Offset.IsUnknown()
	if !limited && !offset {
		return query
	}
	return appendRowLimitOffset(query+" ORDER BY "+orderBy, model)
}

func appendRowLimitOffset(query string, model rowsModel) string {
	if !model.Limit.IsNull() && !model.Limit.IsUnknown() {
		query += fmt.Sprintf(" LIMIT %d", model.Limit.ValueInt64())
	}
	if !model.Offset.IsNull() && !model.Offset.IsUnknown() {
		query += fmt.Sprintf(" OFFSET %d", model.Offset.ValueInt64())
	}
	return query
}
