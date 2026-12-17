data "motherduck_github_installations" "organization" {}

output "active_repositories" {
  sensitive = true
  value = flatten([
    for app in data.motherduck_github_installations.organization.rows : [
      for repo in jsondecode(app.repositories) : repo.repo_full_name
    ] if app.status == "active"
  ])
}
