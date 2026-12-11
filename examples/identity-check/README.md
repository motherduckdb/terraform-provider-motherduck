# Check your MotherDuck connection

Run this example before provisioning a warehouse to confirm which account
will own it. You need Terraform 1.5+ and a SQL token injected as
`MOTHERDUCK_TOKEN`. Leave `MOTHERDUCK_ADMIN_TOKEN` unset.

From this directory, run the following commands.

```shell
terraform init
terraform validate
terraform plan -input=false
```

Look for two proposed outputs, `sql_user` and `motherduck_version`.
The first identifies the SQL account. The second is the MotherDuck session
version. To check the installed Terraform provider version, run
`terraform version`.

**Stop after the plan.** There are no managed resources to create or destroy.
The plan connects to MotherDuck and can use compute. Keep its output private
if the username identifies a person or customer.

To fail the plan if you are connected as the wrong writer, replace the
example name with the expected SQL username.

```shell
terraform plan -input=false -var='expected_user=svc_analytics_writer'
```

This checks the supplied SQL identity only. It does not test write access,
REST administration, or the credentials used by a different Terraform root.
Add the same condition to the root that creates your database for a lasting
[ownership check](../../docs/guides/authentication.md#check-the-sql-identity-before-creation).

Continue with [your first warehouse](../warehouses/simple/README.md) or
[troubleshoot the connection](../../docs/guides/troubleshooting.md).
