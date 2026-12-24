package datasources

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlfunc"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/tfvalidators"
)

var (
	_ datasource.DataSource                   = &scalarDataSource{}
	_ datasource.DataSourceWithConfigure      = &scalarDataSource{}
	_ datasource.DataSource                   = &rowsDataSource{}
	_ datasource.DataSourceWithConfigure      = &rowsDataSource{}
	_ datasource.DataSourceWithValidateConfig = &rowsDataSource{}
)

type rowsDataSource struct {
	baseDataSource
	spec rowSpec
}

type rowsModel struct {
	Name             types.String `tfsdk:"name"`
	DatabaseName     types.String `tfsdk:"database_name"`
	SecretName       types.String `tfsdk:"secret_name"`
	ShareName        types.String `tfsdk:"share_name"`
	Path             types.String `tfsdk:"path"`
	DiveID           types.String `tfsdk:"dive_id"`
	FlightID         types.String `tfsdk:"flight_id"`
	GuideID          types.String `tfsdk:"guide_id"`
	RoleName         types.String `tfsdk:"role_name"`
	Username         types.String `tfsdk:"username"`
	Topic            types.String `tfsdk:"topic"`
	ReferenceType    types.String `tfsdk:"reference_type"`
	ReferenceURL     types.String `tfsdk:"reference_url"`
	ReferenceSchema  types.String `tfsdk:"reference_schema"`
	ReferenceTable   types.String `tfsdk:"reference_table"`
	ReferenceColumn  types.String `tfsdk:"reference_column"`
	ReferenceView    types.String `tfsdk:"reference_view"`
	ReferenceMacro   types.String `tfsdk:"reference_macro"`
	ReferenceUUID    types.String `tfsdk:"reference_uuid"`
	RunNumber        types.Int64  `tfsdk:"run_number"`
	Version          types.Int64  `tfsdk:"version"`
	Limit            types.Int64  `tfsdk:"limit"`
	Offset           types.Int64  `tfsdk:"offset"`
	Order            types.String `tfsdk:"order"`
	Filter           types.List   `tfsdk:"filter"`
	AfterLineNumber  types.Int64  `tfsdk:"after_line_number"`
	WithMarkers      types.Bool   `tfsdk:"with_markers"`
	IncludeOrgShares types.Bool   `tfsdk:"include_org_shares"`
	OwnerOnly        types.Bool   `tfsdk:"owner_only"`
	IncludeHistory   types.Bool   `tfsdk:"include_history"`
	StartTime        types.String `tfsdk:"start_time"`
	EndTime          types.String `tfsdk:"end_time"`
	RowsJSON         types.String `tfsdk:"rows_json"`
}

func (d *rowsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.spec.name
}

func (d *rowsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"rows_json": schema.StringAttribute{
			Computed:            true,
			Sensitive:           true,
			MarkdownDescription: "Raw MotherDuck catalog rows encoded as JSON. Sensitive because catalog rows can include share URLs and account metadata.",
		},
	}
	for _, attr := range d.spec.attrs {
		attrs[attr] = rowAttribute(attr, d.spec.attrRequired(attr))
		if description, ok := d.spec.attrDescriptions[attr]; ok {
			if text, isString := attrs[attr].(schema.StringAttribute); isString {
				text.MarkdownDescription = description
				attrs[attr] = text
			}
		}
		if d.spec.pagingMax > 0 && (attr == "limit" || attr == "offset") {
			attrs[attr] = cappedPagingAttribute(attr, d.spec.attrRequired(attr), d.spec.pagingMax)
		}
	}
	if len(d.spec.typedRows) > 0 {
		attrs["rows"] = d.spec.typedRowsAttribute()
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: d.spec.description,
		Attributes:          attrs,
	}
}

func (d *rowsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	client := d.sql(ctx, &resp.Diagnostics)
	if client == nil {
		return
	}
	config := d.readConfig(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}
	d.validateModel(config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	query, err := d.spec.build(config)
	if err != nil {
		resp.Diagnostics.AddError("Invalid MotherDuck data source configuration", err.Error())
		return
	}
	if d.spec.requiredFunction != "" && !d.functionAvailable(ctx, client, &resp.Diagnostics) {
		return
	}
	var rowsJSON string
	var ok bool
	if d.spec.name == "role_members" {
		rowsJSON, ok = d.queryRoleMembers(ctx, client, config.RoleName.ValueString(), &resp.Diagnostics)
	} else {
		rowsJSON, ok = d.queryRows(ctx, client, query, config.ReferenceURL, &resp.Diagnostics)
	}
	if !ok {
		return
	}
	rowsJSONValue := types.StringValue(rowsJSON)
	var typedRows types.List
	if len(d.spec.typedRows) > 0 {
		var diags diag.Diagnostics
		typedRows, diags = d.spec.typedRowsValue(rowsJSON)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	d.setState(ctx, &resp.State, config, rowsJSONValue, typedRows, resp)
}

func (d *rowsDataSource) queryRoleMembers(ctx context.Context, client interface {
	QueryRowsJSON(context.Context, string, ...any) (string, error)
}, roleName string, diags *diag.Diagnostics) (string, bool) {
	role := sqlbuild.QuoteIdentifier(roleName)
	usersJSON, ok := d.queryRows(ctx, client, "SHOW USERS OF ROLE "+role, types.StringNull(), diags)
	if !ok {
		return "", false
	}
	rolesJSON, ok := d.queryRows(ctx, client, "SHOW ROLES OF ROLE "+role, types.StringNull(), diags)
	if !ok {
		return "", false
	}
	var (
		users []map[string]any
		roles []map[string]any
	)
	if err := json.Unmarshal([]byte(usersJSON), &users); err != nil {
		diags.AddError("Unable to decode MotherDuck role users", err.Error())
		return "", false
	}
	if err := json.Unmarshal([]byte(rolesJSON), &roles); err != nil {
		diags.AddError("Unable to decode MotherDuck role members", err.Error())
		return "", false
	}
	rows := make([]map[string]any, 0, len(users)+len(roles))
	for _, row := range users {
		rows = append(rows, map[string]any{
			"member_name":        row["username"],
			"member_type":        "user",
			"email":              row["email"],
			"is_service_account": row["is_service_account"],
			"granted_at":         row["granted_at"],
		})
	}
	for _, row := range roles {
		rows = append(rows, map[string]any{
			"member_name":        row["role_name"],
			"member_type":        "role",
			"email":              nil,
			"is_service_account": nil,
			"granted_at":         row["granted_at"],
		})
	}
	encoded, err := json.Marshal(sortRoleMemberRows(rows))
	if err != nil {
		diags.AddError("Unable to encode MotherDuck role members", err.Error())
		return "", false
	}
	return string(encoded), true
}

func (d *rowsDataSource) queryRows(ctx context.Context, client interface {
	QueryRowsJSON(context.Context, string, ...any) (string, error)
}, query string, shareURL types.String, diags *diag.Diagnostics) (string, bool) {
	var rowsJSON string
	err := retry.SQL(ctx, func() error {
		var readErr error
		rowsJSON, readErr = client.QueryRowsJSON(ctx, query)
		return readErr
	})
	if err != nil {
		// Queries and MotherDuck errors can carry share URLs from filters
		// such as the Guide reference_url, so diagnostics redact them. The
		// configured URL is redacted exactly, whatever its format.
		message := redactShareURL(err.Error(), shareURL)
		if summary, ok := d.spec.permissionError(message); ok {
			diags.AddError(summary, d.spec.permissionHint+" MotherDuck reported: "+message)
			return "", false
		}
		if mdsql.IsUnsupportedCommand(err) {
			diags.AddError(
				"MotherDuck SQL command unavailable",
				fmt.Sprintf("%s is not supported by the current MotherDuck SQL session. Confirm the account, region, and client support this feature before using the motherduck_%s data source. MotherDuck reported: %s", redactShareURL(query, shareURL), d.spec.name, message),
			)
			return "", false
		}
		diags.AddError(fmt.Sprintf("Unable to read motherduck_%s", d.spec.name), message)
		return "", false
	}
	if d.spec.postProcess == nil {
		return rowsJSON, true
	}
	// Decode numbers as json.Number so post-processing re-encodes each value
	// verbatim instead of rounding integers above 2^53 through float64.
	decoder := json.NewDecoder(strings.NewReader(rowsJSON))
	decoder.UseNumber()
	var rows []map[string]any
	if err := decoder.Decode(&rows); err != nil {
		diags.AddError(fmt.Sprintf("Unable to decode motherduck_%s rows", d.spec.name), err.Error())
		return "", false
	}
	data, err := json.Marshal(d.spec.postProcess(rows))
	if err != nil {
		diags.AddError(fmt.Sprintf("Unable to encode motherduck_%s rows", d.spec.name), err.Error())
		return "", false
	}
	return string(data), true
}

func sortRowsBy(field string) func([]map[string]any) []map[string]any {
	return sortRowsByKeys(rowSortKey{field: field})
}

// rowSortKey names one column used to order data source rows. Listings whose
// column set is not fixed name several candidate columns. Missing columns are
// skipped, and rows that still tie are ordered by their canonical JSON, so the
// result never depends on the order the server happened to return.
type rowSortKey struct {
	field      string
	descending bool
}

func sortRowsByKeys(keys ...rowSortKey) func([]map[string]any) []map[string]any {
	return func(rows []map[string]any) []map[string]any {
		canonical := make([]string, len(rows))
		canonicalKnown := make([]bool, len(rows))
		canonicalJSON := func(index int) string {
			if !canonicalKnown[index] {
				data, _ := json.Marshal(rows[index])
				canonical[index] = string(data)
				canonicalKnown[index] = true
			}
			return canonical[index]
		}
		order := make([]int, len(rows))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(i, j int) bool {
			left, right := rows[order[i]], rows[order[j]]
			for _, sortKey := range keys {
				leftValue, leftOK := left[sortKey.field]
				rightValue, rightOK := right[sortKey.field]
				if !leftOK && !rightOK {
					continue
				}
				if cmp := compareRowValues(leftValue, rightValue); cmp != 0 {
					if sortKey.descending {
						return cmp > 0
					}
					return cmp < 0
				}
			}
			return canonicalJSON(order[i]) < canonicalJSON(order[j])
		})
		sorted := make([]map[string]any, len(rows))
		for i, index := range order {
			sorted[i] = rows[index]
		}
		return sorted
	}
}

// compareRowValues orders nulls first, then numbers numerically, then strings,
// and falls back to the JSON encoding for any other value.
func compareRowValues(left, right any) int {
	if left == nil || right == nil {
		switch {
		case left == nil && right == nil:
			return 0
		case left == nil:
			return -1
		default:
			return 1
		}
	}
	// Run and version numbers are normally integers. Avoid constructing two
	// arbitrary-precision floats for every comparison in a large page.
	if l, ok := left.(json.Number); ok {
		if r, ok := right.(json.Number); ok {
			li, lerr := l.Int64()
			ri, rerr := r.Int64()
			if lerr == nil && rerr == nil {
				return cmp.Compare(li, ri)
			}
		}
	}
	if leftNumber, ok := rowNumber(left); ok {
		if rightNumber, ok := rowNumber(right); ok {
			return leftNumber.Cmp(rightNumber)
		}
	}
	leftText, leftIsText := left.(string)
	rightText, rightIsText := right.(string)
	if leftIsText && rightIsText {
		return strings.Compare(leftText, rightText)
	}
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return strings.Compare(string(leftJSON), string(rightJSON))
}

func rowNumber(value any) (*big.Float, bool) {
	var text string
	switch number := value.(type) {
	case json.Number:
		text = number.String()
	case float64:
		return big.NewFloat(number), true
	default:
		return nil, false
	}
	parsed, ok := new(big.Float).SetPrec(256).SetString(text)
	return parsed, ok
}

func sortRoleMemberRows(rows []map[string]any) []map[string]any {
	sort.SliceStable(rows, func(i, j int) bool {
		leftType, _ := rows[i]["member_type"].(string)
		rightType, _ := rows[j]["member_type"].(string)
		if leftType != rightType {
			return leftType < rightType
		}
		leftName, _ := rows[i]["member_name"].(string)
		rightName, _ := rows[j]["member_name"].(string)
		return leftName < rightName
	})
	return rows
}

func (d *rowsDataSource) functionAvailable(ctx context.Context, client sqlfunc.Exister, diags *diag.Diagnostics) bool {
	available, err := sqlfunc.Exists(ctx, client, d.spec.requiredFunction)
	if err != nil {
		diags.AddError("Unable to inspect MotherDuck SQL functions", err.Error())
		return false
	}
	if !available {
		diags.AddError(
			"MotherDuck SQL function unavailable",
			fmt.Sprintf("%s is not exposed by the current MotherDuck SQL session. Confirm the account, region, and client support this feature before using the motherduck_%s data source.", d.spec.requiredFunction, d.spec.name),
		)
		return false
	}
	return true
}

func (s rowSpec) attrRequired(name string) bool {
	for _, required := range s.requiredAttrs {
		if required == name {
			return true
		}
	}
	return false
}

func rowAttribute(name string, required bool) schema.Attribute {
	switch name {
	case "limit":
		return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Min("MotherDuck data source limit", 0)}, "Maximum number of rows to return. Rows are sorted before paging, so pages are stable.")
	case "offset":
		return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Min("MotherDuck data source offset", 0)}, "Number of sorted rows to skip before returning results.")
	case "run_number":
		return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Min("MotherDuck data source run number", 1)}, "MotherDuck Flight run number.")
	case "version":
		return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Range("MotherDuck data source version", 1, maxInteger)}, "Version number to read. Must be between 1 and 2147483647. Reads the current version when unset.")
	case "order":
		return rowStringAttribute(required, flightLogOrderValidators(), "Which end of the Flight run log `limit` counts from. `asc`, the default, reads from the first line. `desc` reads the most recent lines. Lines are always returned in ascending line order. Applies only when `limit` is set.")
	case "filter":
		return schema.ListAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Return only lines that contain at least one of these strings, reading the log from the start. Matching is case-sensitive. Must not be empty or contain empty strings. Conflicts with `offset` and `order = \"desc\"`."}
	case "after_line_number":
		return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Min("MotherDuck Flight log line number", 0)}, "Return only lines after this `line_number`, reading forward. Conflicts with `offset` and `order = \"desc\"`.")
	case "with_markers":
		return schema.BoolAttribute{Optional: true, MarkdownDescription: "Keep the empty marker rows that end a read with `filter` or `after_line_number`. A final marker that repeats the previous row's `line_number` means the read stopped early. Read again with `after_line_number` set to that number. Defaults to false."}
	case "dive_id":
		return rowStringAttribute(required, uuidValidators(), "Dive ID. Must be a UUID with no leading or trailing whitespace.")
	case "flight_id":
		return rowStringAttribute(required, uuidValidators(), "Flight ID. Must be a UUID with no leading or trailing whitespace.")
	case "guide_id":
		return rowStringAttribute(required, uuidValidators(), "Guide ID. Must be a UUID with no leading or trailing whitespace.")
	case "role_name":
		return rowStringAttribute(required, nil, "MotherDuck role name.")
	case "username":
		return rowStringAttribute(required, nil, "MotherDuck user or service-account principal.")
	case "topic":
		return rowStringAttribute(required, nil, "Optional slash-separated Guide topic subtree filter.")
	case "reference_type":
		return rowStringAttribute(required, nil, "Optional Guide reference filter type: catalog, dive, flight, or guide.")
	case "reference_url":
		// A share URL can grant access, so the filter is sensitive like the
		// reference URLs motherduck_guide reports.
		return schema.StringAttribute{Required: required, Optional: !required, Sensitive: true, MarkdownDescription: "MotherDuck database or share URL for a catalog Guide reference filter. Sensitive because unrestricted share URLs can grant access."}
	case "reference_schema":
		return rowStringAttribute(required, nil, "Optional schema narrowing for a catalog Guide reference filter.")
	case "reference_table":
		return rowStringAttribute(required, nil, "Optional table narrowing for a catalog Guide reference filter.")
	case "reference_column":
		return rowStringAttribute(required, nil, "Optional column narrowing for a catalog Guide reference filter.")
	case "reference_view":
		return rowStringAttribute(required, nil, "Optional view narrowing for a catalog Guide reference filter.")
	case "reference_macro":
		return rowStringAttribute(required, nil, "Optional macro narrowing for a catalog Guide reference filter.")
	case "reference_uuid":
		return rowStringAttribute(required, uuidValidators(), "Dive, Flight, or Guide UUID for a Guide reference filter.")
	case "include_org_shares":
		if required {
			return schema.BoolAttribute{Required: true, MarkdownDescription: "Whether to include organization-shared Dives when the MotherDuck function supports it."}
		}
		return schema.BoolAttribute{Optional: true, MarkdownDescription: "Whether to include organization-shared Dives when the MotherDuck function supports it."}
	case "owner_only":
		if required {
			return schema.BoolAttribute{Required: true, MarkdownDescription: "Whether to restrict Flight listings to Flights owned by the current user."}
		}
		return schema.BoolAttribute{Optional: true, MarkdownDescription: "Whether to restrict Flight listings to Flights owned by the current user. Ignored for callers who can only view their own Flights."}
	case "include_history":
		if required {
			return schema.BoolAttribute{Required: true, MarkdownDescription: "Whether to read every recorded storage computation instead of only the latest one."}
		}
		return schema.BoolAttribute{Optional: true, MarkdownDescription: "Whether to read every recorded storage computation from `STORAGE_INFO_HISTORY` instead of only the latest one. Defaults to false."}
	case "start_time":
		return rowStringAttribute(required, rfc3339Validators(), "Optional RFC 3339 timestamp, for example `2026-11-01T00:00:00Z`. Returns only usage windows that start at or after it.")
	case "end_time":
		return rowStringAttribute(required, rfc3339Validators(), "Optional RFC 3339 timestamp, for example `2026-11-02T00:00:00Z`. Returns only usage windows that end at or before it. Must be later than `start_time` when both are set.")
	case "name":
		return rowStringAttribute(required, nil, "Optional exact object name filter.")
	case "database_name":
		return rowStringAttribute(required, nil, "MotherDuck database name filter.")
	case "secret_name":
		return rowStringAttribute(required, nil, "MotherDuck secret name.")
	case "share_name":
		return rowStringAttribute(required, []validator.String{tfvalidators.StringLength("MotherDuck share name", 1, 0)}, "MotherDuck share name. Must not be blank.")
	case "path":
		return rowStringAttribute(required, nil, "Object-storage path to list through MotherDuck SQL.")
	default:
		return rowStringAttribute(required, nil, "MotherDuck data source argument.")
	}
}

const (
	// maxInteger is the largest DuckDB INTEGER value.
	maxInteger = 2147483647
	// maxUInteger is the largest DuckDB UINTEGER value.
	maxUInteger = 4294967295
)

// cappedPagingAttribute is limit or offset for a function that reads them as
// a type with the given maximum.
func cappedPagingAttribute(name string, required bool, maximum int64) schema.Attribute {
	if name == "limit" {
		return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Range("MotherDuck data source limit", 0, maximum)}, fmt.Sprintf("Maximum number of rows to return. Must be between 0 and %d. A limit of 0 returns no rows.", maximum))
	}
	return rowInt64Attribute(required, []validator.Int64{tfvalidators.Int64Range("MotherDuck data source offset", 0, maximum)}, fmt.Sprintf("Number of rows to skip. Must be between 0 and %d.", maximum))
}

func rowInt64Attribute(required bool, validators []validator.Int64, description string) schema.Attribute {
	if required {
		return schema.Int64Attribute{Required: true, Validators: validators, MarkdownDescription: description}
	}
	return schema.Int64Attribute{Optional: true, Validators: validators, MarkdownDescription: description}
}

func rowStringAttribute(required bool, validators []validator.String, description string) schema.Attribute {
	if required {
		return schema.StringAttribute{Required: true, Validators: validators, MarkdownDescription: description}
	}
	return schema.StringAttribute{Optional: true, Validators: validators, MarkdownDescription: description}
}

// attribute returns a typed field address usable for both configuration reads
// and state writes. Keeping this mapping in one place prevents them drifting.
func (m *rowsModel) attribute(name string) attr.Value {
	switch name {
	case "name":
		return &m.Name
	case "database_name":
		return &m.DatabaseName
	case "secret_name":
		return &m.SecretName
	case "share_name":
		return &m.ShareName
	case "path":
		return &m.Path
	case "dive_id":
		return &m.DiveID
	case "flight_id":
		return &m.FlightID
	case "guide_id":
		return &m.GuideID
	case "role_name":
		return &m.RoleName
	case "username":
		return &m.Username
	case "topic":
		return &m.Topic
	case "reference_type":
		return &m.ReferenceType
	case "reference_url":
		return &m.ReferenceURL
	case "reference_schema":
		return &m.ReferenceSchema
	case "reference_table":
		return &m.ReferenceTable
	case "reference_column":
		return &m.ReferenceColumn
	case "reference_view":
		return &m.ReferenceView
	case "reference_macro":
		return &m.ReferenceMacro
	case "reference_uuid":
		return &m.ReferenceUUID
	case "run_number":
		return &m.RunNumber
	case "version":
		return &m.Version
	case "limit":
		return &m.Limit
	case "offset":
		return &m.Offset
	case "order":
		return &m.Order
	case "filter":
		return &m.Filter
	case "after_line_number":
		return &m.AfterLineNumber
	case "with_markers":
		return &m.WithMarkers
	case "include_org_shares":
		return &m.IncludeOrgShares
	case "owner_only":
		return &m.OwnerOnly
	case "include_history":
		return &m.IncludeHistory
	case "start_time":
		return &m.StartTime
	case "end_time":
		return &m.EndTime
	default:
		return nil
	}
}

func (d *rowsDataSource) readConfig(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) rowsModel {
	return d.configModel(ctx, req.Config, &resp.Diagnostics)
}

func (d *rowsDataSource) configModel(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) rowsModel {
	var model rowsModel
	for _, name := range d.spec.attrs {
		if target := model.attribute(name); target != nil {
			diags.Append(config.GetAttribute(ctx, path.Root(name), target)...)
		}
	}
	return model
}

// ValidateConfig runs the spec checks that span several attributes, so an
// invalid configuration fails at plan time before any MotherDuck call.
func (d *rowsDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	if d.spec.validate == nil {
		return
	}
	model := d.configModel(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	d.validateModel(model, &resp.Diagnostics)
}

func (d *rowsDataSource) validateModel(model rowsModel, diags *diag.Diagnostics) {
	if d.spec.validate == nil {
		return
	}
	if err := d.spec.validate(model); err != nil {
		diags.AddAttributeError(path.Root(err.attribute), err.summary, err.Error())
	}
}

func (d *rowsDataSource) setState(ctx context.Context, state interface {
	SetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, config rowsModel, rowsJSON types.String, typedRows types.List, resp *datasource.ReadResponse) {
	for _, name := range d.spec.attrs {
		if value := config.attribute(name); value != nil {
			resp.Diagnostics.Append(state.SetAttribute(ctx, path.Root(name), value)...)
		}
	}
	resp.Diagnostics.Append(state.SetAttribute(ctx, path.Root("rows_json"), rowsJSON)...)
	if len(d.spec.typedRows) > 0 {
		resp.Diagnostics.Append(state.SetAttribute(ctx, path.Root("rows"), typedRows)...)
	}
}

func rfc3339Validators() []validator.String {
	return []validator.String{rfc3339Validator{}}
}

// rfc3339Validator accepts timestamps with an explicit offset, so a window
// does not depend on the time zone of the MotherDuck session.
type rfc3339Validator struct{}

func (rfc3339Validator) Description(context.Context) string {
	return "must be an RFC 3339 timestamp with a time zone offset"
}

func (v rfc3339Validator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (rfc3339Validator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := time.Parse(time.RFC3339, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck timestamp",
			fmt.Sprintf("Value %q must be an RFC 3339 timestamp with a time zone offset, for example 2026-11-01T00:00:00Z.", req.ConfigValue.ValueString()))
	}
}
