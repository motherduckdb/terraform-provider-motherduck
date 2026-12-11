# Build an orders warehouse

Create a database, two schemas, an orders table, and a view. Load the sample
orders yourself and check that the view counts two completed orders worth
`125.00`. Terraform manages the definitions. Your pipeline manages the rows.

## 1. Plan five resources

Use Terraform 1.5+ and [check the writer identity](../../identity-check/README.md).
Inject that account's read-write token as `MOTHERDUCK_TOKEN`. No admin
credential is needed. Use a disposable account where the default database
`example_dwh_dev_simple` does not already exist. Work from this directory
and keep the SQL templates next to `main.tf`.

```shell
terraform init
terraform fmt -check
terraform validate
terraform plan -var-file=dev.tfvars -out=warehouse.tfplan
```

Check for **5 to add, 0 to change, 0 to destroy**. The prefix and environment
in `dev.tfvars` determine the name. The token determines ownership.

## 2. Create and load the warehouse

```shell
terraform apply warehouse.tfplan
terraform output -raw revenue_relation
terraform output -raw demo_sql
```

The relation should be `example_dwh_dev_simple.analytics.daily_revenue`.
The last command prints SQL. Run it in the MotherDuck SQL editor or a client
connected as the same writer. Use only the empty tutorial database.
The insert checks that the orders table is empty, so a second run skips the
insert. Keep a single writer during this exercise.

| order_date | order_count | revenue |
| --- | ---: | ---: |
| 2026-01-01 | 2 | 125.00 |

The [view](daily_revenue.sql.tftpl) sums `100.00` and `25.00`. It excludes the
cancelled order. It assumes one currency and one row per order ID. See the
[model manifest](model_manifest.yml) for dependencies.

## 3. Check and clean up

```shell
terraform plan -var-file=dev.tfvars -detailed-exitcode
terraform plan -destroy -var-file=dev.tfvars -out=destroy.tfplan
```

The first command should exit with code `0` because inserting rows leaves
the schema unchanged. Review the destroy plan separately. Only when it
lists the five tutorial resources and you can discard their contents,
run `terraform apply destroy.tfplan`.

## Use the pattern with real data

For production, use a [separate writer and state](../README.md) with
`prod.tfvars` and skip the sample load. A read-scaling token on the writer
can read both schemas. For access limited to curated data, use a
[separate reader and share](../README.md#alternative-separate-readers-with-curated-shares).
