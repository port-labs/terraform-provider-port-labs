package page

const homePageIdentifier = "$home"

const homePageNotFoundDetail = `The Port Pages API returned 404 for the home page ($home).

When the factory onboarding organization feature flag is enabled, interactive users who have the access:factory scope do not receive the home page from GET /v1/pages or GET /v1/pages/$home.

The Terraform provider authenticates with API credentials (a machine user), which is not subject to this filtering. A 404 here usually indicates incorrect credentials or that the home page is missing from the organization.

Configure the provider with PORT_CLIENT_ID and PORT_CLIENT_SECRET from the Port application credentials page.`

func isHomePageIdentifier(identifier string) bool {
	return identifier == homePageIdentifier
}