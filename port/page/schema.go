package page

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func PageSchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed: true,
		},
		"identifier": schema.StringAttribute{
			Description: "The Identifier of the page",
			Required:    true,
		},
		"type": schema.StringAttribute{
			Description: "The type of the page, can be one of \"blueprint-entities\", \"dashboard\", \"home\" or \"entity\"",
			Required:    true,
			Validators: []validator.String{
				stringvalidator.OneOf(
					"blueprint-entities",
					"dashboard",
					"home",
					"entity",
				),
			},
		},
		"parent": schema.StringAttribute{
			Description: "The identifier of the folder in which the page is in, default is the root of the sidebar",
			Optional:    true,
		},
		"after": schema.StringAttribute{
			Description: "The identifier of the page/folder after which the page should be placed",
			Optional:    true,
		},
		"icon": schema.StringAttribute{
			Description: "The icon of the page",
			Optional:    true,
		},
		"title": schema.StringAttribute{
			Description: "The title of the page",
			Optional:    true,
		},
		"locked": schema.BoolAttribute{
			Description: "Whether the page is locked, if true, viewers will not be able to edit the page widgets and filters",
			Optional:    true,
		},
		"blueprint": schema.StringAttribute{
			Description: "The blueprint for which the page is created, relevant for pages of type \"blueprint-entities\" and \"entity\"",
			Optional:    true,
		},
		"widgets": schema.ListAttribute{
			MarkdownDescription: "The widgets of the page. Each element is a JSON-encoded widget object. Time-series chart widgets (`line-chart`, `multi-line-chart`, and `entities-number-chart` when aggregating over time) send their `dataset` to Port's aggregate-over-time API, which accepts entities query v2 rules such as relation-path filters (`operator` `matchAny` with a `property` object containing `path` and optional `fromBlueprint`).",
			Optional:            true,
			ElementType:         types.StringType,
		},
		"page_filters": schema.ListAttribute{
			Description: "The page filters. Each filter is a JSON object with 'identifier' (string), 'title' (string), and 'query' (object with 'combinator' and 'rules' array). The rules array can contain any filter type.",
			Optional:    true,
			ElementType: types.StringType,
		},
		"page_filter_presets": schema.ListAttribute{
			Description: "The page filter presets. Each preset is a JSON object with 'identifier' (string), 'title' (string), and 'filters' (array of page filters). Each filter has 'identifier', 'title', and 'query' (object with 'combinator' and 'rules' array). Preset identifiers must be unique on the page, and filter identifiers must be unique within a preset. Contextual filters are not allowed in presets.",
			Optional:    true,
			ElementType: types.StringType,
		},
		"page_date_filter": schema.StringAttribute{
			Description: "The date range filter of the page, as a JSON object with a 'range' object. The 'range' has a 'type' that is one of 'quickRange' (with 'quickRange': 'today', 'yesterday', '7d', '30d', '3m', '6m' or '12m'), 'fixed' (with 'from' and 'to' dates in YYYY-MM-DD format), 'since' (with a 'from' date), 'last' or 'next' (with 'amount', 'unit' of 'day', 'week', 'month' or 'quarter', and an optional 'offset'), or 'periodToDate' (with 'period' of 'day', 'week', 'month', 'quarter' or 'year'). On entity pages, the filter applies to all entities of the blueprint. Widgets choose which date property is filtered with their 'dashboardDateProperty' setting.",
			Optional:    true,
		},
		"display_page_date_filter": schema.BoolAttribute{
			Description: "Whether the page date filter control is shown to viewers. When omitted, Port defaults to showing the date filter.",
			Optional:    true,
		},
		"created_at": schema.StringAttribute{
			MarkdownDescription: "The creation date of the page",
			Computed:            true,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"created_by": schema.StringAttribute{
			MarkdownDescription: "The creator of the page",
			Computed:            true,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"updated_at": schema.StringAttribute{
			MarkdownDescription: "The last update date of the page",
			Computed:            true,
		},
		"updated_by": schema.StringAttribute{
			MarkdownDescription: "The last updater of the page",
			Computed:            true,
		},
		"description": schema.StringAttribute{
			MarkdownDescription: "The page description",
			Optional:            true,
		},
	}
}

func (r *PageResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: PageResourceMarkdownDescription,
		Attributes:          PageSchema(),
	}
}

var PageResourceMarkdownDescription = `

# Page resource

A full list of the available page types and their identifiers can be found [here](https://docs.getport.io/customize-pages-dashboards-and-plugins/page/catalog-page).

Widget type identifiers are divided by type: [Data widgets](https://docs.port.io/customize-pages-dashboards-and-plugins/dashboards/data-widgets#widget-type-identifiers-terraform), [Custom widgets](https://docs.port.io/customize-pages-dashboards-and-plugins/dashboards/custom-widgets#widget-type-identifiers-terraform), and [Personal widgets](https://docs.port.io/customize-pages-dashboards-and-plugins/dashboards/personal-widgets#widget-type-identifiers-terraform).

## Example Usage

### Blueprint Entities Page

` + "```hcl" + `

resource "port_page" "microservice_blueprint_page" {
  identifier            = "microservice_blueprint_page"
  title                 = "Microservices"
  type                  = "blueprint-entities"
  icon                  = "Microservice"
  blueprint             = port_blueprint.base_blueprint.identifier
  widgets               = [
    jsonencode(
      {
        "id" : "microservice-table-entities",
        "type" : "table-entities-explorer",
        "blueprint": port_blueprint.base_blueprint.identifier,
        "dataset" : {
          "combinator" : "and",
          "rules" : [
          ]
        }
      }
    )
  ]
}

` + "```" + `

### Dashboard Page

` + "```hcl" + `

resource "port_page" "microservice_dashboard_page" {
  identifier            = "microservice_dashboard_page"
  title                 = "Microservices"
  icon                  = "GitHub"
  type                  = "dashboard"
  widgets               = [
    jsonencode(
      {
        "id" : "dashboardWidget",
        "layout" : [
          {
            "height" : 400,
            "columns" : [
              {
                "id" : "microserviceGuide",
                "size" : 12
              }
            ]
          }
        ],
        "type" : "dashboard-widget",
        "widgets" : [
          {
            "title" : "Microservices Guide",
            "icon" : "BlankPage",
            "markdown" : "# This is the new Microservice Dashboard",
            "type" : "markdown",
            "description" : "",
            "id" : "microserviceGuide"
          }
        ],
      }
    )
  ]
}

` + "```" + `

### Dashboard Page with filter presets

Named groups of page filters that users can apply together. Each preset contains the same filter objects used in ` + "`page_filters`" + `.

` + "```hcl" + `

resource "port_page" "microservice_dashboard_page" {
  identifier = "microservice_dashboard_page"
  title      = "Microservices"
  icon       = "GitHub"
  type       = "dashboard"
  page_filter_presets = [
    jsonencode(
      {
        "identifier" : "ruby-services",
        "title" : "Ruby services",
        "filters" : [
          {
            "identifier" : "language-ruby",
            "title" : "Language is Ruby",
            "query" : {
              "combinator" : "and",
              "rules" : [
                {
                  "property" : "language",
                  "operator" : "=",
                  "value" : "Ruby"
                }
              ],
              "blueprint" : port_blueprint.base_blueprint.identifier
            }
          }
        ]
      }
    )
  ]
  widgets = [
    jsonencode(
      {
        "id" : "dashboardWidget",
        "layout" : [
          {
            "height" : 400,
            "columns" : [
              {
                "id" : "microserviceGuide",
                "size" : 12
              }
            ]
          }
        ],
        "type" : "dashboard-widget",
        "widgets" : [
          {
            "title" : "Microservices Guide",
            "icon" : "BlankPage",
            "markdown" : "# This is the new Microservice Dashboard",
            "type" : "markdown",
            "description" : "",
            "id" : "microserviceGuide"
          }
        ],
      }
    )
  ]
}

` + "```" + `

### Dashboard Page with a date filter

Set the date range that the page opens with. ` + "`page_date_filter`" + ` is a JSON object with a ` + "`range`" + `. Use a relative range (such as ` + "`quickRange`" + ` or ` + "`last`" + `) so the dashboard stays current. Widgets that support it choose which date property is filtered with ` + "`dashboardDateProperty`" + `.

` + "```hcl" + `

resource "port_page" "microservice_dashboard_page" {
  identifier = "microservice_dashboard_page"
  title      = "Microservices"
  icon       = "GitHub"
  type       = "dashboard"
  display_page_date_filter = false
  page_date_filter = jsonencode(
    {
      "range" : {
        "type" : "quickRange",
        "quickRange" : "30d"
      }
    }
  )
  widgets = [
    jsonencode(
      {
        "id" : "dashboardWidget",
        "layout" : [
          {
            "height" : 400,
            "columns" : [
              {
                "id" : "microserviceTable",
                "size" : 12
              }
            ]
          }
        ],
        "type" : "dashboard-widget",
        "widgets" : [
          {
            "id" : "microserviceTable",
            "type" : "table-entities-explorer",
            "title" : "Microservices",
            "blueprint" : port_blueprint.base_blueprint.identifier,
            "dashboardDateProperty" : "$updatedAt",
            "dataset" : {
              "combinator" : "and",
              "rules" : []
            }
          }
        ]
      }
    )
  ]
}

` + "```" + `

Other range types: ` + "`{ \"type\": \"fixed\", \"from\": \"2026-01-01\", \"to\": \"2026-03-31\" }`" + `, ` + "`{ \"type\": \"since\", \"from\": \"2026-01-01\" }`" + `, ` + "`{ \"type\": \"last\", \"amount\": 2, \"unit\": \"week\", \"offset\": 1 }`" + `, ` + "`{ \"type\": \"next\", \"amount\": 1, \"unit\": \"month\" }`" + ` and ` + "`{ \"type\": \"periodToDate\", \"period\": \"quarter\" }`" + `.

### Entity Page

Customize the [entity page](https://docs.getport.io/customize-pages-dashboards-and-plugins/page/entity-page) template for a blueprint.
Entity pages are auto-created when a blueprint is created (identifier: ` + "`<blueprint>Entity`" + `).
The provider does not call the create page API for entity pages; it updates the existing page instead.
If the entity page does not exist yet, import it before applying:

` + "```" + `
terraform import port_page.microservice_entity_page microserviceEntity
` + "```" + `

When the blueprint is managed in the same Terraform configuration, you can apply the entity page resource directly after the blueprint is created.

~> **Use static widget IDs with Terraform**
When managing entity pages across multiple organizations or environments with Terraform, use the static widget IDs ` + "`entityPageGrouper`, `overviewDashboard`, and `entityDetails`" + ` exactly as shown in the example below.
Do not copy widget IDs from a UI-exported page JSON. Port generates those IDs per organization. Using them in a different organization or environment causes silent no-op updates: Terraform reports a successful apply, but the page layout does not change.

` + "```hcl" + `

resource "port_page" "microservice_entity_page" {
  identifier = "microserviceEntity"
  title      = "Microservices"
  icon       = "Microservice"
  type       = "entity"
  blueprint  = port_blueprint.base_blueprint.identifier
  page_filters = [
    jsonencode(
      {
        "identifier" : "fac6b5aa-272c-4a20-9635-add07d097bb9",
        "title" : "Entity Creation Date is in the past 30 days",
        "query" : {
          "combinator" : "and",
          "rules" : [
            {
              "property" : "$createdAt",
              "operator" : "between",
              "value" : {
                "preset" : "lastMonth"
              }
            }
          ],
          "blueprint" : "dashboard-filters-meta-blueprint"
        }
      }
    )
  ],
  widgets = [
    jsonencode(
      {
        "id" : "entityPageGrouper",
        "type" : "grouper",
        "displayMode" : "tabs",
        "activeGroupUrlParam" : "activeTab",
        "groupsOrder" : [
          "Overview",
          "Related Entities",
          "Runs",
          "Audit Log",
        ],
        "groups" : [
          {
            "title" : "Overview",
            "widgets" : [
              {
                "id" : "overviewDashboard",
                "type" : "dashboard-widget",
                "layout" : [
                  {
                    "height" : 400,
                    "columns" : [
                      {
                        "id" : "entityDetails",
                        "size" : 12
                      }
                    ]
                  }
                ],
                "widgets" : [
                  {
                    "id" : "entityDetails",
                    "type" : "entity-info",
                    "title" : "Details",
                    "blueprint" : "{{blueprint}}",
                    "entity" : "{{url.identifier}}"
                  }
                ]
              }
            ]
          },
          {
            "title" : "Related Entities",
            "widgets" : [
              {
                "id" : "relatedEntitiesGrouper",
                "type" : "grouper",
                "title" : "Related Entities",
                "displayMode" : "switch",
                "groups" : [
                  {
                    "title" : "Table",
                    "icon" : "Table",
                    "widgets" : [
                      {
                        "id" : "relatedTable",
                        "type" : "table-entities-explorer-by-direction"
                      }
                    ]
                  },
                  {
                    "title" : "Graph",
                    "icon" : "Relation",
                    "widgets" : [
                      {
                        "id" : "relatedGraph",
                        "type" : "graph-entities-explorer",
                        "hiddenBlueprints" : [],
                        "dataset" : {
                          "combinator" : "or",
                          "rules" : [
                            {
                              "operator" : "relatedTo",
                              "value" : "{{url.identifier}}",
                              "blueprint" : "{{blueprint}}"
                            },
                            {
                              "combinator" : "and",
                              "rules" : [
                                {
                                  "operator" : "=",
                                  "value" : "{{url.identifier}}",
                                  "property" : "$identifier"
                                },
                                {
                                  "operator" : "=",
                                  "value" : "{{blueprint}}",
                                  "property" : "$blueprint"
                                }
                              ]
                            }
                          ]
                        }
                      }
                    ]
                  }
                ]
              }
            ]
          },
          {
            "title" : "Runs",
            "widgets" : [
              {
                "id" : "runsTable",
                "type" : "runs-table",
                "title" : "Run Log",
                "query" : {
                  "entity" : "{{url.identifier}}",
                  "blueprint" : "{{blueprint}}"
                }
              }
            ]
          },
          {
            "title" : "Audit Log",
            "widgets" : [
              {
                "id" : "auditLogTable",
                "type" : "table-audit-log",
                "query" : {
                  "entity" : "{{url.identifier}}",
                  "blueprint" : "{{blueprint}}"
                }
              }
            ]
          }
        ]
      }
    )
  ]
}

` + "```" + `

### Page with parent

Create a page inside a folder.

` + "```hcl" + `

resource "port_page" "microservice_dashboard_page" {
  identifier            = "microservice_dashboard_page"
  title                 = "Microservices"
  icon                  = "GitHub"
  type                  = "dashboard"
  parent                = "microservices-folder"
  widgets               = [
    jsonencode(
      {
        "id" : "dashboardWidget",
        "layout" : [
          {
            "height" : 400,
            "columns" : [
              {
                "id" : "microserviceGuide",
                "size" : 12
              }
            ]
          }
        ],
        "type" : "dashboard-widget",
        "widgets" : [
          {
            "title" : "Microservices Guide",
            "icon" : "BlankPage",
            "markdown" : "# This is the new Microservice Dashboard",
            "type" : "markdown",
            "description" : "",
            "id" : "microserviceGuide"
          }
        ],
      }
    )
  ]
}

` + "```" + `


### Page with after

Create a page after another page.

` + "```hcl" + `

resource "port_page" "microservice_dashboard_page" {
  identifier            = "microservice_dashboard_page"
  title                 = "Microservices"
  icon                  = "GitHub"
  type                  = "dashboard"
  after                 = "microservices_entities_page"
  widgets               = [
    jsonencode(
      {
        "id" : "dashboardWidget",
        "layout" : [
          {
            "height" : 400,
            "columns" : [
              {
                "id" : "microserviceGuide",
                "size" : 12
              }
            ]
          }
        ],
        "type" : "dashboard-widget",
        "widgets" : [
          {
            "title" : "Microservices Guide",
            "icon" : "BlankPage",
            "markdown" : "# This is the new Microservice Dashboard",
            "type" : "markdown",
            "description" : "",
            "id" : "microserviceGuide"
          }
        ],
      }
    )
  ]
}

` + "```" + `

### Multi-line chart with relation-path dataset filter

` + "`line-chart`" + `, ` + "`multi-line-chart`" + `, and time-based ` + "`entities-number-chart`" + ` widgets use the widget ` + "`dataset`" + ` when calling Port's aggregate-over-time API. The dataset supports entities query v2, including relation-path rules that filter the aggregated blueprint by related entities.

` + "```hcl" + `

resource "port_blueprint" "service" {
  identifier  = "service"
  title       = "Service"
  icon        = "Terraform"
  description = ""
}

resource "port_blueprint" "deployment" {
  identifier  = "deployment"
  title       = "Deployment"
  icon        = "Terraform"
  description = ""
  properties = {
    string_props = {
      environment = {
        title = "Environment"
      }
    }
  }
  relations = {
    service = {
      title  = "Service"
      target = port_blueprint.service.identifier
    }
  }
}

resource "port_entity" "example_service" {
  identifier = "backend_api"
  title      = "Backend API"
  blueprint  = port_blueprint.service.identifier
}

resource "port_page" "deployments_per_day_by_service" {
  identifier = "deployments_per_day_by_service"
  title      = "Deployments per day"
  icon       = "LineChart"
  type       = "dashboard"
  widgets = [
    jsonencode(
      {
        "id"            = "deploymentsOverTime"
        "type"          = "multi-line-chart"
        "title"         = "Deployments per day"
        "icon"          = "LineChart"
        "timeInterval"  = "day"
        "timeRange"     = { "preset" = "lastMonth" }
        "xAxisTitle"    = "Day"
        "yAxisTitle"    = "Deployments"
        "lines" = [
          {
            "title"         = "Production deployments"
            "chartType"     = "countEntities"
            "blueprint"     = port_blueprint.deployment.identifier
            "func"          = "count"
            "measureTimeBy" = "$createdAt"
            "dataset" = {
              "combinator" = "and"
              "rules" = [
                {
                  "operator" = "matchAny"
                  "property" = {
                    "path"          = ["service"]
                    "fromBlueprint" = port_blueprint.deployment.identifier
                  }
                  "value" = port_entity.example_service.identifier
                },
                {
                  "operator" = "="
                  "property" = "environment"
                  "value"    = "Production"
                }
              ]
            }
          }
        ]
      }
    )
  ]
}

` + "```" + `

### Home Page

` + "```hcl" + `

resource "port_page" "home_page" {
  identifier            = "$home"
  title                 = "Home"
  type                  = "home"
  widgets               = [
    jsonencode(
      {
        "type" : "dashboard-widget",
        "id" : "azkLJD6wLk6nJSvA",
        "layout" : [
          {
            "columns" : [
              {
                "id" : "markdown",
                "size" : 6
              },
              {
                "id" : "overview",
                "size" : 6
              },
            ],
            "height" : 648
          }
        ],
        "widgets" : [
          {
            "type" : "markdown",
            "markdown" : "## Welcome to your internal developer portal",
            "icon" : "port",
            "title" : "About developer Portal",
            "id" : "markdown"
          },
          {
            "type" : "iframe-widget",
            "id" : "overview",
            "title" : "Overview",
            "icon" : "Docs",
            "url" : "https://www.youtube.com/embed/ggXL2ZsPVQM?si=xj6XtV0faatoOhss",
            "urlType" : "public"
          }
        ]
      }
    )
  ]
}

` + "```" + `

The home page is a special page, which is created by default when you create a new organization.

- When deleting the home page resource using terraform, the home page will not be deleted from Port as it isn't deletable page, instead, the home page will be removed from the terraform state.
- Due to only having one home page you'll have to import the state of the home page manually.

` + "```" + `
terraform import port_page.home_page "\$home"
` + "```" + `

`
