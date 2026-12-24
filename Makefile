TOOLS_DIR := tools/bin
TFPLUGINDOCS := $(TOOLS_DIR)/tfplugindocs
TFPLUGINDOCS_VERSION := v0.25.0
ACTIONLINT := $(TOOLS_DIR)/actionlint
ACTIONLINT_VERSION := v1.7.12
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint
GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK := $(TOOLS_DIR)/govulncheck
GOVULNCHECK_VERSION := v1.9.0

.DEFAULT_GOAL := help

.PHONY: \
  build clean-generated clean-test-results clean-tool-cache docs docs-check \
  fmt fmt-check lint pre-push-check release-check \
  release-package-local release-sign-check shellcheck static-check test-cli-versions \
  test-contract test-scripts test-unit test-integration test-acceptance \
  test-live-cleanup-audit test-terraform-versions-blueprint test-terraform-versions-lifecycle tools tools-ci \
  tools-docs vulncheck workflow-check help test-live-example-lifecycle $(TFPLUGINDOCS) $(ACTIONLINT) \
  $(GOLANGCI_LINT) $(GOVULNCHECK) release-preflight-check

help:
	@echo 'Common targets:'
	@echo '  build                  Build the provider'
	@echo '  docs                   Regenerate docs/ from templates/, examples/, and schemas'
	@echo '  fmt                    Format Go code and Terraform examples'
	@echo '  pre-push-check         Run the local gate to pass before opening or updating a PR'
	@echo '  test-unit              Run Go unit tests'
	@echo '  test-contract          Run hermetic provider behavior contracts'
	@echo '  test-scripts           Run hermetic script and tooling tests'
	@echo '  test-cli               Run offline Terraform CLI checks against a local build'
	@echo '  release-check          Package the provider and smoke test the archive'
	@echo '  test-pulumi            Run offline Pulumi bridge checks'
	@echo ''
	@echo 'Live targets need MOTHERDUCK_TOKEN, and REST coverage needs MOTHERDUCK_ADMIN_TOKEN:'
	@echo '  test-acceptance        Run Terraform acceptance tests'
	@echo '  test-live-required     Run the required live smoke suite'
	@echo '  test-live-examples     Deploy and verify the checked-in examples'
	@echo '  test-live-cycles       Repeat plan and apply cycles over the examples'
	@echo '  test-live-cleanup-audit  Report leftover tf_ test objects'
	@echo ''
	@echo 'See docs/guides/testing.md for every target.'

tools: tools-docs

tools-docs: $(TFPLUGINDOCS)

$(TFPLUGINDOCS):
	@installed_version=$$(go version -m "$@" 2>/dev/null | awk '$$1 == "mod" && $$2 == "github.com/hashicorp/terraform-plugin-docs" { print $$3 }'); \
	if [ "$$installed_version" != "$(TFPLUGINDOCS_VERSION)" ]; then \
		mkdir -p $(TOOLS_DIR); \
		GOBIN=$$(pwd)/$(TOOLS_DIR) go install github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@$(TFPLUGINDOCS_VERSION); \
	fi

tools-ci: $(ACTIONLINT) $(GOLANGCI_LINT) $(GOVULNCHECK)

$(ACTIONLINT):
	@installed_version=$$(go version -m "$@" 2>/dev/null | awk '$$1 == "mod" && $$2 == "github.com/rhysd/actionlint" { print $$3 }'); \
	if [ "$$installed_version" != "$(ACTIONLINT_VERSION)" ]; then \
		mkdir -p $(TOOLS_DIR); \
		GOBIN=$$(pwd)/$(TOOLS_DIR) go install github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION); \
	fi

$(GOLANGCI_LINT):
	@installed_version=$$(go version -m "$@" 2>/dev/null | awk '$$1 == "mod" && $$2 == "github.com/golangci/golangci-lint/v2" { print $$3 }'); \
	if [ "$$installed_version" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		mkdir -p $(TOOLS_DIR); \
		GOBIN=$$(pwd)/$(TOOLS_DIR) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION); \
	fi

$(GOVULNCHECK):
	@installed_version=$$(go version -m "$@" 2>/dev/null | awk '$$1 == "mod" && $$2 == "golang.org/x/vuln" { print $$3 }'); \
	if [ "$$installed_version" != "$(GOVULNCHECK_VERSION)" ]; then \
		mkdir -p $(TOOLS_DIR); \
		GOBIN=$$(pwd)/$(TOOLS_DIR) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION); \
	fi

build:
	go build ./...

clean-generated:
	find tools/provider-bin tools/provider-mirror -type f -delete 2>/dev/null || true
	find tools/provider-bin tools/provider-mirror -depth -type d -empty -delete 2>/dev/null || true

# Per-run logs and Terraform working directories from local CLI and live tests.
clean-test-results:
	rm -rf test-results

clean-tool-cache:
	find tools/terraform tools/opentofu tools/bin -type f -delete 2>/dev/null || true
	find tools/terraform tools/opentofu tools/bin -depth -type d -empty -delete 2>/dev/null || true

docs: tools-docs
	TF_PLUGIN_TIMEOUT=120s $(TFPLUGINDOCS) generate --provider-name=motherduck
	mkdir -p docs/assets
	cp templates/assets/*.png templates/assets/*.svg docs/assets/
	python3 scripts/docs-index.py

docs-check:
	set -eu; tmp_dir=$$(mktemp -d); \
	trap 'rm -rf "$$tmp_dir"' EXIT; \
	cp -R docs "$$tmp_dir/docs"; \
	cp llms.txt "$$tmp_dir/llms.txt"; \
	$(MAKE) docs; \
	diff -ru "$$tmp_dir/docs" docs; \
	diff -u "$$tmp_dir/llms.txt" llms.txt
	$(TFPLUGINDOCS) validate --provider-name motherduck

fmt:
	gofmt -w .
	terraform fmt -recursive examples test-fixtures

# Check tracked files only, so ignored nested worktrees are not scanned, and
# fail on gofmt errors such as a parse failure, which print nothing to stdout.
fmt-check:
	@files=$$(git ls-files '*.go'); unformatted=$$(gofmt -l $$files) || exit 1; \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:" >&2; echo "$$unformatted" >&2; exit 1; fi
	terraform fmt -check -recursive examples test-fixtures

lint: $(GOLANGCI_LINT)
	go vet ./...
	$(GOLANGCI_LINT) run

workflow-check: tools-ci
	$(ACTIONLINT)

vulncheck: tools-ci
	$(GOVULNCHECK) ./...

shellcheck:
	@command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck is required (brew install shellcheck / apt-get install shellcheck)" >&2; exit 1; }
	shellcheck scripts/*.sh scripts/lib/*.sh

release-package-local:
	@if [ -z "$${VERSION:-}" ]; then echo "VERSION is required, for example VERSION=0.1.0 make release-package-local" >&2; exit 1; fi
	VERSION=$${VERSION} ./scripts/package-release.sh

release-check:
	rm -rf dist/release-check
	VERSION=0.0.1 DIST_DIR=$$(pwd)/dist/release-check ./scripts/package-release.sh
	cd dist/release-check && shasum -a 256 *.zip > terraform-provider-motherduck_0.0.1_SHA256SUMS
	cd dist/release-check && shasum -a 256 -c terraform-provider-motherduck_0.0.1_SHA256SUMS
	bash ./scripts/test-release-package.sh "$(CURDIR)/dist/release-check/terraform-provider-motherduck_0.0.1_$$(go env GOOS)_$$(go env GOARCH).zip" 0.0.1

release-sign-check:
	./scripts/test-release-signing-unit.sh

STATIC_CHECKS := fmt-check lint workflow-check shellcheck test-scripts docs-check test-cli test-repository-hygiene build

static-check: $(STATIC_CHECKS) vulncheck

# CI's required CLI matrix already runs test-cli on every supported version.
# The local pre-push gate retains it through static-check.
.PHONY: ci-static-check
ci-static-check: $(filter-out test-cli,$(STATIC_CHECKS)) vulncheck

pre-push-check: static-check test-unit test-contract

# The pull-request gate without the live vulnerability feed. The tag-driven
# release workflow uses this so a new advisory in an indirect dependency cannot
# block an unrelated release. Vulncheck still runs there as an advisory step
# and stays blocking in pull-request CI through static-check.
release-preflight-check: $(STATIC_CHECKS) test-unit test-contract

test-unit:
	go test -race -shuffle=on -timeout=5m -count=1 -cover ./...

test-contract:
	go test -race -shuffle=on -timeout=10m -tags=contract -run '^TestContract' -count=1 -cover ./internal/provider

test-scripts:
	for script in scripts/*.sh scripts/lib/*.sh; do bash -n "$$script" || exit; done
	python3 scripts/test-example-companions.py
	python3 -c 'import ast, pathlib; [ast.parse(p.read_text(), filename=str(p)) for p in pathlib.Path("scripts").rglob("*.py")]'
	./scripts/test-download-checksum-unit.sh
	./scripts/test-version-matrix-unit.sh
	./scripts/test-cli-cache-unit.sh
	./scripts/test-terraform-test-unit.sh
	./scripts/test-live-common-unit.sh
	./scripts/test-live-rest-helper.sh
	./scripts/test-live-examples-runner-unit.sh
	./scripts/test-live-examples-core-unit.sh
	python3 ./scripts/test-terraform-cycle-audit-unit.py
	./scripts/test-live-rest-admin-gates.sh
	./scripts/test-gates-unit.sh
	./scripts/test-pending-release-unit.sh
	./scripts/test-release-signing-unit.sh
	./scripts/test-release-platform-floor-unit.sh
	./scripts/test-live-cleanup-audit-unit.sh
	./scripts/test-pulumi-cli-unit.sh

test-integration:
	@if [ -z "$${MOTHERDUCK_TOKEN:-}" ]; then echo "MOTHERDUCK_TOKEN is required for SQL integration tests" >&2; exit 1; fi
	MD_TF_ACC=1 go test -tags=acceptance -count=1 ./internal/client/sql

test-acceptance:
	@if [ -z "$${MOTHERDUCK_TOKEN:-}" ]; then echo "MOTHERDUCK_TOKEN is required for Terraform acceptance tests" >&2; exit 1; fi
	TF_ACC=1 MD_TF_ACC=1 go test -tags=acceptance -count=1 ./internal/acceptance

.PHONY: test-live-admin
test-live-admin:
	@if [ -z "$${MOTHERDUCK_TOKEN:-}" ] || [ -z "$${MOTHERDUCK_ADMIN_TOKEN:-}" ]; then echo "MOTHERDUCK_TOKEN and MOTHERDUCK_ADMIN_TOKEN are required for the admin acceptance test" >&2; exit 1; fi
	TF_ACC=1 MD_TF_ACC=1 go test -timeout=20m -tags=acceptance,admin_acceptance -run '^TestPluginTestingAdminGraphLifecycle$$' -count=1 ./internal/acceptance
	./scripts/test-live-blueprint-writer-path.sh

.PHONY: test-live-iceberg
test-live-iceberg:
	@if [ -z "$${MOTHERDUCK_ICEBERG_SECRET:-}" ] || [ -z "$${MOTHERDUCK_ICEBERG_DEFAULT_SCHEMA:-}" ]; then echo "MOTHERDUCK_ICEBERG_SECRET and MOTHERDUCK_ICEBERG_DEFAULT_SCHEMA are required for the Iceberg acceptance test" >&2; exit 1; fi
	TF_ACC=1 MD_TF_ACC=1 go test -timeout=20m -tags=acceptance,iceberg_acceptance -run '^TestPluginTestingIcebergDatabaseLifecycle$$' -count=1 ./internal/acceptance

# Secure views need a Business or Enterprise plan, or an active free trial.
.PHONY: test-live-secure-views
test-live-secure-views:
	@if [ -z "$${MOTHERDUCK_TOKEN:-}" ]; then echo "MOTHERDUCK_TOKEN is required for the secure view acceptance test" >&2; exit 1; fi
	TF_ACC=1 MD_TF_ACC=1 go test -timeout=20m -tags=acceptance,secure_views_acceptance -run '^TestPluginTestingShareSecureViewLifecycle$$' -count=1 ./internal/acceptance

test-live-cleanup-audit:
	./scripts/audit-live-test-cleanup.sh

test-cli-versions:
	./scripts/test-terraform-versions.sh --offline

test-terraform-versions-lifecycle:
	TF_VERSION_SQL_LIFECYCLE=1 ./scripts/test-terraform-versions.sh

test-terraform-versions-blueprint:
	TF_VERSION_BLUEPRINT_LIFECYCLE=1 ./scripts/test-terraform-versions.sh

SCRIPT_TEST_SCRIPTS := \
  scripts/test-live-required.sh \
  scripts/test-live-cycles.sh \
  scripts/test-live-examples.sh \
  scripts/test-live-examples-core.sh \
  scripts/test-live-examples-warehouses.sh \
  scripts/test-live-examples-apps.sh \
  scripts/test-live-examples-roles.sh \
  scripts/test-live-canonical-values.sh \
  scripts/test-live-blueprint-sql-only.sh \
  scripts/test-live-blueprint-writer-path.sh \
  scripts/test-cli.sh \
  scripts/test-examples.sh \
  scripts/test-import-validation.sh \
  scripts/test-invalid-configuration.sh \
  scripts/test-missing-credentials.sh \
  scripts/test-repository-hygiene.sh \
  scripts/test-live-complex.sh \
  scripts/test-live-database-drop-with-objects.sh \
  scripts/test-live-database-drift.sh \
  scripts/test-live-database-options.sh \
  scripts/test-live-dive.sh \
  scripts/test-live-dive-flight-blueprint.sh \
  scripts/test-live-ducklake-database.sh \
  scripts/test-live-flight.sh \
  scripts/test-live-guide.sh \
  scripts/test-live-object-storage-listing.sh \
  scripts/test-live-preview-function-diagnostics.sh \
  scripts/test-live-provider-config.sh \
  scripts/test-live-provider-single-attach.sh \
  scripts/test-live-quoted-identifiers.sh \
  scripts/test-live-quoted-identifiers-import.sh \
  scripts/test-live-read-only-sql-catalog.sh \
  scripts/test-live-rest-edge.sh \
  scripts/test-live-rest-helper.sh \
  scripts/test-live-rest-permission-diagnostics.sh \
  scripts/test-live-rest-token-matrix.sh \
  scripts/test-live-schema-cascade.sh \
  scripts/test-live-secret-metadata-drift.sh \
  scripts/test-live-secret-raw-sql.sh \
  scripts/test-live-share-grant-drift.sh \
  scripts/test-live-share-modes.sh \
  scripts/test-live-share-option-drift.sh \
  scripts/test-live-snapshot-drift.sh \
  scripts/test-live-sql-drift.sh \
  scripts/test-live-sql-edge.sh \
  scripts/test-live-sql-import.sh \
  scripts/test-live-sql-stable.sh \
  scripts/test-live-table-replace.sh \
  scripts/test-live-table-types.sh \
  scripts/test-live-table-unmanaged-view.sh \
  scripts/test-live-view-drift.sh \
  scripts/test-terraform-versions.sh
SCRIPT_TEST_TARGETS := $(notdir $(SCRIPT_TEST_SCRIPTS:.sh=))

.PHONY: $(SCRIPT_TEST_TARGETS)

$(SCRIPT_TEST_TARGETS):
	./scripts/$@.sh

.PHONY: test-pulumi test-pulumi-schema test-pulumi-example test-example-backend test-live-cookbook-pipeline test-live-pulumi test-live-pulumi-example test-live-role-audit
# Offline Pulumi bridge checks. They download the pinned Pulumi CLI and bridge
# plugin, but need no MotherDuck credentials.
test-pulumi: test-pulumi-schema test-pulumi-example

test-pulumi-schema:
	./scripts/test-pulumi-schema.sh

test-pulumi-example:
	./scripts/test-pulumi-example.sh

test-example-backend:
	npm --prefix examples/customer-facing-analytics/backend ci --ignore-scripts
	npm --prefix examples/customer-facing-analytics/backend run build
	npm --prefix examples/customer-facing-analytics/backend test

# Focused runtime checks need their documented CLI/runtime and injected tokens.
test-live-cookbook-pipeline:
	uv run --project examples/cookbook-pipeline --frozen python scripts/test-live-cookbook-pipeline.py

test-live-pulumi-example:
	./scripts/test-live-pulumi-example.sh

test-live-pulumi:
	./scripts/test-live-pulumi.sh

test-live-role-audit:
	./scripts/test-live-role-audit.sh

# Rotates blueprint tokens and runs the customer-facing analytics backend
# against live tenants. Needs jq and Node.js. Set LIVE_EXAMPLE_PHASE=cfa to run
# only the analytics example.
test-live-example-lifecycle:
	./scripts/example-lifecycle-live-e01-e07.sh
