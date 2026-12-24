---
page_title: "Manage roles and share access"
subcategory: "Operations"
description: |-
  Manage role membership and share grants with Terraform, and audit access for drift.
---

# Manage roles and share access

Custom roles require a MotherDuck Business or Enterprise plan, or an active free
trial, and permission to create roles and assign membership. Share grants run as the share owner.

If you manage MotherDuck roles with Terraform, manage their memberships and
share grants in Terraform as well. Changes made through the UI or SQL can leave access in
MotherDuck different from the configuration.

Terraform checks grants in its state. A plan with no changes does not prove
that no other grants exist. Use the role and share data sources to compare
access in MotherDuck with the memberships and grants you intend to allow.

The [example](https://github.com/motherduckdb/terraform-provider-motherduck/blob/v0.4.10/examples/access-control/README.md) maps each team to a role
and manages each membership and share grant as a resource. Follow the audit
steps below to check for grants outside its state.

## Before you start

- Create the users or service accounts that will receive membership.
- Create the shares and set `access = "restricted"` to grant access by user or role.
- Supply `MOTHERDUCK_TOKEN` through your secret manager. The account needs
  permission to create roles and grant membership. Run share grants as the share
  owner. Use a Terraform root per owner when shares have different owners.
- Configure a backend with locking if several people or processes manage the
  same state. Restrict access to state and saved plans.

See [authentication](authentication.md) for credential requirements.

## Define teams and grants

Copy the [example](https://github.com/motherduckdb/terraform-provider-motherduck/blob/v0.4.10/examples/access-control/README.md) into a Terraform
root. Set `teams` in `terraform.tfvars` so later `terraform import` commands
read it automatically:

```hcl
teams = {
  analysts = {
    platform_role = "explorer"
    members       = ["svc_analytics_reader"]
    shares        = ["analytics_share"]
  }
}
```

This creates the role `analytics_analysts`, grants it `explorer`, adds
`svc_analytics_reader` as a member, and grants the role access to `analytics_share`.
Omit `platform_role` when the role should not inherit platform permissions.

The resources are defined as follows:

```terraform
# One role per team, one resource per grant.
locals {
  # Omit platform-role grants for teams without platform_role.
  inherited_platform_roles = {
    for team_key, team in var.teams : team_key => team.platform_role
    if team.platform_role != null
  }

  memberships = merge([
    for team_key, team in var.teams : {
      for member in team.members :
      "${team_key}/${member}" => { team = team_key, member = member }
    }
  ]...)

  share_reads = merge([
    for team_key, team in var.teams : {
      for share in team.shares :
      "${team_key}/${share}" => { team = team_key, share = share }
    }
  ]...)
}

resource "motherduck_role" "team" {
  for_each = var.teams
  name     = "${var.role_prefix}_${each.key}"
}

# Inherit platform permissions.
resource "motherduck_role_grant" "platform" {
  for_each     = local.inherited_platform_roles
  role_name    = each.value
  grantee_name = motherduck_role.team[each.key].name
  grantee_type = "role"
}

# Grant membership to users or service accounts.
resource "motherduck_role_grant" "member" {
  for_each     = local.memberships
  role_name    = motherduck_role.team[each.value.team].name
  grantee_name = each.value.member
  grantee_type = "user"
}

# Shares must exist and use access = "restricted".
resource "motherduck_share_grant" "team" {
  for_each     = local.share_reads
  share        = each.value.share
  username     = motherduck_role.team[each.value.team].name
  grantee_type = "role"
}
```

## Import roles and grants

Import objects that already exist before applying. For example:

```shell
terraform init
terraform import 'motherduck_role.team["analysts"]' analytics_analysts
terraform import 'motherduck_role_grant.platform["analysts"]' \
  explorer/role/analytics_analysts
terraform import 'motherduck_role_grant.member["analysts/svc_analytics_reader"]' \
  analytics_analysts/user/svc_analytics_reader
terraform import 'motherduck_share_grant.team["analysts/analytics_share"]' \
  analytics_share/role/analytics_analysts
```

Run only the imports for objects that exist. Terraform creates the rest during
apply. See [state and imports](state-and-lifecycle.md) for ownership rules.

## Plan and apply

```shell
terraform init
terraform plan -out=access.tfplan
terraform show access.tfplan
terraform apply access.tfplan
```

Review the plan before applying. Check which roles receive platform permissions,
which users gain membership, and which shares each role can read.

Removing a member or share from `teams` revokes that grant on apply. Other grants
or role memberships can still provide access. Changing a team key or
`role_prefix` replaces its role. Inspect the plan for grants that will be revoked
and recreated.

`terraform destroy` revokes the grants and drops the roles in this state. It does
not delete the users, shares, or databases referenced by this example.

## Audit access for drift

For an executable comparison of share audiences, use the
[read-only share audit example](https://github.com/motherduckdb/terraform-provider-motherduck/blob/v0.4.10/examples/share-access-audit/README.md).
It reports missing and unexpected audiences against an explicit allowlist and
can fail a plan when they differ, including when an unchanged report still
contains drift. It does not revoke grants or expand role membership.
The [role access audit example](https://github.com/motherduckdb/terraform-provider-motherduck/blob/v0.4.10/examples/role-access-audit/README.md)
performs the same comparison for role membership.

Include an access audit when you manage roles with Terraform:

1. Read [motherduck_role_members](../data-sources/role_members.md) for each role
   to check its user and role members.
2. Read [motherduck_roles_for_role](../data-sources/roles_for_role.md) to check
   role inheritance, including platform roles.
3. Read [motherduck_share_grants](../data-sources/share_grants.md) for each share
   to check who has a grant and whether access extends to the organization or
   anyone with the share URL.
4. Compare the results with the configuration. Import grants you intend to
   manage and revoke grants that should not exist.

[motherduck_share_grants](../data-sources/share_grants.md) lists grants to users
and roles, plus audiences created by a share's `access` mode:

```terraform
data "motherduck_share_grants" "analytics" {
  share_name = "analytics_share"
}

output "analytics_readers" {
  value = [
    for grant in data.motherduck_share_grants.analytics.rows :
    "${grant.grantee_type}:${grant.grantee_name}"
  ]
}
```

A role row does not list its members. Use
[motherduck_role_members](../data-sources/role_members.md) for membership and
[motherduck_roles_for_user](../data-sources/roles_for_user.md) for a user's roles,
including inheritance. When reading grants changed in the same configuration,
add `depends_on` for the grant resources so the audit runs after their changes.

Run `terraform plan -detailed-exitcode` to compare configuration and state with
MotherDuck. Exit code `0` means no changes, `1` means an error, and `2` means
Terraform proposes changes. These can include output changes as well as resource
changes.

Reading these data sources does not enforce the configuration. The comparison
identifies grants outside Terraform's state. Applying a plan restores
managed grants but does not revoke grants Terraform does not own.

## Access boundaries

- Platform permissions and data access are separate. Roles inherit platform
  permissions through `admin`, `builder`, or `explorer`. Shares grant data access.
- `access = "organization"` grants access across the organization.
  `access = "unrestricted"` grants access to anyone with the share URL.
- A share's `include_pattern` selects the tables it exposes. Audiences that need
  different tables need different shares. Filtered shares need a Business plan
  or an active free trial. They work on standard MotherDuck databases and
  MotherDuck-hosted DuckLake databases, not on DuckLake databases with their own
  data path or on Iceberg databases.
- Secure views on a share filter rows, hide columns, and mask values per
  consumer. They can check `current_user`, `current_email()`, and
  `is_role_in_session()`, so the roles and memberships managed here can drive
  column masking. Manage them with
  [motherduck_share_secure_view](../resources/share_secure_view.md) and audit
  them with [motherduck_share_secure_views](../data-sources/share_secure_views.md).
  See [secure shared rows and columns](row-and-column-security.md).
- Secure views and include patterns restrict consumers of a share. They do not
  restrict the owner of the source database.
- Dives and Flights have their own grants. `read` on a Dive lets a user, a role,
  or the whole organization open it, and `run` on a Flight lets them start runs
  that use the owner's token and secrets. Manage them with
  [motherduck_dive_grant](../resources/dive_grant.md) and
  [motherduck_flight_grant](../resources/flight_grant.md), and audit them with
  [motherduck_dive_grantees](../data-sources/dive_grantees.md) and
  [motherduck_flight_grantees](../data-sources/flight_grantees.md). A Dive grant
  does not grant access to the data the Dive queries.
- Share a Guide with a user, a role, or the organization using
  [motherduck_guide_grant](../resources/guide_grant.md). The Guide can become
  context for the reader's agents. Check direct grants with
  [motherduck_guide_grantees](../data-sources/guide_grantees.md). A Guide's
  `access = "user"` setting still allows individual user and role grants.
- This provider does not manage SSO, provisioning through an identity provider,
  membership of people in an organization, billing, or PrivateLink.
- When the identity provider is the organization's source of truth for user role
  assignment, MotherDuck refuses `motherduck_role_grant` for people. Grant roles to
  service accounts and roles with Terraform, and assign people's roles in the
  identity provider.

See [sharing and read scaling](sharing-and-read-scaling.md) for share design and
[environments](environments.md) for separating identities and state.
