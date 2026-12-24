package resources

import "github.com/hashicorp/terraform-plugin-framework/resource"

func All() []func() resource.Resource {
	return []func() resource.Resource{
		NewServiceAccountResource,
		NewAccessTokenResource,
		NewDucklingConfigResource,
		NewDatabaseResource,
		NewSchemaResource,
		NewTableResource,
		NewViewResource,
		NewTriggerResource,
		NewSecretResource,
		NewRoleResource,
		NewRoleGrantResource,
		NewShareResource,
		NewShareGrantResource,
		NewShareSecureViewResource,
		NewSnapshotResource,
		NewDiveResource,
		NewDiveGrantResource,
		NewGuideResource,
		NewGuideGrantResource,
		NewFlightResource,
		NewFlightFromGitHubResource,
		NewFlightGrantResource,
		NewFlightRunResource,
	}
}
