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
        "id"           = "deploymentsOverTime"
        "type"         = "multi-line-chart"
        "title"        = "Deployments per day"
        "icon"         = "LineChart"
        "timeInterval" = "day"
        "timeRange"    = { "preset" = "lastMonth" }
        "xAxisTitle"   = "Day"
        "yAxisTitle"   = "Deployments"
        "lines" = [
          {
            "title"         = "Production deployments for Backend API"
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