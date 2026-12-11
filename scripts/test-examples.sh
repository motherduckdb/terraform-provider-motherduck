#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/lib/terraform-test.sh
source "${ROOT_DIR}/scripts/lib/terraform-test.sh"
isolate_offline_test_environment

PROVIDER_VERSION="${PROVIDER_VERSION:-0.4.0}"
RUN_ID="${RUN_ID:-$(date +%Y%m%d%H%M%S)_$$}"
TERRAFORM_BIN="${TERRAFORM_BIN:-terraform}"

terraform_cli_version() {
  "${TERRAFORM_BIN}" version -json | jq -er '.terraform_version'
}

terraform_supports_ephemeral_examples() {
  local version="$1"
  local major
  local minor

  if [[ -z "${version}" ]]; then
    return 1
  fi

  IFS=. read -r major minor _ <<<"${version}"
  if [[ "${major}" =~ ^[0-9]+$ && "${minor}" =~ ^[0-9]+$ ]] && ((major > 1 || (major == 1 && minor >= 10))); then
    return 0
  fi
  return 1
}

# Write-only arguments need Terraform 1.11 or OpenTofu 1.11.
terraform_supports_write_only_examples() {
  local version="$1"
  local major
  local minor

  IFS=. read -r major minor _ <<<"${version}"
  [[ "${major}" =~ ^[0-9]+$ && "${minor}" =~ ^[0-9]+$ ]] && ((major > 1 || (major == 1 && minor >= 11)))
}

TERRAFORM_CLI_VERSION="$(terraform_cli_version)"
if terraform_supports_ephemeral_examples "${TERRAFORM_CLI_VERSION}"; then
  EPHEMERAL_EXAMPLES_SUPPORTED=1
else
  EPHEMERAL_EXAMPLES_SUPPORTED=0
fi

result_dir="${ROOT_DIR}/test-results/examples-${RUN_ID}"
if [[ -e "${result_dir}" ]]; then
  echo "Refusing to reuse existing test directory: ${result_dir}" >&2
  exit 1
fi
mkdir -p "${result_dir}"

mirror_dir="${result_dir}/provider-mirror"
prepare_provider_mirror

cli_config="${result_dir}/terraformrc"
write_provider_cli_config "${cli_config}"

write_plan_vars() {
  local relative_dir="$1"
  local work_dir="$2"

  case "${relative_dir}" in
    examples/access-control)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
teams = {
  analysts = {
    members = ["svc_analytics_reader", "svc_analytics_reader"]
    shares  = ["analytics_share", "analytics_share"]
  }
}
HCL
      ;;
    examples/blueprints/hypertenancy)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
database_prefix = "tenant_example"
reader_prefix   = "svc_reader_example"
share_prefix    = "share_example"

tenants = {
  acme = {
    display_name            = "Acme"
    slug                    = "Acme.Primary"
    snapshot_retention_days = 7
  }
  "north-america" = {
    display_name            = "North America"
    snapshot_retention_days = 14
  }
}
HCL
      ;;
    examples/blueprints/writer-bootstrap)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
writer_username = "svc_writer_example"
HCL
      ;;
    examples/blueprints/read-hypertenancy)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
database_prefix = "tenant_example"
reader_prefix   = "svc_reader_example"
share_prefix    = "share_example"

tenants = {
  acme = {
    display_name            = "Acme"
    slug                    = "Acme.Primary"
    snapshot_retention_days = 7
  }
  "north-america" = {
    display_name            = "North America"
    snapshot_retention_days = 14
  }
}
HCL
      ;;
    examples/resources/motherduck_secret | examples/resources/motherduck_secret/write_only)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
aws_access_key_id     = "dummy-access-key"
aws_secret_access_key = "dummy-secret-key"
HCL
      ;;
    examples/data-lake)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
data_path             = "s3://example-lake-bucket/lake/"
bucket_region         = "us-east-1"
aws_access_key_id     = "dummy-access-key"
aws_secret_access_key = "dummy-secret-key"
HCL
      ;;
    examples/resources/motherduck_secret/flights)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
partner_api_key = "dummy-partner-key"
HCL
      ;;
    examples/resources/motherduck_secret/azure)
      cat > "${work_dir}/terraform.tfvars" <<'HCL'
azure_storage_connection_string = "DefaultEndpointsProtocol=https;AccountName=example;AccountKey=dummy;EndpointSuffix=core.windows.net"
HCL
      ;;
  esac
}

assert_invalid_example_vars() {
  local relative_dir="$1"
  local work_dir="$2"
  local invalid_vars="${work_dir}/invalid-example.tfvars"

  case "${relative_dir}" in
    examples/blueprints/hypertenancy)
      cat > "${invalid_vars}" <<'HCL'
database_prefix = "bad.prefix"
reader_prefix = "1bad"
reader_token_ttl_seconds = 299
tenants = {}
HCL
      ;;
    examples/blueprints/read-hypertenancy)
      cat > "${invalid_vars}" <<'HCL'
database_prefix = "bad.prefix"
reader_token_ttl_seconds = 299
tenants = {}
HCL
      ;;
    examples/blueprints/writer-bootstrap)
      cat > "${invalid_vars}" <<'HCL'
writer_username = "1-bad-writer"
writer_token_ttl_seconds = 299
HCL
      ;;
    examples/access-control)
      cat > "${invalid_vars}" <<'HCL'
teams = {
  "BadTeam" = {}
}
HCL
      ;;
    *)
      return 0
      ;;
  esac

  set +e
  invalid_output="$(
    MOTHERDUCK_TOKEN="dummy-sql-token" \
      MOTHERDUCK_ADMIN_TOKEN="dummy-admin-token" \
      TF_CLI_CONFIG_FILE="${cli_config}" \
      "${TERRAFORM_BIN}" -chdir="${work_dir}" plan -refresh=false -input=false -no-color -var-file="${invalid_vars}" 2>&1
  )"
  invalid_exit=$?
  set -e
  rm -f "${invalid_vars}"

  if [[ "${invalid_exit}" -eq 0 ]]; then
    echo "Expected invalid blueprint plan to fail for ${relative_dir}" >&2
    exit 1
  fi
  if [[ "${relative_dir}" == examples/blueprints/writer-bootstrap ]]; then
    if [[ "${invalid_output}" != *"writer_username must start with an ASCII letter"* || "${invalid_output}" != *"writer_token_ttl_seconds must be between 300 and 31536000 seconds"* ]]; then
      echo "Expected invalid writer-bootstrap diagnostics for ${relative_dir}, got:" >&2
      printf '%s\n' "${invalid_output}" >&2
      exit 1
    fi
    return 0
  fi
  if [[ "${relative_dir}" == examples/access-control ]]; then
    if [[ "${invalid_output}" != *"Team keys must start with a lowercase letter"* ]]; then
      echo "Expected invalid access-control diagnostics for ${relative_dir}, got:" >&2
      printf '%s\n' "${invalid_output}" >&2
      exit 1
    fi
    # OpenTofu stops at the first failing validation rule. Check an empty
    # platform role independently so both CLIs must exercise that rule.
    cat > "${invalid_vars}" <<'HCL'
teams = {
  analysts = { platform_role = "" }
}
HCL
    if invalid_output="$(
      MOTHERDUCK_TOKEN="dummy-sql-token" MOTHERDUCK_ADMIN_TOKEN="dummy-admin-token" \
        TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" \
        plan -refresh=false -input=false -no-color -var-file="${invalid_vars}" 2>&1
    )"; then
      echo "Expected an empty platform_role to fail validation" >&2
      exit 1
    fi
    rm -f "${invalid_vars}"
    if [[ "${invalid_output}" != *"platform_role must be admin, builder, or explorer"* ]]; then
      echo "Expected the platform_role validation diagnostic, got:" >&2
      printf '%s\n' "${invalid_output}" >&2
      exit 1
    fi
    return 0
  fi
  if [[ "${invalid_output}" != *"database_prefix must start with an ASCII letter"* || "${invalid_output}" != *"reader_token_ttl_seconds must be between 300 and 31536000 seconds"* || "${invalid_output}" != *"tenants must include at least one tenant"* ]]; then
    echo "Expected invalid blueprint diagnostics for ${relative_dir}, got:" >&2
    printf '%s\n' "${invalid_output}" >&2
    exit 1
  fi
}

validated_count=0
planned_count=0
while IFS= read -r example_dir; do
  relative_dir="${example_dir#"${ROOT_DIR}/"}"
  if [[ "${relative_dir}" == examples/ephemeral-resources/* && "${EPHEMERAL_EXAMPLES_SUPPORTED}" != "1" ]]; then
    echo "==> Skipping ${relative_dir}. Terraform ${TERRAFORM_CLI_VERSION:-unknown} does not support ephemeral blocks"
    continue
  fi

  if [[ "${relative_dir}" == */write_only || "${relative_dir}" == examples/data-lake ]] && ! terraform_supports_write_only_examples "${TERRAFORM_CLI_VERSION}"; then
    echo "==> Skipping ${relative_dir}. Terraform ${TERRAFORM_CLI_VERSION:-unknown} does not support write-only arguments"
    continue
  fi

  safe_name="${relative_dir//\//__}"
  work_dir="${result_dir}/${safe_name}"
  mkdir -p "${work_dir}"
  find "${example_dir}" -maxdepth 1 -type f \( -name '*.tf' -o -name '*.sql.tftpl' \) -exec cp {} "${work_dir}/" \;

  if ! grep -R 'source[[:space:]]*=[[:space:]]*"motherduckdb/motherduck"' "${work_dir}"/*.tf >/dev/null 2>&1; then
    cat > "${work_dir}/terraform-provider-override.tf" <<HCL
terraform {
  required_version = ">= 1.5.0"

  required_providers {
    motherduck = {
      source  = "motherduckdb/motherduck"
      version = "= ${PROVIDER_VERSION}"
    }
  }
}
HCL
  else
    # Pin whatever constraint follows the MotherDuck source to the local build.
    perl -0pi -e "s/(source\\s*=\\s*\"motherduckdb\\/motherduck\"\\s*\\n\\s*version\\s*=\\s*)\"[^\"]*\"/\\1\"= ${PROVIDER_VERSION}\"/g" "${work_dir}"/*.tf
  fi
  write_plan_vars "${relative_dir}" "${work_dir}"

  echo "==> Validating ${relative_dir}"
  TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" init -backend=false -input=false
  TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" validate
  validated_count=$((validated_count + 1))

  if [[ "${relative_dir}" == examples/data-sources/* || "${relative_dir}" == examples/identity-check || "${relative_dir}" == examples/share-access-audit || "${relative_dir}" == examples/role-access-audit ]]; then
    echo "==> Skipping offline plan for ${relative_dir}. Terraform reads data sources during plan"
    continue
  fi
  if [[ "${relative_dir}" == examples/ephemeral-resources/* ]]; then
    echo "==> Skipping offline plan for ${relative_dir}. Terraform opens ephemeral resources during plan"
    continue
  fi

  echo "==> Planning ${relative_dir}"
  set +e
  plan_output="$(
    MOTHERDUCK_TOKEN="dummy-sql-token" \
      MOTHERDUCK_ADMIN_TOKEN="dummy-admin-token" \
      TF_CLI_CONFIG_FILE="${cli_config}" \
      "${TERRAFORM_BIN}" -chdir="${work_dir}" plan -refresh=false -input=false -no-color -out="${work_dir}/example.tfplan" 2>&1
  )"
  plan_exit=$?
  set -e
  if [[ "${plan_exit}" -ne 0 ]]; then
    echo "Example plan failed for ${relative_dir}:" >&2
    printf '%s\n' "${plan_output}" >&2
    exit 1
  fi

  planned_count=$((planned_count + 1))
  # Every managed example must propose a create, not merely produce an empty plan.
  TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" |
    jq -e '[.resource_changes[]? | select(.mode == "managed" and .change.actions == ["create"])] | length > 0' >/dev/null

  case "${relative_dir}" in
    examples/provider)
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" |
        jq -e '([.resource_changes[] | select(.mode == "managed") | .address] == ["motherduck_database.analytics"]) and
          (.planned_values.outputs.database_name.value == "tf_quickstart_analytics")' >/dev/null
      ;;
    examples/access-control)
      # Omitted platform_role creates no inheritance grant. Repeated members and
      # shares each produce one resource rather than duplicate map-key errors.
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" |
        jq -e '[.resource_changes[] | select(.mode == "managed") | .address] | sort == [
          "motherduck_role.team[\"analysts\"]",
          "motherduck_role_grant.member[\"analysts/svc_analytics_reader\"]",
          "motherduck_share_grant.team[\"analysts/analytics_share\"]"
        ]' >/dev/null
      assert_invalid_example_vars "${relative_dir}" "${work_dir}"
      ;;
    examples/customer-facing-analytics)
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" > "${work_dir}/tenant-plan.json"
      jq -e '
        ([.resource_changes[] | select(.mode == "managed" and .change.actions == ["create"])] | length == 18) and
        ([.resource_changes[] | select(.type == "motherduck_share") | .change.after | {access,visibility,update_mode}] == [
          {access:"restricted",visibility:"hidden",update_mode:"automatic"},
          {access:"restricted",visibility:"hidden",update_mode:"automatic"}
        ]) and
        ([.resource_changes[] | select(.type == "motherduck_access_token") | .change.after | {token_type,ttl}] | sort_by(.token_type) == [
          {token_type:"read_scaling",ttl:2592000}, {token_type:"read_scaling",ttl:2592000},
          {token_type:"read_write",ttl:3600}, {token_type:"read_write",ttl:3600}
        ]) and
        (.planned_values.outputs.reader_tokens.sensitive == true) and
        (.planned_values.outputs.reader_setup_tokens.sensitive == true) and
        (.planned_values.outputs.share_urls.sensitive == true)
      ' "${work_dir}/tenant-plan.json" >/dev/null
      ;;
    examples/blueprints/hypertenancy|examples/blueprints/read-hypertenancy)
      plan_json="$(TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan")"
      for expected in \
        "tenant_example_acme_primary" \
        "tenant_example_north_america" \
        "svc_reader_example_acme_primary" \
        "svc_reader_example_north_america" \
        "share_example_acme_primary" \
        "share_example_north_america"; do
        if ! jq -e --arg expected "${expected}" '[.resource_changes[].change.after | .. | strings] | index($expected) != null' <<<"${plan_json}" >/dev/null; then
          echo "Expected blueprint plan for ${relative_dir} to include normalized name ${expected}" >&2
          exit 1
        fi
      done
      assert_invalid_example_vars "${relative_dir}" "${work_dir}"
      ;;
    examples/blueprints/writer-bootstrap)
      plan_json="$(TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan")"
      if ! jq -e '.resource_changes[] | select(.type == "motherduck_service_account") | .change.after.username == "svc_writer_example"' <<<"${plan_json}" >/dev/null; then
        echo "Expected blueprint plan for ${relative_dir} to include writer username svc_writer_example" >&2
        exit 1
      fi
      assert_invalid_example_vars "${relative_dir}" "${work_dir}"
      ;;
    examples/warehouses/bootstrap)
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" |
        jq -e '
          [.resource_changes[] | select(.type == "motherduck_service_account") | .change.after.username] | sort == ["svc_example_dwh_dev_writer", "svc_example_dwh_prod_writer"]' >/dev/null
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" |
        jq -e '
          [.resource_changes[] | select(.type == "motherduck_access_token") | {key: .index, username: .change.after.username, type: .change.after.token_type, ttl: .change.after.ttl}] | sort_by(.key) == [
            {key: "dev_bi", username: "svc_example_dwh_dev_writer", type: "read_scaling", ttl: null},
            {key: "dev_writer", username: "svc_example_dwh_dev_writer", type: "read_write", ttl: null},
            {key: "prod_bi", username: "svc_example_dwh_prod_writer", type: "read_scaling", ttl: null},
            {key: "prod_writer", username: "svc_example_dwh_prod_writer", type: "read_write", ttl: null}
          ]' >/dev/null
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" |
        jq -e '
          [.resource_changes[] | select(.type == "motherduck_duckling_config") | {username: .change.after.username, fleet: .change.after.read_scaling_flock_size}] | sort_by(.username) == [
            {username: "svc_example_dwh_dev_writer", fleet: 1},
            {username: "svc_example_dwh_prod_writer", fleet: 2}
          ]' >/dev/null
      ;;
    examples/bi-and-agent-readers)
      # One share for every consumer, and no consumer credential that can write
      # beyond the one-hour setup token.
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" > "${work_dir}/readers-plan.json"
      jq -e '
        ([.resource_changes[] | select(.mode == "managed" and .change.actions == ["create"])] | length == 19) and
        ([.resource_changes[] | select(.type == "motherduck_share")] | length == 1) and
        ([.resource_changes[] | select(.type == "motherduck_access_token") | .change.after | select(.token_type == "read_write") | .ttl] == [3600, 3600, 3600]) and
        ([.resource_changes[] | select(.type == "motherduck_access_token") | .change.after | select(.token_type == "read_scaling")] | length == 3) and
        (.planned_values.outputs.reader_tokens.sensitive == true) and
        (.planned_values.outputs.setup_tokens.sensitive == true) and
        (.planned_values.outputs.share_url.sensitive == true)
      ' "${work_dir}/readers-plan.json" >/dev/null
      ;;
    examples/data-lake)
      # The access key must never reach the plan.
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/example.tfplan" > "${work_dir}/lake-plan.json"
      jq -e '[.resource_changes[] | select(.mode == "managed" and .change.actions == ["create"])] | length == 4' "${work_dir}/lake-plan.json" >/dev/null
      if jq -e '[.resource_changes, .planned_values, .prior_state] | tostring | contains("dummy-secret-key")' "${work_dir}/lake-plan.json" >/dev/null; then
        echo "The data-lake example plan contains the write-only access key" >&2
        exit 1
      fi
      ;;
    examples/warehouses/simple|examples/warehouses/layered)
      prod_vars=(-var=environment=prod)
      MOTHERDUCK_TOKEN=dummy-sql-token MOTHERDUCK_ADMIN_TOKEN=dummy-admin-token \
        TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" \
        plan -refresh=false -input=false "${prod_vars[@]}" -out="${work_dir}/prod.tfplan" >/dev/null
      TF_CLI_CONFIG_FILE="${cli_config}" "${TERRAFORM_BIN}" -chdir="${work_dir}" show -json "${work_dir}/prod.tfplan" > "${work_dir}/prod-plan.json"
      if [[ "${relative_dir}" == examples/warehouses/simple ]]; then
        jq -e '.planned_values.outputs.database_name.value == "example_dwh_prod_simple"' "${work_dir}/prod-plan.json" >/dev/null
      else
        jq -e '.planned_values.outputs.databases.value == {raw: "example_dwh_prod_raw", transform: "example_dwh_prod_transform", marts: "example_dwh_prod_marts"}' "${work_dir}/prod-plan.json" >/dev/null
      fi
      ;;
  esac
done < <(find "${ROOT_DIR}/examples" -type f -name '*.tf' -exec dirname {} \; | sort -u)

if [[ "${validated_count}" == 0 || "${planned_count}" == 0 ]]; then
  echo "Example discovery produced no validation or plan checks" >&2
  exit 1
fi
echo "Examples: ${validated_count} validated, ${planned_count} planned"
