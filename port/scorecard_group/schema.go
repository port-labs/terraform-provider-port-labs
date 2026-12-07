package scorecard_group

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/port/scorecard"
)

func memberSpecSchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"filter": schema.SingleNestedAttribute{
			MarkdownDescription: "An optional set of conditions to filter entities evaluated by this member scorecard.",
			Optional:            true,
			Attributes:          querySchema(),
		},
		"rules": schema.ListNestedAttribute{
			MarkdownDescription: "The rules that define this member scorecard.",
			Required:            true,
			NestedObject: schema.NestedAttributeObject{
				Attributes: scorecard.RuleSchema(),
			},
		},
	}
}

func querySchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"combinator": schema.StringAttribute{
			MarkdownDescription: "The combinator of the query.",
			Required:            true,
			Validators: []validator.String{
				stringvalidator.OneOf("and", "or"),
			},
		},
		"conditions": schema.ListAttribute{
			MarkdownDescription: "The conditions of the query. Each condition object should be encoded to a string.",
			Required:            true,
			ElementType:         types.StringType,
			Validators: []validator.List{
				listvalidator.SizeAtLeast(1),
			},
		},
	}
}

func (r *ScorecardGroupResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: resourceMarkdownDescription,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
			},
			"identifier": schema.StringAttribute{
				MarkdownDescription: "A unique identifier for the scorecard group.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"title": schema.StringAttribute{
				MarkdownDescription: "The title of the scorecard group (applied to all member scorecards).",
				Required:            true,
			},
			"levels": schema.ListNestedAttribute{
				MarkdownDescription: "The available levels of the scorecard group, shared by all members.",
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: scorecard.LevelSchema(),
				},
			},
			"group_properties": schema.StringAttribute{
				MarkdownDescription: "Additional `_scorecard_group` blueprint properties applied to the scorecard group entity, as a JSON encoded string. Property keys must match custom properties you added to the `_scorecard_group` blueprint.",
				Optional:            true,
			},
			"scorecard_properties": schema.StringAttribute{
				MarkdownDescription: "Additional `_scorecard` blueprint properties applied to every member scorecard in the group, as a JSON encoded string. Property keys must match custom properties you added to the `_scorecard` blueprint.",
				Optional:            true,
			},
			"group_relations": schema.StringAttribute{
				MarkdownDescription: "Additional `_scorecard_group` blueprint relations applied to the scorecard group entity, as a JSON encoded string. Relation values can be a string, an array of strings, or `null` to clear a relation.",
				Optional:            true,
			},
			"scorecard_relations": schema.StringAttribute{
				MarkdownDescription: "Additional `_scorecard` blueprint relations applied to every member scorecard in the group, as a JSON encoded string. Relation values can be a string, an array of strings, or `null` to clear a relation. The `group` relation is managed by Port and cannot be set here.",
				Optional:            true,
			},
			"blueprints": schema.SetAttribute{
				MarkdownDescription: "Catalog blueprint identifiers that share the same rules (and optional filters). Use this for shared-rules mode. Conflicts with `scorecards`. Port checks that your credentials can manage scorecard groups for every identifier (see Catalog blueprint permissions in the resource documentation).",
				Optional:            true,
				ElementType:         types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ConflictsWith(path.MatchRoot("scorecards")),
					setvalidator.AlsoRequires(path.MatchRoot("rules")),
				},
			},
			"rules": schema.ListNestedAttribute{
				MarkdownDescription: "The rules applied to every blueprint in shared-rules mode. Conflicts with `scorecards`.",
				Optional:            true,
				Validators: []validator.List{
					listvalidator.ConflictsWith(path.MatchRoot("scorecards")),
					listvalidator.AlsoRequires(path.MatchRoot("blueprints")),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: scorecard.RuleSchema(),
				},
			},
			"filters": schema.MapNestedAttribute{
				MarkdownDescription: "Optional filters per blueprint in shared-rules mode, keyed by blueprint identifier. Conflicts with `scorecards`.",
				Optional:            true,
				Validators: []validator.Map{
					mapvalidator.ConflictsWith(path.MatchRoot("scorecards")),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: querySchema(),
				},
			},
			"scorecards": schema.MapNestedAttribute{
				MarkdownDescription: "Map of catalog blueprint identifier to member scorecard filter/rules. Use this for per-blueprint mode. Conflicts with `blueprints`, `rules`, and `filters`. Port checks that your credentials can manage scorecard groups for every map key (see Catalog blueprint permissions in the resource documentation).",
				Optional:            true,
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.ConflictsWith(
						path.MatchRoot("blueprints"),
						path.MatchRoot("rules"),
						path.MatchRoot("filters"),
					),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: memberSpecSchema(),
				},
			},
			"convert_from_scorecard": schema.StringAttribute{
				MarkdownDescription: "The identifier of an existing standalone scorecard to convert into this scorecard group. Only used on create: the provider calls the [create a scorecard group from an existing scorecard](https://docs.port.io/api-reference/create-a-scorecard-group-from-an-existing-scorecard/) API instead of the regular create API. The source scorecard keeps its identifier and rule results. The blueprint of the source scorecard must be in `blueprints` or be a key of `scorecards`. Changing or removing this value after create has no effect on Port.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "The creation date of the scorecard group.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_by": schema.StringAttribute{
				MarkdownDescription: "The creator of the scorecard group.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "The last update date of the scorecard group.",
				Computed:            true,
			},
			"updated_by": schema.StringAttribute{
				MarkdownDescription: "The last updater of the scorecard group.",
				Computed:            true,
			},
		},
	}
}

func (r *ScorecardGroupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	betaFeaturesEnabledEnv := os.Getenv("PORT_BETA_FEATURES_ENABLED")
	if betaFeaturesEnabledEnv != "true" {
		resp.Diagnostics.AddError("Beta features are not enabled", "Scorecard group resource is currently in beta and is subject to change in future versions. Use it by setting the Environment Variable PORT_BETA_FEATURES_ENABLED=true.")
		return
	}
}

var resourceMarkdownDescription = `
# Scorecard Group

This resource allows you to manage a scorecard group that creates scorecards across multiple blueprints.

~> **WARNING**
The scorecard group resource is currently in beta and is subject to change in future versions.
Use it by setting the Environment Variable ` + "`PORT_BETA_FEATURES_ENABLED=true`" + `.
If this Environment Variable isn't specified, you won't be able to use the resource.

~> **Note:** Scorecard groups are currently protected by the ` + "`SCORECARD_GROUPS`" + ` organization feature flag and are not available in all Port organizations. If you need access, contact your Port account team.

A scorecard group can be configured in one of two modes:


- **Shared rules mode** — set ` + "`blueprints`" + `, ` + "`rules`" + `, and optionally ` + "`filters`" + ` to apply the same rules to multiple blueprints.
- **Per-blueprint mode** — set ` + "`scorecards`" + ` to define different filter/rules per blueprint.

See [manage scorecard groups](https://docs.port.io/governance/standards-and-compliance/manage-scorecard-groups) and the [scorecards overview](https://docs.port.io/governance/standards-and-compliance/overview).

## Catalog blueprint permissions

Port enforces catalog RBAC on scorecard group writes. Your Port credentials need either the organization-wide ` + "`create:blueprints`" + ` scope or a per-blueprint ` + "`update:blueprints`" + ` scope for **every catalog blueprint** in the group:

- **Create** (including ` + "`convert_from_scorecard`" + `): scopes on all blueprint identifiers in ` + "`blueprints`" + ` or every key of ` + "`scorecards`" + `.
- **Update**: scopes on those identifiers **plus** every blueprint that is already a member of the group, even if you remove a blueprint from the planned configuration. Shrinking a multi-blueprint group to one blueprint disbands the group (see below).
- **Delete**: scopes on every current member blueprint.

The first scorecard group create in an organization also provisions the ` + "`_scorecard_group`" + ` blueprint, adds the ` + "`group`" + ` relation on ` + "`_scorecard`" + `, and enables the ` + "`SCORECARD_GROUPS`" + ` feature flag. That one-time setup still requires ` + "`create:blueprints`" + ` in addition to the per-blueprint checks above.

If Port rejects a request with ` + "`missing_permissions`" + `, the error lists the blueprint identifiers your credentials cannot manage.

` + "`scorecard_properties`" + ` sets ` + "`_scorecard`" + ` blueprint property values on every member scorecard in the group. ` + "`group_properties`" + ` sets ` + "`_scorecard_group`" + ` blueprint property values on the group entity. ` + "`scorecard_relations`" + ` and ` + "`group_relations`" + ` set relations on member scorecards and the group entity respectively. Each rule also accepts optional ` + "`properties`" + ` and ` + "`relations`" + ` for custom ` + "`_rule`" + ` blueprint fields. Define the property and relation schema on the system blueprints first (for example with ` + "`port_system_blueprint`" + `), then reference those keys in ` + "`jsonencode({...})`" + `. Use ` + "`depends_on`" + ` so the scorecard group is created only after the blueprint schema exists.

## Convert an existing scorecard into a group

Set ` + "`convert_from_scorecard`" + ` to the identifier of a standalone scorecard to convert it into a scorecard group on create. Port keeps the identifier and rule results of the source scorecard, and creates the scorecards for the other blueprints as ` + "`{blueprint}_{group identifier}`" + `. Include the blueprint of the source scorecard in ` + "`blueprints`" + ` or ` + "`scorecards`" + `. Before you apply, replace the old ` + "`port_scorecard`" + ` resource with a ` + "`removed`" + ` block with ` + "`destroy = false`" + ` (or run ` + "`terraform state rm`" + `). If the plan shows that the old scorecard will be destroyed, do not apply: Terraform deletes the scorecard before the group can convert it. See the [migration guide](../guides/migrate-scorecard-to-scorecard-group.md) for the full procedure.

## Groups that shrink to one blueprint

~> **Note:** When an update shrinks a group that has two or more blueprints to one blueprint, Port disbands the group. The remaining scorecard becomes a standalone scorecard and keeps its rules and results. Terraform then removes the ` + "`port_scorecard_group`" + ` resource from the state and shows a warning. To manage the remaining scorecard, import it with ` + "`terraform import port_scorecard.<name> <blueprint>:<scorecard identifier>`" + `. A group that was created with one blueprint is not disbanded.

## Example Usage (shared rules)

` + "```hcl" + `

resource "port_system_blueprint" "scorecard_group" {
  identifier = "_scorecard_group"
  properties = {
    string_props = {
      category = {
        type  = "string"
        title = "Category"
      }
    }
  }
  relations = {
    owning_team = {
      title  = "Owning Team"
      target = "_team"
    }
  }
}

resource "port_system_blueprint" "scorecard" {
  identifier = "_scorecard"
  properties = {
    string_props = {
      owner = {
        type  = "string"
        title = "Owner"
      }
    }
    number_props = {
      priority = {
        type  = "number"
        title = "Priority"
      }
    }
  }
  relations = {
    owner_team = {
      title  = "Owner Team"
      target = "_team"
    }
  }
}

resource "port_system_blueprint" "rule" {
  identifier = "_rule"
  properties = {
    number_props = {
      sla = {
        type  = "number"
        title = "SLA"
      }
    }
  }
  relations = {
    owner = {
      title  = "Owner"
      target = "_team"
    }
  }
}

resource "port_scorecard_group" "readiness" {
  identifier = "production-readiness"
  title      = "Production Readiness"
  blueprints = [
    port_blueprint.microservice.identifier,
    port_blueprint.database.identifier,
  ]
  group_properties = jsonencode({
    category = "governance"
  })
  group_relations = jsonencode({
    owning_team = "platform-team"
  })
  scorecard_properties = jsonencode({
    owner    = "platform-team"
    priority = 1
  })
  scorecard_relations = jsonencode({
    owner_team = "platform-team"
  })
  rules = [{
    identifier = "has-owner"
    title      = "Has Owner"
    level      = "Gold"
    properties = jsonencode({
      sla = 2
    })
    relations = jsonencode({
      owner = "platform-team"
    })
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "$team"
        operator = "isNotEmpty"
      })]
    }
  }]
  filters = {
    (port_blueprint.microservice.identifier) = {
      combinator = "and"
      conditions = [jsonencode({
        property = "environment"
        operator = "="
        value    = "production"
      })]
    }
    (port_blueprint.database.identifier) = {
      combinator = "and"
      conditions = [jsonencode({
        property = "environment"
        operator = "="
        value    = "production"
      })]
    }
  }
  depends_on = [
    port_system_blueprint.scorecard_group,
    port_system_blueprint.scorecard,
    port_system_blueprint.rule,
  ]
}

` + "```" + `

## Example Usage (per blueprint)

` + "```hcl" + `

resource "port_system_blueprint" "scorecard_group" {
  identifier = "_scorecard_group"
  properties = {
    string_props = {
      category = {
        type  = "string"
        title = "Category"
      }
    }
  }
  relations = {
    owning_team = {
      title  = "Owning Team"
      target = "_team"
    }
  }
}

resource "port_system_blueprint" "scorecard" {
  identifier = "_scorecard"
  properties = {
    string_props = {
      owner = {
        type  = "string"
        title = "Owner"
      }
    }
  }
  relations = {
    owner_team = {
      title  = "Owner Team"
      target = "_team"
    }
  }
}

resource "port_scorecard_group" "readiness" {
  identifier = "production-readiness"
  title      = "Production Readiness"
  group_properties = jsonencode({
    category = "governance"
  })
  group_relations = jsonencode({
    owning_team = "platform-team"
  })
  scorecard_properties = jsonencode({
    owner = "platform-team"
  })
  scorecard_relations = jsonencode({
    owner_team = "platform-team"
  })
  scorecards = {
    (port_blueprint.microservice.identifier) = {
      filter = {
        combinator = "and"
        conditions = [jsonencode({
          property = "environment"
          operator = "="
          value    = "staging"
        })]
      }
      rules = [{
        identifier = "staging-environment"
        title      = "Staging Environment"
        level      = "Gold"
        query = {
          combinator = "and"
          conditions = [jsonencode({
            property = "environment"
            operator = "="
            value    = "staging"
          })]
        }
      }]
    }
    (port_blueprint.database.identifier) = {
      filter = {
        combinator = "and"
        conditions = [jsonencode({
          property = "environment"
          operator = "="
          value    = "production"
        })]
      }
      rules = [{
        identifier = "production-environment"
        title      = "Production Environment"
        level      = "Gold"
        query = {
          combinator = "and"
          conditions = [jsonencode({
            property = "environment"
            operator = "="
            value    = "production"
          })]
        }
      }]
    }
  }
  depends_on = [
    port_system_blueprint.scorecard_group,
    port_system_blueprint.scorecard,
  ]
}

` + "```"
