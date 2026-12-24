---
page_title: "Create your first warehouse"
subcategory: "Deployment architectures"
description: |-
  Create an orders table and revenue view, load sample data, and verify the result.
---

# Create your first warehouse

Load three orders and check the daily revenue. Two completed orders add up
to **125.00**. The cancelled order should never appear in the result.
Terraform creates five objects. You run the sample SQL as the database owner.

| You create | Purpose |
| --- | --- |
| `example_dwh_dev_simple.raw.orders` | Three sample orders, loaded after apply |
| `example_dwh_dev_simple.analytics.daily_revenue` | Completed-order count and revenue by day |

## Before you start

You need Terraform 1.5 or later, Git, a MotherDuck account that can create
databases, and a read-write token available to Terraform as `MOTHERDUCK_TOKEN`.
Use your secret manager or local credential workflow to supply it. You do not need an
organization admin token.

Use the same account in the MotherDuck SQL editor for the data-loading steps.
For a service account, use the [impersonation workflow](https://motherduck.com/docs/key-tasks/service-accounts-guide/impersonate-service-accounts/)
if your permissions allow it, or an authenticated SQL client using its token.

This is a disposable exercise. Start with an account where
`example_dwh_dev_simple` does not already exist.

## 1. Get the example

```shell
git clone --depth 1 --branch v0.4.10 https://github.com/motherduckdb/terraform-provider-motherduck.git
cd terraform-provider-motherduck/examples/warehouses/simple
terraform init
```

The example includes the provider requirement, input variables, SQL templates,
and outputs. `terraform init` installs the signed provider from the Registry.
Keep `.terraform.lock.hcl` when you copy this root module into your own repository.

The example uses references so the database, schemas, and table exist before Terraform creates the view.

```terraform
resource "motherduck_database" "warehouse" {
  name                    = "${var.name_prefix}_${var.environment}_simple"
  snapshot_retention_days = 7
}

resource "motherduck_schema" "raw" {
  database = motherduck_database.warehouse.name
  name     = "raw"
}

resource "motherduck_schema" "analytics" {
  database = motherduck_database.warehouse.name
  name     = "analytics"
}

resource "motherduck_table" "orders" {
  database = motherduck_database.warehouse.name
  schema   = motherduck_schema.raw.name
  name     = "orders"
  columns = {
    order_id   = "VARCHAR"
    order_date = "DATE"
    amount     = "DECIMAL(18,2)"
    status     = "VARCHAR"
  }
}

resource "motherduck_view" "daily_revenue" {
  database = motherduck_database.warehouse.name
  schema   = motherduck_schema.analytics.name
  name     = "daily_revenue"
  query = templatefile("${path.module}/daily_revenue.sql.tftpl", {
    database = motherduck_database.warehouse.name
  })
  depends_on = [motherduck_table.orders]
}
```

The database name comes from the example's `name_prefix` and `environment`
variables. For this tutorial, keep their defaults. The SQL token determines
ownership. The environment label only helps name the database.

## 2. Create the warehouse

```shell
terraform fmt -check
terraform validate
terraform plan -var-file=dev.tfvars -out=warehouse.tfplan
```

Review the plan for **five creates** and no updates or deletions. You should
see one database, two schemas, the orders table, and the revenue view.
If the names and account are correct, apply the saved plan.

```shell
terraform apply warehouse.tfplan
terraform output -raw revenue_relation
```

Expect `example_dwh_dev_simple.analytics.daily_revenue`. The table stays
empty until you load the sample.

## 3. Load three sample orders

Print the SQL for this database. The command below only prints the script.

```shell
terraform output -raw demo_sql
```

Run the script once in the MotherDuck SQL editor as the same account used for
Terraform. Use only the empty tutorial database. To check the result again,
run this query without repeating the insert.

```sql
SELECT order_date, order_count, revenue
FROM example_dwh_dev_simple.analytics.daily_revenue
ORDER BY order_date;
```

Expect exactly one row.

| order_date | order_count | revenue |
| --- | --- | --- |
| 2026-01-01 | 2 | 125.00 |

The cancelled order is excluded. The model uses `DECIMAL(18,2)` for amounts and
assumes one currency and one source row per order.

## 4. Check that the infrastructure is unchanged

```shell
terraform plan -var-file=dev.tfvars -detailed-exitcode
```

Expect exit code `0`. Inserting rows leaves the table definition unchanged.
Exit code `2` means Terraform proposes changes. Exit code `1` means an error.
Check either result before applying again.

## 5. Remove the tutorial

```shell
terraform plan -destroy -var-file=dev.tfvars -out=destroy.tfplan
```

Verify that the plan removes only the five tutorial resources. Dropping
the database also deletes its contents. When you are ready to discard them,
run `terraform apply destroy.tfplan`.

## Build on it

- [Build a layered warehouse](warehouse-examples.md) to handle revised source
  records and refresh a physical marts table.
- [Separate development and production](environments.md) to move ownership to
  dedicated service accounts.
- [Share curated data with readers](sharing-and-read-scaling.md) to give BI a
  narrower view of the warehouse.
