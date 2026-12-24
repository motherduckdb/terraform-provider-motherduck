package datasources

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

// flightLogsQuery reads a window of Flight run logs. MotherDuck applies limit,
// offset, and order on the server, so a large log never crosses the wire in
// full. Without a limit MotherDuck returns only the most recent lines, and
// it rejects a zero limit and an offset without a limit, so those cases are
// translated here instead of failing the read.
func flightLogsQuery(m rowsModel) (string, error) {
	if m.FlightID.IsNull() || m.RunNumber.IsNull() {
		return "", fmt.Errorf("flight_id and run_number are required")
	}
	args := map[string]string{
		"flight_id":  sqlbuild.StringLiteral(m.FlightID.ValueString()) + "::UUID",
		"run_number": fmt.Sprintf("%d", m.RunNumber.ValueInt64()),
	}
	if !m.Order.IsNull() && !m.Order.IsUnknown() {
		args[`"order"`] = sqlbuild.StringLiteral(m.Order.ValueString())
	}
	if !m.Filter.IsNull() && !m.Filter.IsUnknown() {
		filter, err := flightLogFilter(m)
		if err != nil {
			return "", err
		}
		args[`"filter"`] = sqlbuild.ListLiteral(filter)
	}
	if !m.AfterLineNumber.IsNull() && !m.AfterLineNumber.IsUnknown() {
		args["after_line_number"] = fmt.Sprintf("%d", m.AfterLineNumber.ValueInt64())
	}
	if m.WithMarkers.ValueBool() {
		args["with_markers"] = "true"
	}
	limited := !m.Limit.IsNull() && !m.Limit.IsUnknown()
	offset := !m.Offset.IsNull() && !m.Offset.IsUnknown()
	suffix := ""
	switch {
	case limited && m.Limit.ValueInt64() == 0:
		args[`"limit"`] = "1"
		suffix = " LIMIT 0"
	case limited:
		args[`"limit"`] = fmt.Sprintf("%d", m.Limit.ValueInt64())
		if offset {
			args[`"offset"`] = fmt.Sprintf("%d", m.Offset.ValueInt64())
		}
	case offset:
		suffix = fmt.Sprintf(" ORDER BY line_number OFFSET %d", m.Offset.ValueInt64())
	}
	return "SELECT * FROM MD_GET_FLIGHT_LOGS" + sqlbuild.NamedArgs(args) + suffix, nil
}

func flightLogFilter(m rowsModel) ([]string, error) {
	filter := make([]string, 0, len(m.Filter.Elements()))
	for _, element := range m.Filter.Elements() {
		text, ok := element.(types.String)
		if !ok || text.IsUnknown() {
			continue
		}
		if text.ValueString() == "" {
			return nil, fmt.Errorf("filter must not contain null or empty strings")
		}
		filter = append(filter, text.ValueString())
	}
	if len(m.Filter.Elements()) == 0 {
		return nil, fmt.Errorf("filter must contain at least one string. Omit it to read every line")
	}
	return filter, nil
}

// validateFlightLogScan checks what MotherDuck rejects for a forward read.
func validateFlightLogScan(m rowsModel) *attributeConfigError {
	const summary = "Invalid MotherDuck Flight log filter"
	filtered := !m.Filter.IsNull() && !m.Filter.IsUnknown()
	if filtered {
		if _, err := flightLogFilter(m); err != nil {
			return &attributeConfigError{attribute: "filter", summary: summary, detail: err.Error()}
		}
	}
	if !filtered && (m.AfterLineNumber.IsNull() || m.AfterLineNumber.IsUnknown()) {
		return nil
	}
	if m.Order.ValueString() == "desc" {
		return &attributeConfigError{attribute: "order", summary: summary, detail: "filter and after_line_number read forward, so they cannot be combined with order = \"desc\"."}
	}
	if !m.Offset.IsNull() && !m.Offset.IsUnknown() {
		return &attributeConfigError{attribute: "offset", summary: summary, detail: "filter and after_line_number cannot be combined with offset. Use after_line_number to continue a read."}
	}
	return nil
}

func flightLogOrderValidators() []validator.String {
	return []validator.String{flightLogOrderValidator{}}
}

type flightLogOrderValidator struct{}

func (flightLogOrderValidator) Description(context.Context) string {
	return "must be one of: asc, desc"
}

func (flightLogOrderValidator) MarkdownDescription(context.Context) string {
	return "must be one of: `asc`, `desc`"
}

func (flightLogOrderValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	switch req.ConfigValue.ValueString() {
	case "asc", "desc":
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid MotherDuck Flight log order", "Value must be `asc` or `desc`.")
}
