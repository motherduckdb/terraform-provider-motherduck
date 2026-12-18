package resources

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	duckdb "github.com/duckdb/duckdb-go/v2"
	resourceTimeouts "github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	mdrest "github.com/motherduckdb/terraform-provider-motherduck/internal/client/rest"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlfunc"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/tfvalidators"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type baseResource struct {
	provider *providerctx.Context
}

// Secret writes contain credentials in the SQL statement.
// Parser errors include SQL excerpts, so even a valid diagnostic prefix cannot
// safely be copied from the error message. Use only structured error categories.
func secretWriteDiagnostic(err error) string {
	detail := "MotherDuck rejected the secret definition. Check its type, provider, and parameter names."
	var duckErr *duckdb.Error
	if errors.As(err, &duckErr) {
		switch duckErr.Type {
		case duckdb.ErrorTypeParser, duckdb.ErrorTypeSyntax:
			detail = "The secret definition contains invalid SQL syntax. Check delimiters and quoting in secret_sql."
		case duckdb.ErrorTypeBinder, duckdb.ErrorTypeInvalidConfiguration, duckdb.ErrorTypeInvalidInput:
			detail = "The secret definition contains invalid or unsupported parameters. Check its type, provider, and parameter names."
		case duckdb.ErrorTypeCatalog, duckdb.ErrorTypeMissingExtension, duckdb.ErrorTypeAutoLoad, duckdb.ErrorTypeNotImplemented:
			detail = "The secret type, provider, or storage is unavailable in this connection."
		case duckdb.ErrorTypePermission:
			detail = "The current SQL identity does not have permission to write this secret."
		case duckdb.ErrorTypeConnection, duckdb.ErrorTypeNetwork, duckdb.ErrorTypeHTTP, duckdb.ErrorTypeIO:
			detail = "The secret could not be written because the connection or remote service request failed."
		}
	}
	if isAlreadyExists(err) {
		detail = "A MotherDuck secret with this name already exists."
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		detail = "The secret write was canceled or timed out."
	}
	return detail + " Raw SQL error details are omitted because they can contain credentials."
}

func (r *baseResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	providerData, ok := req.ProviderData.(*providerctx.Context)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *providerctx.Context, got %T", req.ProviderData))
		return
	}
	r.provider = providerData
}

// ModifyPlan warns when a planned SQL change cannot be applied because the
// provider has no SQL token. Offline plans stay possible, but the warning
// appears before apply instead of the error appearing after approval. REST
// resources and resources with their own ModifyPlan call the matching check
// directly.
func (r *baseResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.warnMissingSQLToken(req, resp)
}

func (r *baseResource) warnMissingSQLToken(req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.provider == nil || !planChangesResource(req) || r.provider.HasSQLCredentials() {
		return
	}
	resp.Diagnostics.AddWarning(
		"MotherDuck token not configured",
		"This plan changes MotherDuck SQL objects, but the provider has no SQL token, so terraform apply will fail. Set the provider `token` argument or the MOTHERDUCK_TOKEN environment variable before applying.",
	)
}

func (r *baseResource) warnMissingAdminToken(req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.provider == nil || !planChangesResource(req) {
		return
	}
	if _, err := r.provider.AvailableRESTClient(); err == nil {
		return
	}
	resp.Diagnostics.AddWarning(
		"MotherDuck admin token not configured",
		"This plan changes MotherDuck service accounts, access tokens, or Duckling configurations, but the provider has no admin token, so terraform apply will fail. Set the provider `admin_token` argument or the MOTHERDUCK_ADMIN_TOKEN environment variable before applying.",
	)
}

// planChangesResource reports whether the plan creates, updates, or destroys
// the resource. A plan identical to the prior state needs no credentials.
func planChangesResource(req resource.ModifyPlanRequest) bool {
	return !req.Plan.Raw.Equal(req.State.Raw)
}

func (r *baseResource) rest(resp *diag.Diagnostics) *mdrest.Client {
	client, err := r.provider.AvailableRESTClient()
	if err != nil {
		resp.AddError("MotherDuck admin token required", err.Error())
		return nil
	}
	return client
}

func (r *baseResource) sql(ctx context.Context, resp *diag.Diagnostics) providerctx.SQLClient {
	client, err := r.provider.AvailableSQLClient(ctx)
	if err != nil {
		resp.AddError("MotherDuck token required", err.Error())
		return nil
	}
	return client
}

func (r *baseResource) sqlFunctionAvailable(ctx context.Context, client sqlfunc.Exister, diags *diag.Diagnostics, functionName string, resourceName string) bool {
	available, err := sqlFunctionExists(ctx, client, functionName)
	if err != nil {
		diags.AddError("Unable to inspect MotherDuck SQL functions", err.Error())
		return false
	}
	if !available {
		diags.AddError(
			"MotherDuck SQL function unavailable",
			fmt.Sprintf("%s is not exposed by the current MotherDuck SQL session. Confirm the account, region, and client support this feature before using the %s resource.", functionName, resourceName),
		)
		return false
	}
	return true
}

// sqlFunctionExists probes for a SQL function. Operations that install
// sqlfunc.WithCache on their context probe each function once.
func sqlFunctionExists(ctx context.Context, client sqlfunc.Exister, functionName string) (bool, error) {
	return sqlfunc.Exists(ctx, client, functionName)
}

// clearableStringFromLive maps an optional string that is cleared by writing
// an empty string. The server can report a cleared value as NULL or as an
// empty string, so both read back as the configured spelling: an empty string
// when the configuration uses one and null otherwise.
func clearableStringFromLive(current types.String, live stdsql.NullString) types.String {
	if live.Valid && live.String != "" {
		return types.StringValue(live.String)
	}
	if !current.IsNull() && !current.IsUnknown() && current.ValueString() == "" {
		return types.StringValue("")
	}
	return types.StringNull()
}

func showRows(ctx context.Context, client interface {
	QueryRowsJSON(context.Context, string, ...any) (string, error)
}, query string) ([]map[string]any, error) {
	var rowsJSON string
	err := retry.SQL(ctx, func() error {
		var queryErr error
		rowsJSON, queryErr = client.QueryRowsJSON(ctx, query)
		return queryErr
	})
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(rowsJSON), &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func decodeNullableJSON[T any](raw stdsql.NullString, target *T, errorSummary string, diags *diag.Diagnostics) bool {
	if !raw.Valid || raw.String == "" || raw.String == "null" {
		return true
	}
	if err := json.Unmarshal([]byte(raw.String), target); err != nil {
		diags.AddError(errorSummary, err.Error())
		return false
	}
	return true
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *mdrest.APIError
	if errors.As(err, &apiErr) {
		return apiErr.IsEntityNotFound()
	}
	var duckErr *duckdb.Error
	if errors.As(err, &duckErr) && duckErr.Type == duckdb.ErrorTypeCatalog {
		msg := strings.ToLower(duckErr.Error())
		return strings.Contains(msg, "does not exist") ||
			strings.Contains(msg, "not found") ||
			strings.Contains(msg, "no database/share named")
	}
	return false
}

// isAlreadyExists reports whether a create failed because MotherDuck already
// has an object with the requested name. DuckDB reports this as a binder,
// catalog, or invalid-input error depending on the object type, so it matches
// the message text. REST conflicts match on status code or message.
func isAlreadyExists(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *mdrest.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusConflict || strings.Contains(strings.ToLower(apiErr.Error()), "already exists")
	}
	var duckErr *duckdb.Error
	if !errors.As(err, &duckErr) {
		return false
	}
	msg := strings.ToLower(duckErr.Error())
	return strings.Contains(msg, "already exists") || strings.Contains(msg, "already taken")
}

// createErrorDetail returns the detail for a failed create. When the object
// already exists in MotherDuck, it explains how to manage that object with
// Terraform, because the raw error does not say that import is the fix.
func createErrorDetail(err error, detail, objectType, importID string) string {
	if !isAlreadyExists(err) {
		return detail
	}
	return detail + "\n\nTo manage the existing " + objectType + " with Terraform, import it with the ID \"" + importID + "\" (in an `import` block or with `terraform import`). Otherwise, choose a different name."
}

// attachErrorDetail returns the detail for a failed database attach. When the
// database does not exist, it explains the usual cause: the database is
// created in the same configuration but not referenced, so Terraform does not
// order the creates.
func attachErrorDetail(err error, database string) string {
	if !isNotFoundFor(err, database) {
		return err.Error()
	}
	return err.Error() + "\n\nThe database \"" + database + "\" does not exist, or the SQL token cannot access it. When a `motherduck_database` in the same configuration creates it, reference that resource (for example `motherduck_database.<name>.name`) instead of a literal name so that Terraform creates the database first."
}

// schemaCreateErrorDetail adds the schema ordering hint to a table or view
// create detail when the target schema does not exist.
func schemaCreateErrorDetail(err error, detail, schemaName string) string {
	var duckErr *duckdb.Error
	if !errors.As(err, &duckErr) || !strings.Contains(strings.ToLower(duckErr.Error()), "schema with name "+strings.ToLower(schemaName)+" does not exist") {
		return detail
	}
	return detail + "\n\nThe schema \"" + schemaName + "\" does not exist in this database. When a `motherduck_schema` in the same configuration creates it, reference that resource (for example `motherduck_schema.<name>.name`) instead of a literal name so that Terraform creates the schema first."
}

// withoutSQLContext removes the "LINE n:" excerpt and caret line that DuckDB
// appends to binder and catalog errors. Use it when the excerpt shows a query
// the provider generated rather than one the user wrote.
func withoutSQLContext(msg string) string {
	if i := strings.Index(msg, "\nLINE "); i >= 0 {
		msg = msg[:i]
	}
	return strings.TrimSpace(msg)
}

// A missing dependency can carry the target in its SQL excerpt. Compare
// the catalog error itself with the expected kind and complete identifier.
func missingCatalogObject(err error, kind, name string) bool {
	var duckErr *duckdb.Error
	if !errors.As(err, &duckErr) || duckErr.Type != duckdb.ErrorTypeCatalog || name == "" {
		return false
	}
	message := strings.TrimSuffix(withoutSQLContext(duckErr.Msg), "!")
	message = strings.TrimPrefix(message, "Catalog Error: ")
	equal := strings.EqualFold
	if kind == "secret" {
		equal = catalogNamesEqual
	}
	for _, spelling := range []string{name, sqlbuild.QuoteIdentifier(name), sqlbuild.StringLiteral(name)} {
		if equal(message, "no "+kind+" named "+spelling+" found") ||
			equal(message, kind+" "+spelling+" not found") ||
			equal(message, kind+" "+spelling+" does not exist") ||
			equal(message, kind+" with name "+spelling+" not found") ||
			equal(message, kind+" with name "+spelling+" does not exist") {
			return true
		}
	}
	return false
}

func missingAttachTarget(err error, database string) bool {
	return missingCatalogObject(err, "database/share", database) || missingCatalogObject(err, "database", database)
}

func missingShare(err error, share string) bool {
	return missingCatalogObject(err, "database share", share) || missingCatalogObject(err, "share", share)
}

// isDatabaseGone reports whether a DROP inside database failed only because
// the database itself no longer exists. A connection that attached the
// database before another operation dropped it binds the statement and then
// reports the missing catalog, so the object is gone with its database. This
// happens when Pulumi destroys a database and its children in parallel, or when
// the database is dropped outside Terraform. Only a message that names this
// database matches, so errors about other catalogs still surface.
func isDatabaseGone(err error, database string) bool {
	var duckErr *duckdb.Error
	if !errors.As(err, &duckErr) || (duckErr.Type != duckdb.ErrorTypeBinder && duckErr.Type != duckdb.ErrorTypeCatalog) {
		return false
	}
	msg := strings.ToLower(duckErr.Error())
	quoted := strings.ToLower(sqlbuild.QuoteIdentifier(database))
	return strings.Contains(msg, "catalog "+quoted+" does not exist") ||
		strings.Contains(msg, "catalog with name "+strings.ToLower(database)+" does not exist")
}

// isNotFoundFor reports whether err is a not-found error about one of the
// named objects. Read paths use it instead of isNotFound so that a catalog
// error about an unrelated object (a missing information_schema view, a
// failed USE, an unavailable system catalog) is surfaced as an error rather
// than misread as "the managed object was deleted", which would drop the
// resource from state and make the next apply fail with "already exists".
// REST not-found errors are already entity-scoped and pass through unchanged.
// With no non-empty names it falls back to isNotFound.
func isNotFoundFor(err error, names ...string) bool {
	if !isNotFound(err) {
		return false
	}
	var apiErr *mdrest.APIError
	if errors.As(err, &apiErr) {
		return true
	}
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return strings.TrimSpace(n) == "" })
	if len(names) == 0 {
		return true
	}
	msg := strings.ToLower(withoutSQLContext(err.Error()))
	return slices.ContainsFunc(names, func(n string) bool {
		return containsIdentifierWord(msg, strings.ToLower(strings.TrimSpace(n)))
	})
}

// containsIdentifierWord reports whether name appears in msg as a whole
// identifier token, so a short object name such as "a" does not match the
// letters inside "catalog". Both inputs must already be lower-cased.
func containsIdentifierWord(msg, name string) bool {
	isIdent := func(r byte) bool {
		return r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
	}
	for start := 0; ; {
		idx := strings.Index(msg[start:], name)
		if idx < 0 {
			return false
		}
		idx += start
		end := idx + len(name)
		beforeOK := idx == 0 || !isIdent(msg[idx-1])
		afterOK := end == len(msg) || !isIdent(msg[end])
		if beforeOK && afterOK {
			return true
		}
		start = idx + 1
	}
}

// sqlBareOptionWordError returns a non-empty detail when value cannot be
// spliced into a SQL statement as a bare option word. It is shared by the
// plan-time attribute validator and the apply-time re-validation so an
// unknown-at-plan value cannot bypass the check.
func sqlBareOptionWordError(value string) string {
	canonical := strings.ToLower(strings.TrimSpace(value))
	if !isBareSQLWord(value) || value != canonical {
		return "Value must be a lowercase bare SQL option word containing only letters, numbers, and underscores, starting with a letter or underscore."
	}
	return ""
}

func knownInt64(value types.Int64) bool {
	return !value.IsNull() && !value.IsUnknown()
}

func resourceTimeoutsAttribute(ctx context.Context, opts resourceTimeouts.Opts) resourceschema.Attribute {
	attr := resourceTimeouts.Attributes(ctx, opts)
	nested, ok := attr.(resourceschema.SingleNestedAttribute)
	if !ok {
		return attr
	}
	nested.MarkdownDescription = "Optional operation timeouts. Values use Go duration syntax such as `30s`, `10m`, or `1h`."
	return nested
}

func timeoutContext(ctx context.Context, value resourceTimeouts.Value, operation string, defaultTimeout time.Duration, diags *diag.Diagnostics) (context.Context, context.CancelFunc) {
	var (
		duration     time.Duration
		timeoutDiags diag.Diagnostics
	)
	switch operation {
	case "create":
		duration, timeoutDiags = value.Create(ctx, defaultTimeout)
	case "read":
		duration, timeoutDiags = value.Read(ctx, defaultTimeout)
	case "update":
		duration, timeoutDiags = value.Update(ctx, defaultTimeout)
	case "delete":
		duration, timeoutDiags = value.Delete(ctx, defaultTimeout)
	default:
		duration = defaultTimeout
	}
	diags.Append(timeoutDiags...)
	if timeoutDiags.HasError() {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, duration)
}

func stringRequiresReplace() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.RequiresReplace()}
}

func stringRequiresReplaceIfConfigured() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured()}
}

func stringUseStateForUnknown() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
}

func stringOptionalComputedRequiresReplaceIfConfigured() []planmodifier.String {
	return []planmodifier.String{
		stringplanmodifier.UseStateForUnknown(),
		stringplanmodifier.RequiresReplaceIfConfigured(),
	}
}

func int64RequiresReplace() []planmodifier.Int64 {
	return []planmodifier.Int64{int64planmodifier.RequiresReplace()}
}

func int64UseStateForUnknown() []planmodifier.Int64 {
	return []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
}

func boolRequiresReplace() []planmodifier.Bool {
	return []planmodifier.Bool{boolplanmodifier.RequiresReplace()}
}

func boolUseStateForUnknown() []planmodifier.Bool {
	return []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
}

func boolRequiresReplaceIfConfigured() []planmodifier.Bool {
	return []planmodifier.Bool{boolplanmodifier.RequiresReplaceIfConfigured()}
}

func mapRequiresReplace() []planmodifier.Map {
	return []planmodifier.Map{mapplanmodifier.RequiresReplace()}
}

func sqlIdentifierValidators() []validator.String {
	return []validator.String{sqlIdentifierValidator{}}
}

// catalogNameValidators validate the name of a database or share that the
// provider creates. MotherDuck rejects those names when they contain a forward
// slash or are 255 characters or longer, which would otherwise fail only at
// apply time.
func catalogNameValidators(kind string) []validator.String {
	return []validator.String{sqlIdentifierValidator{}, objectNameValidator{kind: kind, maxLength: 254, rejectSlash: true}}
}

// secretNameValidators validate a secret name. MotherDuck fails with an
// internal error for secret names longer than 255 characters.
func secretNameValidators() []validator.String {
	return []validator.String{sqlIdentifierValidator{}, objectNameValidator{kind: "secret", maxLength: 255}}
}

func databaseTypeValidators() []validator.String {
	return []validator.String{databaseTypeValidator{}}
}

func sqlBareWordValidators() []validator.String {
	return []validator.String{sqlBareWordValidator{}}
}

func shareAccessValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck share access",
		values: []string{"organization", "restricted", "unrestricted"},
	}}
}

func shareVisibilityValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck share visibility",
		values: []string{"hidden", "discoverable"},
	}}
}

func shareUpdateModeValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck share update mode",
		values: []string{"automatic", "manual"},
	}}
}

func serviceAccountUsernameValidators() []validator.String {
	return []validator.String{serviceAccountUsernameValidator{}}
}

func shareGrantPrincipalValidators() []validator.String {
	return []validator.String{shareGrantPrincipalValidator{}}
}

func roleNameValidators() []validator.String {
	return []validator.String{roleNameValidator{}}
}

func roleGrantRoleNameValidators() []validator.String {
	return []validator.String{roleGrantRoleNameValidator{}}
}

func roleGranteeTypeValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck role grantee type",
		values: []string{"user", "role"},
	}}
}

func restUsernameValidators() []validator.String {
	return []validator.String{
		tfvalidators.StringLength("MotherDuck REST username", 1, 255),
		tfvalidators.StringMaxUTF16Units("MotherDuck REST username", 255),
		tfvalidators.RESTPathSegment("MotherDuck REST username"),
	}
}

// usernameRequiresReplace replaces a resource when its username changes,
// except for a change in letter case. MotherDuck compares usernames
// case-insensitively, so a case-only edit names the same account and is
// applied in place without an API call.
func usernameRequiresReplace() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
		func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !strings.EqualFold(req.StateValue.ValueString(), req.PlanValue.ValueString())
		},
		"Changing the username replaces the resource unless only its letter case changes.",
		"Changing the username replaces the resource unless only its letter case changes.",
	)}
}

func accessTokenNameValidators() []validator.String {
	return []validator.String{
		tfvalidators.StringLength("MotherDuck access token name", 1, 255),
		// MotherDuck measures the limit in UTF-16 code units.
		tfvalidators.StringMaxUTF16Units("MotherDuck access token name", 255),
		reservedAccessTokenNameValidator{},
	}
}

func accessTokenDescriptionValidators() []validator.String {
	return descriptionValidators("MotherDuck access token description")
}

func serviceAccountDescriptionValidators() []validator.String {
	return descriptionValidators("MotherDuck service account description")
}

func descriptionValidators(name string) []validator.String {
	return []validator.String{
		tfvalidators.StringLength(name, 1, 1000),
		// MotherDuck measures the limit in UTF-16 code units, where a
		// character outside the Basic Multilingual Plane counts twice.
		tfvalidators.StringMaxUTF16Units(name, 1000),
	}
}

// reservedAccessTokenNames are labels MotherDuck keeps for tokens it mints
// itself. The API rejects them with an exact, case-sensitive match.
var reservedAccessTokenNames = []string{"MotherDuck Extension", "MotherDuck Flights"}

type reservedAccessTokenNameValidator struct{}

func (reservedAccessTokenNameValidator) Description(context.Context) string {
	return "must not be a name reserved by MotherDuck"
}

func (v reservedAccessTokenNameValidator) MarkdownDescription(ctx context.Context) string {
	return "must not be `MotherDuck Extension` or `MotherDuck Flights`"
}

func (reservedAccessTokenNameValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if slices.Contains(reservedAccessTokenNames, req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Reserved MotherDuck access token name",
			fmt.Sprintf("Token name %q is reserved for tokens MotherDuck creates itself. Choose a different name.", req.ConfigValue.ValueString()),
		)
	}
}

func accessTokenTypeValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck access token type",
		values: []string{"read_write", "read_scaling"},
	}}
}

func accessTokenTTLValidators() []validator.Int64 {
	return []validator.Int64{tfvalidators.Int64Range("MotherDuck access token TTL", 300, 31536000)}
}

func snapshotRetentionValidators() []validator.Int64 {
	return []validator.Int64{tfvalidators.Int64Min("MotherDuck snapshot retention days", 0)}
}

func ducklingInstanceSizeValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck Duckling instance size",
		values: []string{"pulse", "standard", "jumbo", "mega", "giga"},
	}}
}

func uuidValidators() []validator.String {
	return []validator.String{tfvalidators.UUID()}
}

func nonBlankStringValidators(name string) []validator.String {
	return []validator.String{tfvalidators.StringLength(name, 1, 0)}
}

func flightRunWaitStatusValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck Flight run wait status",
		values: []string{"succeeded"},
	}}
}

func diveStatusValidators() []validator.String {
	return []validator.String{stringEnumValidator{
		name:   "MotherDuck Dive status",
		values: []string{"draft", "ready", "endorsed", "archived"},
	}}
}

func validateUUIDString(value, subject string, diags *diag.Diagnostics) bool {
	if detail, ok := tfvalidators.ValidateUUIDValue(value, subject); !ok {
		diags.AddError("Invalid MotherDuck UUID", detail)
		return false
	}
	return true
}

func ducklingCooldownValidators() []validator.Int64 {
	return []validator.Int64{tfvalidators.Int64Range("MotherDuck Duckling cooldown seconds", 60, 86400)}
}

func ducklingFlockSizeValidators() []validator.Float64 {
	return []validator.Float64{float64RangeValidator{name: "MotherDuck read-scaling flock size", min: 0, max: 64}}
}

type sqlIdentifierValidator struct{}

func (sqlIdentifierValidator) Description(context.Context) string {
	return "must be a non-empty SQL identifier without dots or leading/trailing whitespace"
}

func (sqlIdentifierValidator) MarkdownDescription(context.Context) string {
	return "must be a non-empty SQL identifier without dots or leading/trailing whitespace"
}

func (sqlIdentifierValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck SQL identifier", "SQL resource names must not be empty.")
		return
	}
	if value != trimmed {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck SQL identifier", "SQL resource names must not have leading or trailing whitespace.")
		return
	}
	if strings.Contains(value, ".") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck SQL identifier", "SQL resource names must not contain dots because Terraform state and import IDs use dots as separators.")
	}
}

// objectNameValidator enforces the MotherDuck name rules that the generic SQL
// identifier validator does not cover for objects the provider creates.
type objectNameValidator struct {
	kind        string
	maxLength   int
	rejectSlash bool
}

func (v objectNameValidator) Description(context.Context) string {
	if v.rejectSlash {
		return fmt.Sprintf("must not contain a forward slash and must be at most %d characters", v.maxLength)
	}
	return fmt.Sprintf("must be at most %d characters", v.maxLength)
}

func (v objectNameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v objectNameValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if v.rejectSlash && strings.Contains(value, "/") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck "+v.kind+" name", "MotherDuck "+v.kind+" names must not contain a forward slash.")
	}
	if n := utf8.RuneCountInString(value); n > v.maxLength {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck "+v.kind+" name", fmt.Sprintf("MotherDuck %s names must be at most %d characters. This name has %d characters.", v.kind, v.maxLength, n))
	}
}

type databaseTypeValidator struct{}

func (databaseTypeValidator) Description(context.Context) string {
	return "must be default, ducklake, or iceberg"
}

func (databaseTypeValidator) MarkdownDescription(context.Context) string {
	return "must be `default`, `ducklake`, or `iceberg`"
}

func (databaseTypeValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	canonical := strings.ToLower(strings.TrimSpace(value))
	if canonical == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck database type", "Database type must not be empty.")
		return
	}
	if canonical == "transient" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck database type", "Use `transient = true` instead of `database_type = \"transient\"`.")
		return
	}
	if value != canonical {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck database type", "Database type must use lowercase canonical value `default`, `ducklake`, or `iceberg`.")
		return
	}
	switch canonical {
	case "default", "ducklake", "iceberg":
		return
	default:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck database type", "Database type must be `default`, `ducklake`, or `iceberg`.")
	}
}

type sqlBareWordValidator struct{}

func (sqlBareWordValidator) Description(context.Context) string {
	return "must be a bare SQL option word"
}

func (sqlBareWordValidator) MarkdownDescription(context.Context) string {
	return "must be a bare SQL option word"
}

func (sqlBareWordValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if detail := sqlBareOptionWordError(req.ConfigValue.ValueString()); detail != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck SQL option", detail)
	}
}

type stringEnumValidator struct {
	name   string
	values []string
}

func (v stringEnumValidator) Description(context.Context) string {
	return "must be one of: " + strings.Join(v.values, ", ")
}

func (v stringEnumValidator) MarkdownDescription(context.Context) string {
	return "must be one of: `" + strings.Join(v.values, "`, `") + "`"
}

func (v stringEnumValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if validateStringEnumValue(req.ConfigValue.ValueString(), v.values) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, "Value must be a lowercase canonical value, one of: "+strings.Join(v.values, ", ")+".")
}

func validateStringEnumValue(value string, allowed []string) bool {
	canonical := strings.ToLower(strings.TrimSpace(value))
	for _, option := range allowed {
		if canonical == option && value == canonical {
			return true
		}
	}
	return false
}

func validateUserOrRoleGranteeType(granteeType string, diags *diag.Diagnostics) bool {
	if validateStringEnumValue(granteeType, []string{"user", "role"}) {
		return true
	}
	diags.AddAttributeError(
		path.Root("grantee_type"),
		"Invalid grantee type",
		"Value must be a lowercase canonical value, one of: user, role.",
	)
	return false
}

type serviceAccountUsernameValidator struct{}

func (serviceAccountUsernameValidator) Description(context.Context) string {
	return serviceAccountUsernameRule
}

func (serviceAccountUsernameValidator) MarkdownDescription(context.Context) string {
	return serviceAccountUsernameRule
}

func (serviceAccountUsernameValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	// Configuration names existing accounts too, so it accepts legacy
	// characters. ModifyPlan applies the creation rule to a new account.
	value := req.ConfigValue.ValueString()
	detail, ok := validateExistingServiceAccountUsernameValue(value)
	if !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck service account username", detail)
	}
}

const serviceAccountUsernameRule = "must be 3-255 UTF-16 code units, start with a letter, and contain only letters, ASCII digits, and underscores, or also hyphens, at signs, and periods for an existing account with a legacy username"

// legacyUsernameCharacters appear in usernames MotherDuck created before it
// restricted new usernames to letters, ASCII digits, and underscores, such as
// the service account mdw-writer@motherduck-com.
const legacyUsernameCharacters = "-@."

// validateServiceAccountUsernameValue applies the MotherDuck rule for a new
// username. The service checks /^\p{L}/ and /^[\p{L}\d_]*$/ with JavaScript
// Unicode regular expressions, where \d matches only ASCII digits, and
// measures the 3-255 length in UTF-16 code units.
func validateServiceAccountUsernameValue(value string) (string, bool) {
	return validateUsernameValue(value, false)
}

// validateExistingServiceAccountUsernameValue also accepts the legacy
// characters an existing account can carry, so the account can be imported
// and managed. MotherDuck rejects them when it creates an account.
func validateExistingServiceAccountUsernameValue(value string) (string, bool) {
	return validateUsernameValue(value, true)
}

func validateUsernameValue(value string, allowLegacy bool) (string, bool) {
	if length := len(utf16.Encode([]rune(value))); value != strings.TrimSpace(value) || length < 3 || length > 255 {
		return "Username must be between 3 and 255 UTF-16 code units, start with a letter, and contain only letters, ASCII digits, and underscores.", false
	}
	for i, r := range value {
		if i == 0 {
			if !unicode.IsLetter(r) {
				return "Username must start with a letter.", false
			}
			continue
		}
		if unicode.IsLetter(r) || isASCIIDigit(r) || r == '_' || (allowLegacy && strings.ContainsRune(legacyUsernameCharacters, r)) {
			continue
		}
		if allowLegacy {
			return "Username must contain only letters, ASCII digits, and underscores. An existing service account with a legacy username may also contain hyphens, at signs, and periods.", false
		}
		return "Username must contain only letters, ASCII digits, and underscores.", false
	}
	return "", true
}

type shareGrantPrincipalValidator struct{}

func (shareGrantPrincipalValidator) Description(context.Context) string {
	return "must be non-blank and must not include leading or trailing whitespace"
}

func (shareGrantPrincipalValidator) MarkdownDescription(context.Context) string {
	return "must be non-blank and must not include leading or trailing whitespace"
}

func (shareGrantPrincipalValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	detail, ok := validateShareGrantPrincipalValue(req.ConfigValue.ValueString())
	if !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck share grant username", detail)
	}
}

func validateShareGrantPrincipalValue(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "Share grant username must be non-blank.", false
	}
	if value != trimmed {
		return "Share grant username must not include leading or trailing whitespace.", false
	}
	return "", true
}

type roleNameValidator struct{}

func (roleNameValidator) Description(context.Context) string {
	return "must be 3 to 255 lowercase characters, start with a letter, contain only letters, digits, hyphens, and underscores, and must not be the reserved role name admin, builder, or explorer"
}

func (roleNameValidator) MarkdownDescription(context.Context) string {
	return "must be 3 to 255 lowercase characters, start with a letter, contain only letters, digits, hyphens, and underscores, and must not be the reserved role name `admin`, `builder`, or `explorer`"
}

func (roleNameValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if detail, ok := validateRoleNameValue(req.ConfigValue.ValueString()); !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck role name", detail)
	}
}

func validateRoleNameValue(value string) (string, bool) {
	return validateRoleNameValueWithReserved(value, true)
}

type roleGrantRoleNameValidator struct{}

func (roleGrantRoleNameValidator) Description(context.Context) string {
	return "must be 3 to 255 lowercase characters, start with a letter, and contain only letters, digits, hyphens, and underscores"
}

func (roleGrantRoleNameValidator) MarkdownDescription(context.Context) string {
	return "must be 3 to 255 lowercase characters, start with a letter, and contain only letters, digits, hyphens, and underscores"
}

func (roleGrantRoleNameValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if detail, ok := validateRoleNameValueWithReserved(req.ConfigValue.ValueString(), false); !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck role name", detail)
	}
}

func validateRoleNameValueWithReserved(value string, rejectReserved bool) (string, bool) {
	runes := []rune(value)
	if value != strings.TrimSpace(value) || len(runes) < 3 || len(runes) > 255 {
		return "Role name must be between 3 and 255 characters with no leading or trailing whitespace.", false
	}
	if value != strings.ToLower(value) {
		return "Role name must use the lowercase canonical form because MotherDuck stores role names in lowercase.", false
	}
	if !unicode.IsLetter(runes[0]) {
		return "Role name must start with a letter.", false
	}
	for _, r := range runes[1:] {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return "Role name must contain only letters, digits, hyphens, and underscores.", false
		}
	}
	if rejectReserved {
		switch value {
		case "admin", "builder", "explorer":
			return "Role name must not be one of the reserved MotherDuck role names admin, builder, or explorer.", false
		}
	}
	return "", true
}

func isASCIIDigit(r rune) bool {
	return '0' <= r && r <= '9'
}

type float64RangeValidator struct {
	name string
	min  float64
	max  float64
}

func (v float64RangeValidator) Description(context.Context) string {
	return fmt.Sprintf("must be between %.0f and %.0f", v.min, v.max)
}

func (v float64RangeValidator) MarkdownDescription(context.Context) string {
	return fmt.Sprintf("must be between `%.0f` and `%.0f`", v.min, v.max)
}

func (v float64RangeValidator) ValidateFloat64(ctx context.Context, req validator.Float64Request, resp *validator.Float64Response) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueFloat64()
	if value < v.min || value > v.max {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, fmt.Sprintf("Value must be between %.0f and %.0f.", v.min, v.max))
	}
}

func isBareSQLWord(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for i, r := range value {
		valid := r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || (i > 0 && '0' <= r && r <= '9')
		if !valid {
			return false
		}
	}
	return true
}
