# Add a table to an existing database

Use this root when another project manages the database. Terraform reads
the database and the SQL session user, then manages just one table in the
built-in `main` schema. It leaves the database and schema with their owner.

## Try it without credentials

Copy [main.tf](main.tf) and [checks/plan.tftest.hcl](checks/plan.tftest.hcl)
with the same directory structure. From the copy, run the following
with Terraform 1.7 or later. Installation needs access to the Registry or
a provider mirror. Both tests use a mock provider.

```shell
terraform init -backend=false -input=false
terraform validate
terraform test -test-directory=checks
```

Expect **2 passed, 0 failed**. The first test checks the table's destination.
The second expects planning to fail for a different SQL username. Neither
test connects to MotherDuck. Terraform 1.5 and 1.6 can run the root without
the mock tests.

## Plan against your database

Choose a disposable native database where `main.tf_demo_events` is free.
Inject its owner's read-write token as `MOTHERDUCK_TOKEN`. Set the expected
username from your deployment configuration, independently of the token.
Replace both sample values below.

```shell
export TF_VAR_database_name=orders_dev
export TF_VAR_expected_user=svc_analytics_writer
terraform init -input=false
terraform plan -input=false -out=table.tfplan
```

Expect **1 to add, 0 to change, 0 to destroy**. Check the address
`motherduck_table.events` and the database name. A missing database or
wrong user fails the plan. A successful lookup proves visibility only.
Terraform can still propose a create if the table already exists outside
state. In that case, stop and [check ownership](../../docs/guides/state-and-lifecycle.md#imports).

For [apply, verification and cleanup](../../docs/guides/existing-database.md#3-plan-with-the-database-owner),
keep the same credentials. A saved plan does not pin the environment token.
Removing the table deletes all its rows.
