// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const webhookIdentifierDescription = "Identifier of the webhook. Use 1 to 30 characters. Port generates one when omitted. Changing this replaces the webhook."
const webhookLookupIdentifierDescription = "Identifier of the webhook to read. Use 1 to 30 characters."
const webhookTitleDescription = "Title of the webhook. Use at most 30 characters."
const webhookDescriptionDescription = "Description of the webhook. Use at most 200 characters. Removing it clears the description."
const webhookIconDescription = "Icon of the webhook in the Port UI. Removing it clears the icon."
const webhookEnabledDescription = "Whether to process the events sent to the webhook. Port sets `true` when this is omitted."
const webhookIntegrationTypeDescription = "Type of the webhook integration. Allowed values are `custom` and `template`. Port sets it when this is omitted."
const webhookMappingsDescription = "Mappings that turn a received event into catalog changes, in the order Port applies them. Each mapping creates or deletes one entity: the `operation` type is `create` or `delete`, and a `delete` mapping accepts only the `identifier` of its `entity`. Removing the attribute clears every mapping."
const webhookSecurityDescription = "Settings Port uses to verify that an event comes from its sender. The signature algorithm is `sha1`, `sha256` or `plain`. Removing the object clears every setting. Port never returns the secret, so it is write-only: see `secret_wo`."
const webhookWebhookKeyDescription = "Key that Port assigns to the webhook. It forms the `url` and never changes."
const webhookURLDescription = "URL that receives the events of the webhook."
const webhookCreatedAtDescription = "Time the webhook was created, in RFC 3339 format."
const webhookCreatedByDescription = "Identifier of the user or app that created the webhook."
const webhookUpdatedAtDescription = "Time the webhook was last updated, in RFC 3339 format."
const webhookUpdatedByDescription = "Identifier of the user or app that last updated the webhook."

const webhookBlueprintDescription = "Identifier of the blueprint the mapped entity belongs to."
const webhookFilterDescription = "Condition, written as a jq expression, that decides whether an event is mapped. Port maps the event only when it returns `true`."
const webhookItemsToParseDescription = "Selector, written as a jq expression, for the array of items to map. Port maps one entity per item."
const webhookOperationDescription = "Operation Port runs for a matched event. Use `delete_dependents` only with the `delete` type."
const webhookOperationTypeDescription = "Type of the operation. Allowed values are `create` and `delete`."
const webhookDeleteDependentsDescription = "Whether to delete the entities that depend on the deleted entity. Valid only when `type` is `delete`."
const webhookEntityDescription = "Entity the mapping creates or deletes. A `delete` mapping accepts only `identifier`: `title`, `icon`, `team`, `properties` and `relations` must be omitted."
const webhookQueryObjectRule = " A value is a jq expression, or a JSON document built with jsonencode() that has the keys `combinator` and `rules` and no others. Port evaluates every string inside the document as a jq expression, so write a literal in quotes: `combinator = \"\\\"and\\\"\"`."
const webhookEntityIdentifierDescription = "Identifier of the entity." + webhookQueryObjectRule
const webhookEntityTitleDescription = "Title of the entity, written as a jq expression."
const webhookEntityIconDescription = "Icon of the entity, written as a jq expression."
const webhookEntityTeamDescription = "Team of the entity." + webhookQueryObjectRule
const webhookEntityPropertiesDescription = "Properties of the entity: a map of property identifier to a jq expression. A value that is not text, such as a JSON object, is shown as its canonical JSON."
const webhookEntityRelationsDescription = "Relations of the entity: a map of relation identifier to a target. Each value is a jq expression, or a JSON document built with jsonencode() that has the keys `combinator` and `rules` and no others. Port evaluates every string inside the document as a jq expression, so write a literal in quotes: `combinator = \"\\\"and\\\"\"`."

const webhookSignatureHeaderNameDescription = "Name of the HTTP header that carries the signature of the request."
const webhookSignatureAlgorithmDescription = "Algorithm of the signature. Allowed values are `sha1`, `sha256`, and `plain`."
const webhookSignaturePrefixDescription = "Prefix of the signature in the header, for example `sha256=`."
const webhookRequestIdentifierPathDescription = "Path of the request identifier in the payload of the event."
const webhookSecretWoDescription = "Secret Port uses to verify the signature of the request. Write-only: Terraform never stores it in state. Increment secret_wo_version to send a new value. Requires `secret_wo_version`."
const webhookSecretWoVersionDescription = "Counter that controls when `secret_wo` is sent to Port: the provider sends the secret only on create or when this value changes. Increment it to send a new secret. While a secret is configured, changing any other `security` setting requires a new `secret_wo_version` in the same change. Requires `secret_wo`."

const webhookResourceNotes = "\n\n~> **Note:** Changing `identifier` replaces the webhook. Every other attribute is updated in place.\n\n" +
	"~> **Note:** The secret is write-only. Set `security.secret_wo` together with `security.secret_wo_version`: the provider sends the secret when the webhook is created and when the version changes, and Terraform never stores it in state. Increment the version to rotate the secret. While a secret is configured, changing any other `security` setting, including reverting an edit made in the Port UI, requires a new `secret_wo_version` in the same change: the plan fails otherwise, because the provider sends the secret only on create or when the version changes.\n\n" +
	"-> **Note:** Managing webhooks needs the `moderator` or `admin` role. Port sets `enabled` to `true` when it is omitted. Terraform 1.12.0 or later is required, because the write-only secret needs Terraform 1.11 and resource identity needs 1.12.\n\n" +
	"-> **Note:** Creating a webhook whose identifier exists fails instead of adopting it; import it first with its identifier. The resource owns the whole webhook, so an edit in the Port UI shows as a change on the next plan. Build a query-object value, such as an entity identifier, with `jsonencode()`. Destroying the resource deletes the webhook. Webhook concepts are in the [Port documentation](https://docs.port.io/context-lake/ingestion/ingest-data-into-port/webhook/ingest-via-webhooks-overview/)."

const webhookDataSourceNotes = "\n\n-> **Note:** Port never returns the secret of a webhook, so the data source has no secret attributes. Webhook concepts are in the [Port documentation](https://docs.port.io/context-lake/ingestion/ingest-data-into-port/webhook/ingest-via-webhooks-overview/)."

func webhookResourceSchema() schema.Schema {
	return schema.Schema{
		Description:         "Manages a Port webhook that ingests events into the catalog.",
		MarkdownDescription: "Manages a Port webhook that ingests events into the catalog. To read a webhook, see the [`port_webhook` data source](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/data-sources/webhook)." + webhookResourceNotes,
		Version:             0,
		Attributes: map[string]schema.Attribute{
			"identifier":       schema.StringAttribute{Optional: true, Computed: true, Description: webhookIdentifierDescription, MarkdownDescription: webhookIdentifierDescription, Validators: []validator.String{stringvalidator.LengthBetween(1, 30)}, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}},
			"title":            schema.StringAttribute{Required: true, Description: webhookTitleDescription, MarkdownDescription: webhookTitleDescription, Validators: []validator.String{stringvalidator.LengthAtMost(30)}},
			"description":      schema.StringAttribute{Optional: true, Description: webhookDescriptionDescription, MarkdownDescription: webhookDescriptionDescription, Validators: []validator.String{stringvalidator.LengthAtMost(200)}},
			"icon":             schema.StringAttribute{Optional: true, Description: webhookIconDescription, MarkdownDescription: webhookIconDescription},
			"enabled":          schema.BoolAttribute{Optional: true, Computed: true, Description: webhookEnabledDescription, MarkdownDescription: webhookEnabledDescription},
			"integration_type": schema.StringAttribute{Optional: true, Computed: true, Description: webhookIntegrationTypeDescription, MarkdownDescription: webhookIntegrationTypeDescription, Validators: []validator.String{stringvalidator.OneOf("custom", "template")}},
			"mappings":         schema.ListNestedAttribute{Optional: true, Description: webhookMappingsDescription, MarkdownDescription: webhookMappingsDescription, NestedObject: schema.NestedAttributeObject{Attributes: webhookMappingAttributes(), Validators: []validator.Object{webhookMappingValidator{}}}},
			"security":         schema.SingleNestedAttribute{Optional: true, Description: webhookSecurityDescription, MarkdownDescription: webhookSecurityDescription, Attributes: webhookSecurityAttributes()},
			"webhook_key":      schema.StringAttribute{Computed: true, Description: webhookWebhookKeyDescription, MarkdownDescription: webhookWebhookKeyDescription, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"url":              schema.StringAttribute{Computed: true, Description: webhookURLDescription, MarkdownDescription: webhookURLDescription, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"created_at":       schema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: webhookCreatedAtDescription, MarkdownDescription: webhookCreatedAtDescription, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"created_by":       schema.StringAttribute{Computed: true, Description: webhookCreatedByDescription, MarkdownDescription: webhookCreatedByDescription, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"updated_at":       schema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: webhookUpdatedAtDescription, MarkdownDescription: webhookUpdatedAtDescription},
			"updated_by":       schema.StringAttribute{Computed: true, Description: webhookUpdatedByDescription, MarkdownDescription: webhookUpdatedByDescription},
		},
	}
}

func webhookMappingAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"blueprint":      schema.StringAttribute{Required: true, Description: webhookBlueprintDescription, MarkdownDescription: webhookBlueprintDescription},
		"filter":         schema.StringAttribute{Optional: true, Description: webhookFilterDescription, MarkdownDescription: webhookFilterDescription},
		"items_to_parse": schema.StringAttribute{Optional: true, Description: webhookItemsToParseDescription, MarkdownDescription: webhookItemsToParseDescription},
		"operation":      schema.SingleNestedAttribute{Optional: true, Description: webhookOperationDescription, MarkdownDescription: webhookOperationDescription, Attributes: webhookOperationAttributes()},
		"entity":         schema.SingleNestedAttribute{Required: true, Description: webhookEntityDescription, MarkdownDescription: webhookEntityDescription, Attributes: webhookEntityAttributes()},
	}
}

func webhookOperationAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"type":              schema.StringAttribute{Required: true, Description: webhookOperationTypeDescription, MarkdownDescription: webhookOperationTypeDescription, Validators: []validator.String{stringvalidator.OneOf("create", "delete")}},
		"delete_dependents": schema.BoolAttribute{Optional: true, Description: webhookDeleteDependentsDescription, MarkdownDescription: webhookDeleteDependentsDescription},
	}
}

func webhookEntityAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"identifier": schema.StringAttribute{Required: true, Description: webhookEntityIdentifierDescription, MarkdownDescription: webhookEntityIdentifierDescription, Validators: []validator.String{webhookQueryObjectValidator{}}},
		"title":      schema.StringAttribute{Optional: true, Description: webhookEntityTitleDescription, MarkdownDescription: webhookEntityTitleDescription},
		"icon":       schema.StringAttribute{Optional: true, Description: webhookEntityIconDescription, MarkdownDescription: webhookEntityIconDescription},
		"team":       schema.StringAttribute{Optional: true, Description: webhookEntityTeamDescription, MarkdownDescription: webhookEntityTeamDescription, Validators: []validator.String{webhookQueryObjectValidator{}}},
		"properties": schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: webhookEntityPropertiesDescription, MarkdownDescription: webhookEntityPropertiesDescription},
		"relations":  schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: webhookEntityRelationsDescription, MarkdownDescription: webhookEntityRelationsDescription, Validators: []validator.Map{mapvalidator.ValueStringsAre(webhookQueryObjectValidator{})}},
	}
}

func webhookSecurityAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"signature_header_name":   schema.StringAttribute{Optional: true, Description: webhookSignatureHeaderNameDescription, MarkdownDescription: webhookSignatureHeaderNameDescription},
		"signature_algorithm":     schema.StringAttribute{Optional: true, Description: webhookSignatureAlgorithmDescription, MarkdownDescription: webhookSignatureAlgorithmDescription, Validators: []validator.String{stringvalidator.OneOf("sha1", "sha256", "plain")}},
		"signature_prefix":        schema.StringAttribute{Optional: true, Description: webhookSignaturePrefixDescription, MarkdownDescription: webhookSignaturePrefixDescription},
		"request_identifier_path": schema.StringAttribute{Optional: true, Description: webhookRequestIdentifierPathDescription, MarkdownDescription: webhookRequestIdentifierPathDescription},
		"secret_wo":               schema.StringAttribute{Optional: true, WriteOnly: true, Description: webhookSecretWoDescription, MarkdownDescription: webhookSecretWoDescription, Validators: []validator.String{stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("secret_wo_version"))}},
		"secret_wo_version":       schema.Int64Attribute{Optional: true, Description: webhookSecretWoVersionDescription, MarkdownDescription: webhookSecretWoVersionDescription, Validators: []validator.Int64{int64validator.AlsoRequires(path.MatchRelative().AtParent().AtName("secret_wo"))}},
	}
}

func webhookIdentitySchema() identityschema.Schema {
	return identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"identifier": identityschema.StringAttribute{RequiredForImport: true, Description: "Identifier of the webhook."},
	}}
}

func webhookDataSourceSchema() dschema.Schema {
	return dschema.Schema{
		Description:         "Provides details about a Port webhook.",
		MarkdownDescription: "Provides details about a Port webhook. To manage a webhook, see the [`port_webhook` resource](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/webhook)." + webhookDataSourceNotes,
		Attributes: map[string]dschema.Attribute{
			"identifier":       dschema.StringAttribute{Required: true, Description: webhookLookupIdentifierDescription, MarkdownDescription: webhookLookupIdentifierDescription, Validators: []validator.String{stringvalidator.LengthBetween(1, 30)}},
			"title":            dschema.StringAttribute{Computed: true, Description: webhookTitleDescription, MarkdownDescription: webhookTitleDescription},
			"description":      dschema.StringAttribute{Computed: true, Description: webhookDescriptionDescription, MarkdownDescription: webhookDescriptionDescription},
			"icon":             dschema.StringAttribute{Computed: true, Description: webhookIconDescription, MarkdownDescription: webhookIconDescription},
			"enabled":          dschema.BoolAttribute{Computed: true, Description: webhookEnabledDescription, MarkdownDescription: webhookEnabledDescription},
			"integration_type": dschema.StringAttribute{Computed: true, Description: webhookIntegrationTypeDescription, MarkdownDescription: webhookIntegrationTypeDescription},
			"mappings":         dschema.ListNestedAttribute{Computed: true, Description: webhookMappingsDescription, MarkdownDescription: webhookMappingsDescription, NestedObject: dschema.NestedAttributeObject{Attributes: webhookDataSourceMappingAttributes()}},
			"security":         dschema.SingleNestedAttribute{Computed: true, Description: webhookDataSourceSecurityDescription, MarkdownDescription: webhookDataSourceSecurityDescription, Attributes: webhookDataSourceSecurityAttributes()},
			"webhook_key":      dschema.StringAttribute{Computed: true, Description: webhookWebhookKeyDescription, MarkdownDescription: webhookWebhookKeyDescription},
			"url":              dschema.StringAttribute{Computed: true, Description: webhookURLDescription, MarkdownDescription: webhookURLDescription},
			"created_at":       dschema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: webhookCreatedAtDescription, MarkdownDescription: webhookCreatedAtDescription},
			"created_by":       dschema.StringAttribute{Computed: true, Description: webhookCreatedByDescription, MarkdownDescription: webhookCreatedByDescription},
			"updated_at":       dschema.StringAttribute{Computed: true, CustomType: timetypes.RFC3339Type{}, Description: webhookUpdatedAtDescription, MarkdownDescription: webhookUpdatedAtDescription},
			"updated_by":       dschema.StringAttribute{Computed: true, Description: webhookUpdatedByDescription, MarkdownDescription: webhookUpdatedByDescription},
		},
	}
}

const webhookDataSourceSecurityDescription = "Settings Port uses to verify that an event comes from its sender. Port never returns the secret."

func webhookDataSourceMappingAttributes() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"blueprint":      dschema.StringAttribute{Computed: true, Description: webhookBlueprintDescription, MarkdownDescription: webhookBlueprintDescription},
		"filter":         dschema.StringAttribute{Computed: true, Description: webhookFilterDescription, MarkdownDescription: webhookFilterDescription},
		"items_to_parse": dschema.StringAttribute{Computed: true, Description: webhookItemsToParseDescription, MarkdownDescription: webhookItemsToParseDescription},
		"operation": dschema.SingleNestedAttribute{Computed: true, Description: webhookOperationDescription, MarkdownDescription: webhookOperationDescription, Attributes: map[string]dschema.Attribute{
			"type":              dschema.StringAttribute{Computed: true, Description: webhookOperationTypeDescription, MarkdownDescription: webhookOperationTypeDescription},
			"delete_dependents": dschema.BoolAttribute{Computed: true, Description: webhookDeleteDependentsDescription, MarkdownDescription: webhookDeleteDependentsDescription},
		}},
		"entity": dschema.SingleNestedAttribute{Computed: true, Description: webhookEntityDescription, MarkdownDescription: webhookEntityDescription, Attributes: map[string]dschema.Attribute{
			"identifier": dschema.StringAttribute{Computed: true, Description: webhookEntityIdentifierDescription, MarkdownDescription: webhookEntityIdentifierDescription},
			"title":      dschema.StringAttribute{Computed: true, Description: webhookEntityTitleDescription, MarkdownDescription: webhookEntityTitleDescription},
			"icon":       dschema.StringAttribute{Computed: true, Description: webhookEntityIconDescription, MarkdownDescription: webhookEntityIconDescription},
			"team":       dschema.StringAttribute{Computed: true, Description: webhookEntityTeamDescription, MarkdownDescription: webhookEntityTeamDescription},
			"properties": dschema.MapAttribute{Computed: true, ElementType: types.StringType, Description: webhookEntityPropertiesDescription, MarkdownDescription: webhookEntityPropertiesDescription},
			"relations":  dschema.MapAttribute{Computed: true, ElementType: types.StringType, Description: webhookEntityRelationsDescription, MarkdownDescription: webhookEntityRelationsDescription},
		}},
	}
}

func webhookDataSourceSecurityAttributes() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"signature_header_name":   dschema.StringAttribute{Computed: true, Description: webhookSignatureHeaderNameDescription, MarkdownDescription: webhookSignatureHeaderNameDescription},
		"signature_algorithm":     dschema.StringAttribute{Computed: true, Description: webhookSignatureAlgorithmDescription, MarkdownDescription: webhookSignatureAlgorithmDescription},
		"signature_prefix":        dschema.StringAttribute{Computed: true, Description: webhookSignaturePrefixDescription, MarkdownDescription: webhookSignaturePrefixDescription},
		"request_identifier_path": dschema.StringAttribute{Computed: true, Description: webhookRequestIdentifierPathDescription, MarkdownDescription: webhookRequestIdentifierPathDescription},
	}
}
