package provider

import (
	"context"
	"os"
	"strings"
	"time"
	"unicode"

	mdrest "github.com/motherduckdb/terraform-provider-motherduck/internal/client/rest"
	mdsql "github.com/motherduckdb/terraform-provider-motherduck/internal/client/sql"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/datasources"
	ephemeralresources "github.com/motherduckdb/terraform-provider-motherduck/internal/ephemeral"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/providerctx"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/resources"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/tfvalidators"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type motherduckProvider struct {
	version string
	newSQL  providerctx.SQLClientFactory
}

type providerModel struct {
	Token           types.String `tfsdk:"token"`
	AdminToken      types.String `tfsdk:"admin_token"`
	APIBaseURL      types.String `tfsdk:"api_base_url"`
	Database        types.String `tfsdk:"database"`
	AttachMode      types.String `tfsdk:"attach_mode"`
	CustomUserAgent types.String `tfsdk:"custom_user_agent"`
	RequestTimeout  types.Int64  `tfsdk:"request_timeout_seconds"`
}

const maxDurationSeconds = int64((1<<63 - 1) / int64(time.Second))

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &motherduckProvider{version: version}
	}
}

func (p *motherduckProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "motherduck"
	resp.Version = p.version
}

func (p *motherduckProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Provider for MotherDuck REST administration and SQL-managed resources.",
		Attributes: map[string]schema.Attribute{
			"token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "MotherDuck token for SQL/data-plane operations. Defaults to `MOTHERDUCK_TOKEN` when unset or empty.",
			},
			"admin_token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "MotherDuck organization admin token for REST/control-plane operations. Defaults to `MOTHERDUCK_ADMIN_TOKEN` when unset or empty.",
			},
			"api_base_url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "MotherDuck REST API base URL. Must be an absolute HTTPS URL with a host, or HTTP for a loopback host, without credentials, a query string, or a fragment. Can also be set with the `MOTHERDUCK_API_BASE_URL` environment variable, which applies when this argument is unset or empty. Defaults to `https://api.motherduck.com`.",
				Validators:          []validator.String{apiBaseURLValidator{}},
			},
			"database": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional MotherDuck database to attach during provider SQL initialization.",
			},
			"attach_mode": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional MotherDuck attach mode. Supported values are `workspace` and `single`. Use `single` with `database` to attach that existing database without attaching other workspace databases. DuckDB/MotherDuck system catalogs such as `memory` and `md_information_schema` can still be present. When omitted, the provider uses `single` if `database` is set and `workspace` otherwise.",
				Validators:          []validator.String{attachModeValidator{}},
			},
			"custom_user_agent": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional custom user agent suffix sent on both the DuckDB/MotherDuck SQL connection and MotherDuck REST API requests. Must not contain control characters such as newlines.",
				Validators:          []validator.String{userAgentValidator{}},
			},
			"request_timeout_seconds": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Optional timeout, in seconds, for MotherDuck REST API requests. Defaults to 30 seconds.",
				Validators:          []validator.Int64{tfvalidators.Int64Range("MotherDuck REST request timeout", 1, maxDurationSeconds)},
			},
		},
	}
}

func (p *motherduckProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// An empty argument falls back to the environment, so a module variable
	// that defaults to "" does not hide a token injected through the
	// environment.
	token := stringValueOrEnv(cfg.Token, "MOTHERDUCK_TOKEN")
	adminToken := stringValueOrEnv(cfg.AdminToken, "MOTHERDUCK_ADMIN_TOKEN")
	apiBaseURL := stringValueOrEnv(cfg.APIBaseURL, "MOTHERDUCK_API_BASE_URL")
	apiBaseURLSource := "`api_base_url`"
	if blankString(cfg.APIBaseURL) {
		apiBaseURLSource = "`MOTHERDUCK_API_BASE_URL`"
	}
	if strings.TrimSpace(apiBaseURL) == "" {
		apiBaseURL = mdrest.DefaultBaseURL
	}
	database := strings.TrimSpace(stringValue(cfg.Database, ""))
	attachMode := strings.TrimSpace(stringValue(cfg.AttachMode, ""))
	customUserAgent := userAgent(p.version, stringValue(cfg.CustomUserAgent, ""))
	requestTimeout := int64Value(cfg.RequestTimeout, 30)

	// Every argument must be known when the provider is configured. Falling
	// back to an environment variable or default for an unknown value would
	// silently send requests, and the admin token, to a different target.
	unknowns := []struct {
		attribute string
		unknown   bool
		summary   string
		detail    string
	}{
		{"token", cfg.Token.IsUnknown(), "Unknown MotherDuck token", "The provider cannot configure SQL resources with an unknown token."},
		{"admin_token", cfg.AdminToken.IsUnknown(), "Unknown MotherDuck admin token", "The provider cannot configure REST resources with an unknown admin token."},
		{"api_base_url", cfg.APIBaseURL.IsUnknown(), "Unknown MotherDuck API base URL", "The provider cannot configure REST requests with an unknown `api_base_url`. Use a value that is known at plan time."},
		{"database", cfg.Database.IsUnknown(), "Unknown MotherDuck database", "The provider cannot configure SQL resources with an unknown `database`. Use a value that is known at plan time."},
		{"attach_mode", cfg.AttachMode.IsUnknown(), "Unknown MotherDuck attach mode", "The provider cannot configure SQL resources with an unknown `attach_mode`. Use a value that is known at plan time."},
		{"custom_user_agent", cfg.CustomUserAgent.IsUnknown(), "Unknown MotherDuck custom user agent", "The provider cannot configure SQL and REST requests with an unknown `custom_user_agent`. Use a value that is known at plan time."},
		{"request_timeout_seconds", cfg.RequestTimeout.IsUnknown(), "Unknown MotherDuck REST request timeout", "The provider cannot configure REST requests with an unknown timeout."},
	}
	for _, item := range unknowns {
		if item.unknown {
			resp.Diagnostics.AddAttributeError(path.Root(item.attribute), item.summary, item.detail)
		}
	}
	if attachMode == "single" && strings.TrimSpace(database) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("database"), "MotherDuck database required", "`attach_mode = \"single\"` requires `database` so the provider can attach the intended MotherDuck database.")
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if err := mdrest.ValidateBaseURL(apiBaseURL); err != nil {
		resp.Diagnostics.AddError("Invalid MotherDuck API base URL", apiBaseURLSource+" "+err.Error()+".")
		return
	}

	restClient, err := mdrest.New(apiBaseURL, adminToken, mdrest.WithUserAgent(customUserAgent), mdrest.WithTimeout(time.Duration(requestTimeout)*time.Second))
	if err != nil {
		resp.Diagnostics.AddError("Invalid MotherDuck API base URL", err.Error())
		return
	}

	providerData := &providerctx.Context{
		REST:         restClient,
		NewSQLClient: p.newSQL,
		SQLConfig: mdsql.Config{
			Token:           token,
			Database:        database,
			AttachMode:      attachMode,
			CustomUserAgent: customUserAgent,
		},
	}
	resp.DataSourceData = providerData
	resp.ResourceData = providerData
	resp.EphemeralResourceData = providerData
}

func (p *motherduckProvider) Resources(ctx context.Context) []func() resource.Resource {
	return resources.All()
}

func (p *motherduckProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return datasources.All()
}

func (p *motherduckProvider) EphemeralResources(ctx context.Context) []func() ephemeral.EphemeralResource {
	return ephemeralresources.All()
}

// userAgent builds the provider identifier sent on SQL and REST traffic. The
// configured custom_user_agent is a suffix appended after the provider
// name/version so MotherDuck can always attribute requests to the provider.
func userAgent(version, custom string) string {
	base := "terraform-provider-motherduck/" + version
	custom = strings.TrimSpace(custom)
	if custom == "" {
		return base
	}
	return base + " " + custom
}

func stringValue(value types.String, fallback string) string {
	if value.IsNull() || value.IsUnknown() {
		return fallback
	}
	return value.ValueString()
}

// stringValueOrEnv returns the configured value, or the named environment
// variable when the argument is unset or blank.
func stringValueOrEnv(value types.String, env string) string {
	if blankString(value) {
		return os.Getenv(env)
	}
	return value.ValueString()
}

func blankString(value types.String) bool {
	return value.IsNull() || value.IsUnknown() || strings.TrimSpace(value.ValueString()) == ""
}

func int64Value(value types.Int64, fallback int64) int64 {
	if value.IsNull() || value.IsUnknown() {
		return fallback
	}
	return value.ValueInt64()
}

type apiBaseURLValidator struct{}

func (apiBaseURLValidator) Description(context.Context) string {
	return "must be an absolute HTTPS URL with a host, or an HTTP URL for a loopback host"
}

func (apiBaseURLValidator) MarkdownDescription(context.Context) string {
	return "must be an absolute HTTPS URL with a host, or an HTTP URL for a loopback host"
}

type userAgentValidator struct{}

func (userAgentValidator) Description(context.Context) string {
	return "must not contain control characters"
}

func (v userAgentValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString rejects control characters, which net/http refuses in a
// header value. Without this check every REST request fails with an error that
// does not name the provider argument.
func (userAgentValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if strings.IndexFunc(strings.TrimSpace(req.ConfigValue.ValueString()), unicode.IsControl) >= 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid MotherDuck custom user agent",
			"`custom_user_agent` must not contain control characters such as newlines or tabs between its words.",
		)
	}
}

type attachModeValidator struct{}

func (attachModeValidator) Description(context.Context) string {
	return "must be workspace or single when set"
}

func (attachModeValidator) MarkdownDescription(context.Context) string {
	return "must be `workspace` or `single` when set"
}

func (attachModeValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	raw := req.ConfigValue.ValueString()
	value := strings.TrimSpace(raw)
	if value == "" {
		return
	}
	if raw != value {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid MotherDuck attach mode",
			"`attach_mode` must not include leading or trailing whitespace.",
		)
		return
	}
	switch value {
	case "workspace", "single":
	default:
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid MotherDuck attach mode",
			"`attach_mode` only supports `workspace` or `single`. Omit `attach_mode` to use `single` when `database` is set and `workspace` otherwise.",
		)
	}
}

func (apiBaseURLValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	raw := req.ConfigValue.ValueString()
	value := strings.TrimSpace(raw)
	if value == "" {
		return
	}
	if raw != value {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid MotherDuck API base URL",
			"`api_base_url` must not include leading or trailing whitespace.",
		)
		return
	}
	if err := mdrest.ValidateBaseURL(value); err != nil {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid MotherDuck API base URL",
			"`api_base_url` "+err.Error()+".",
		)
	}
}
