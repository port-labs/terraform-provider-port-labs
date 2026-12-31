// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// Integration installation ids: the base rule of the create body, and the rule for Port-hosted installation types.
var (
	integrationInstallationIDPattern = regexp.MustCompile(`^[a-z0-9-_]+$`)
	integrationHostedIDPattern       = regexp.MustCompile(`^[a-z][a-z0-9-]*[a-z0-9]$`)
)

// One statement per topic, worded the same in the schema, the generated docs and the breaking-change fragment.

const integrationOpening = "Manages a Port integration."

const integrationInstallationIDDescription = "Identifier of the integration. Must be 1 to 53 characters from lowercase letters, digits, hyphens and underscores (`^[a-z0-9-_]+$`). " +
	"When `installation_type` is `Saas` or `SaasOAuth2`, it must be 1 to 20 characters matching `^[a-z][a-z0-9-]*[a-z0-9]$`. " +
	"Changing this replaces the integration."

const integrationDataSourceInstallationIDDescription = "Identifier of the integration to read. Must be 1 to 53 characters from lowercase letters, digits, hyphens and underscores (`^[a-z0-9-_]+$`)."

const integrationAppTypeDescription = "Application type of the integration, such as `kafka`. Must be non-empty. Changing this replaces the integration."

const integrationInstallationTypeDescription = "Installation type of the integration. Allowed values are `OnPrem`, `Saas`, `SaasOAuth2`, `CustomGithubApp`, and `EnterpriseGithubApp`. " +
	"When not configured, Port uses `OnPrem`. Changing this replaces the integration."

const integrationOriginDescription = "Origin of the resources Port creates together with the integration. Allowed values are `Empty`, `Port`, `Ocean`, and `Default`. " +
	"Port accepts it only when the integration is created and never returns it, so Terraform keeps the configured value in state. Changing this replaces the integration."

const integrationTitleDescription = "Title of the integration. Must be non-empty. Removing it from the configuration clears the title in Port."

const integrationVersionDescription = "Version of the integration. Must be non-empty. Port can change the version of an integration, so the value in state follows Port. " +
	"Removing it from the configuration stops Terraform from managing it and keeps the version Port has."

const integrationPinnedVersionDescription = "Version the integration is pinned to. Must be non-empty. Removing it from the configuration removes the pin in Port."

const integrationSpecDescription = "JSON document of the integration spec. Use jsonencode() to build it. Must be a JSON object whose only top-level keys are `appSpec` and `integrationSpec`, each a JSON object. " +
	"When configured, Terraform owns the whole document: it sends the complete configured document, and keys that Port or another writer adds show as a difference and are removed by the next apply. " +
	"When not configured, Terraform never sends it and does not track it. Removing it from the configuration is refused at plan. " +
	"Credential fields in `integrationSpec` hold the names of Port organization secrets, never secret values."

const integrationConfigDescription = "JSON document of the integration configuration, including the mapping. Use jsonencode() to build it. Must be a JSON object. " +
	"Where present, `deleteDependentEntities` and `createMissingRelatedEntities` must be booleans and `resources` an array of objects, each with `kind`, `selector` (an object) and `port.entity.mappings`. " +
	"When configured, Terraform owns the whole document: it sends the complete configured document, and keys that Port or another writer adds show as a difference and are removed by the next apply. " +
	"When not configured, Terraform never sends it and does not track it. Removing it from the configuration is refused at plan. " +
	"Configuring it on create needs `create_port_resources_origin = \"Empty\"`."

const integrationChangelogDescription = "Destination of the integration's changelog, exactly one of three variants: `{}` for none, `type = \"KAFKA\"` without `url` and `agent`, " +
	"or `type = \"WEBHOOK\"` with `url` and optionally `agent`. Removing it from the configuration is refused at plan, because Port documents no way to clear it."

const integrationChangelogTypeDescription = "Type of the changelog destination. Allowed values are `KAFKA` and `WEBHOOK`."

const integrationChangelogURLDescription = "URL of the webhook. Must be an absolute `http` or `https` URI. Required when `type` is `WEBHOOK` and not allowed when `type` is `KAFKA`."

const integrationChangelogAgentDescription = "Whether to use Port's execution agent to send the changelog. Only allowed when `type` is `WEBHOOK`."

const integrationStatusDescription = "Provisioning status of the integration, such as `Running`. Port refreshes it on every read."

const integrationIdentityDescription = "Identifier of the integration."

// integrationNotes are the notes of the resource page, as {marker, text}. The markers are the DOC-12 formats.
var integrationNotes = [][2]string{
	{"~>", "Changing `installation_id`, `installation_app_type`, `installation_type` or `create_port_resources_origin` replaces the integration. " +
		"Changing `title`, `version`, `pinned_version`, `spec`, `config` or `changelog_destination` updates it in place."},
	{"->", "Creating, updating and deleting a Port-hosted integration is asynchronous. Terraform waits up to 10 minutes for each and reports an error when Port does not finish in time or reports an error status. " +
		"A self-hosted integration is only registered in Port: deploy it separately for it to ingest data."},
	{"!>", "Destroy deletes the integration in Port, including its mapping and the data it ingested. Use `terraform state rm` to stop managing an integration without deleting it."},
	{"~>", "When `spec` or `config` is configured, Terraform owns the whole document: every apply that changes it sends the complete configured document, and keys that Port or another writer added, " +
		"such as a mapping edited in the Port UI or the default mapping Port provisions, show as a difference and are removed by the next apply. " +
		"Leave `spec` or `config` unconfigured to let Port and the Port UI own it: Terraform then never sends it and never shows a difference for it."},
	{"~>", "Removing `spec`, `config` or `changelog_destination` from the configuration is refused at plan, because Port documents no way to clear them. " +
		"Removing a key inside `spec` or `config` is applied: Terraform sends the document without the key. " +
		"To stop managing `spec` or `config` without changing it in Port, remove the resource from state with `terraform state rm` and import it without the attribute."},
	{"->", "On import, `spec` and `config` hold Port's whole documents. The first apply sends a configured document that differs from Port's; an unconfigured document is never sent."},
	{"->", "Configure `config` on create only together with `create_port_resources_origin = \"Empty\"`: Port provisions default resources for the other origins and overwrites a `config` sent on create. " +
		"Configuring `config` later on an integration that Port provisioned replaces the provisioned mapping with the configured one."},
	{"->", "`create_port_resources_origin` can only be set when the integration is created and Port never returns it. Import does not set it: Terraform plans an in-place change that stores the configured value."},
	{"->", "Credential fields in `spec.integrationSpec` are the names of Port organization secrets, never the values. Create the secrets first."},
	{"->", "For `Saas` and `SaasOAuth2` integrations Terraform asks Port to validate the spec at plan time when the integration is created, and warns when Port cannot be asked."},
	{"->", "Creating an integration needs the `create:integrations` scope, updating it the Port `admin` role, and reading it the `moderator` or `admin` role. See [Port native integrations](https://docs.port.io/context-lake/ingestion/ingest-data-into-port/native-integrations/overview)."},
	{"->", "Notification opt-ins of an integration are not managed by this resource: manage them in the Port UI. The 2.x `notification_channels` attribute no longer exists."},
	{"->", "Port reports the apply-time failures it alone knows on the attribute: an `installation_id` that exists, an unknown `installation_app_type`, an installation type that cannot be created through the API, and values Port stores differently from the configuration."},
	{"->", "Import by resource identity needs Terraform 1.12 or later."},
}

func integrationPlainDescription() string {
	text := integrationOpening
	for _, note := range integrationNotes {
		text += " " + stripIntegrationMarkdown(note[1])
	}
	return text
}

func integrationMarkdownDescription() string {
	text := integrationOpening + " Related: the [port_integration data source](../data-sources/integration)."
	for _, note := range integrationNotes {
		text += "\n\n" + note[0] + " **Note:** " + note[1]
	}
	return text
}

// stripIntegrationMarkdown removes code spans and link markup for the plain-text description.
func stripIntegrationMarkdown(s string) string {
	out := make([]rune, 0, len(s))
	inLink := false
	for _, r := range s {
		switch r {
		case '`', '[':
		case ']':
			inLink = true
		case '(':
			if !inLink {
				out = append(out, r)
			}
		case ')':
			if inLink {
				inLink = false
			} else {
				out = append(out, r)
			}
		default:
			if !inLink {
				out = append(out, r)
			}
		}
	}
	return string(out)
}

func integrationResourceSchema() rschema.Schema {
	return rschema.Schema{
		Description:         integrationPlainDescription(),
		MarkdownDescription: integrationMarkdownDescription(),
		Version:             0,
		Attributes: map[string]rschema.Attribute{
			"installation_id": rschema.StringAttribute{
				Description:         integrationInstallationIDDescription,
				MarkdownDescription: integrationInstallationIDDescription,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 53),
					stringvalidator.RegexMatches(integrationInstallationIDPattern, "must contain only lowercase letters, digits, hyphens and underscores"),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"installation_app_type": rschema.StringAttribute{
				Description:         integrationAppTypeDescription,
				MarkdownDescription: integrationAppTypeDescription,
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !req.StateValue.IsNull() && !req.PlanValue.IsUnknown() && !req.PlanValue.Equal(req.StateValue)
					}, "Changing the application type replaces the integration.", "Changing the application type replaces the integration."),
				},
			},
			"installation_type": rschema.StringAttribute{
				Description:         integrationInstallationTypeDescription,
				MarkdownDescription: integrationInstallationTypeDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.OneOf("OnPrem", "Saas", "SaasOAuth2", "CustomGithubApp", "EnterpriseGithubApp")},
				// UseStateForUnknown first: an unconfigured Optional+Computed value is unknown whenever anything else
				// changes, and RequiresReplace replaces on unknown. The type never changes after create.
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"create_port_resources_origin": rschema.StringAttribute{
				Description:         integrationOriginDescription,
				MarkdownDescription: integrationOriginDescription,
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf("Empty", "Port", "Ocean", "Default")},
			},
			"title": rschema.StringAttribute{
				Description:         integrationTitleDescription,
				MarkdownDescription: integrationTitleDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"version": rschema.StringAttribute{
				Description:         integrationVersionDescription,
				MarkdownDescription: integrationVersionDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"pinned_version": rschema.StringAttribute{
				Description:         integrationPinnedVersionDescription,
				MarkdownDescription: integrationPinnedVersionDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"spec": rschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         integrationSpecDescription,
				MarkdownDescription: integrationSpecDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{integrationSpecValidator{}},
			},
			"config": rschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         integrationConfigDescription,
				MarkdownDescription: integrationConfigDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{integrationConfigValidator{}},
			},
			"changelog_destination": rschema.SingleNestedAttribute{
				Description:         integrationChangelogDescription,
				MarkdownDescription: integrationChangelogDescription,
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Object{integrationChangelogDestinationValidator{}},
				Attributes: map[string]rschema.Attribute{
					"type": rschema.StringAttribute{
						Description:         integrationChangelogTypeDescription,
						MarkdownDescription: integrationChangelogTypeDescription,
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf("KAFKA", "WEBHOOK")},
					},
					"url": rschema.StringAttribute{
						Description:         integrationChangelogURLDescription,
						MarkdownDescription: integrationChangelogURLDescription,
						Optional:            true,
						Validators:          []validator.String{integrationWebhookURLValidator{}},
					},
					"agent": rschema.BoolAttribute{
						Description:         integrationChangelogAgentDescription,
						MarkdownDescription: integrationChangelogAgentDescription,
						Optional:            true,
						Computed:            true,
					},
				},
			},
			"status": rschema.StringAttribute{
				Description:         integrationStatusDescription,
				MarkdownDescription: integrationStatusDescription,
				Computed:            true,
			},
		},
	}
}

func integrationDataSourceSchema() dschema.Schema {
	const description = "Provides details about a Port integration."
	computedString := func(desc string) dschema.StringAttribute {
		return dschema.StringAttribute{Description: desc, MarkdownDescription: desc, Computed: true}
	}
	return dschema.Schema{
		Description:         description,
		MarkdownDescription: description + " Related: the [port_integration resource](../resources/integration). Reading an integration needs the Port `moderator` or `admin` role.",
		Attributes: map[string]dschema.Attribute{
			"installation_id": dschema.StringAttribute{
				Description:         integrationDataSourceInstallationIDDescription,
				MarkdownDescription: integrationDataSourceInstallationIDDescription,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 53),
					stringvalidator.RegexMatches(integrationInstallationIDPattern, "must contain only lowercase letters, digits, hyphens and underscores"),
				},
			},
			"installation_app_type": computedString("Application type of the integration."),
			"installation_type":     computedString("Installation type of the integration."),
			"title":                 computedString("Title of the integration."),
			"version":               computedString("Version of the integration."),
			"pinned_version":        computedString("Version the integration is pinned to."),
			"spec": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of the integration spec, with every key Port holds.",
				MarkdownDescription: "JSON document of the integration spec, with every key Port holds.",
				Computed:            true,
			},
			"config": dschema.StringAttribute{
				CustomType:          jsontypes.NormalizedType{},
				Description:         "JSON document of the integration configuration, with every key Port holds.",
				MarkdownDescription: "JSON document of the integration configuration, with every key Port holds.",
				Computed:            true,
			},
			"changelog_destination": dschema.SingleNestedAttribute{
				Description:         "Destination of the integration's changelog.",
				MarkdownDescription: "Destination of the integration's changelog.",
				Computed:            true,
				Attributes: map[string]dschema.Attribute{
					"type": computedString("Type of the changelog destination."),
					"url":  computedString("URL of the webhook."),
					"agent": dschema.BoolAttribute{
						Description:         "Whether Port's execution agent sends the changelog.",
						MarkdownDescription: "Whether Port's execution agent sends the changelog.",
						Computed:            true,
					},
				},
			},
			"status": computedString("Provisioning status of the integration."),
		},
	}
}

func integrationIdentitySchema() identityschema.Schema {
	return identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"installation_id": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       integrationIdentityDescription,
			},
		},
	}
}
