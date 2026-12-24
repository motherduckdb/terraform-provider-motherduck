# AGENTS.md

Repository-specific guidance for coding agents working on the MotherDuck Terraform provider.

## Working In This Repo

- Keep changes small, schema-driven, and consistent with the Terraform Plugin Framework patterns already in `internal/`.
- Read `README.md`, `CONTRIBUTING.md`, and `docs/guides/ci-and-release.md` before changing provider behavior, docs, workflows, or release packaging.
- Treat `internal/` as implementation detail, not as a stable public Go API.
- Preserve the public provider source address: `registry.terraform.io/motherduckdb/motherduck`.

For help writing Terraform configurations, start with [the automation guide](docs/guides/automation.md), [the reference index](llms.txt), and [the examples](examples/README.md). Check the installed provider schema against the project lock file. The default branch can include unreleased changes.

## Where Things Are

- `internal/provider`: provider configuration, registration, and the hermetic `TestContract*` lifecycle tests (build tag `contract`).
- `internal/resources`, `internal/datasources`, and `internal/ephemeral`: one file per resource or ephemeral resource, and `catalog_specs.go` for catalog data sources.
- `internal/client/sql` and `internal/client/rest`: the only packages that talk to MotherDuck. SQL runs on one serialized connection.
- `internal/motherduck/catalog.yaml`: the inventory of REST paths and SQL surfaces the provider covers. Update it with every new resource or data source.
- `templates/` and `examples/`: sources for everything under `docs/`. Never edit `docs/` by hand.
- `templates/guides/troubleshooting.md.tmpl` (generated into `docs/guides/troubleshooting.md`): user-facing diagnostics and fixes. Edit the template and run `make docs` when a change adds or rewords a diagnostic users act on.

## Fast Feedback

Run a focused check while iterating, then the full gate before pushing:

```bash
go test ./internal/resources -run 'TestName' -count=1
go test -tags=contract ./internal/provider -run 'TestContractName' -count=1
make docs
```

- Unit and contract tests need no credentials. They use in-memory DuckDB and fake SQL and REST clients.
- State changes that drop data, such as replacing a table, database, or service account, need a test for the plan that must not replace.
- Text spliced into SQL must be validated at plan time and again at apply time, because values unknown during planning skip plan-time validators.

## Writing

- Do not use semicolons or em dashes in authored prose, comments, descriptions, or user-facing messages.
- Preserve punctuation required by code syntax, SQL examples, protocol values, parser tests, and the license text.

## Docs

- Generated provider docs live under `docs/`.
- Durable generated-doc inputs live under `templates/` and `examples/`.
- When changing schemas, examples, or generated docs, edit the matching template/example first and run:

```bash
make docs
```

## Validation

- Run the local pre-push gate before opening or updating a PR:

```bash
make pre-push-check
```

- Run release packaging checks after touching release scripts, release workflows, or version packaging:

```bash
make release-check
```

- Live tests require MotherDuck credentials in the environment. Do not paste raw token-backed logs into public issues or release notes.

## Releases

- Releases are tag-driven through `.github/workflows/release.yml`. When CI and Live Smoke pass on a `main` commit that adds `release-notes/<tag>.md`, `.github/workflows/tag-release.yml` creates the tag and starts the release.
- Use a PR for release-prep changes and wait for green CI. Merging new release notes to `main` starts the release, so merge them only when it is ready.
- Use semantic version tags such as `v0.1.0`.
- Write `release-notes/<tag>.md` for users. Cover highlights, features, fixes, compatibility, and maintenance. When a release changes behavior or needs a constraint change, add an "Upgrading" section with the steps. Do not add a "Verification" section. Put test evidence in the release PR instead.
- After a release tag is created, verify the GitHub Actions release workflow and the created GitHub release artifacts.
