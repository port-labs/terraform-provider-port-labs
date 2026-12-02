terraform {
  required_providers {
    port = {
      source  = "port-labs/port-labs"
      version = "~> 2"
    }
  }
}

# Set PORT_CLIENT_ID, PORT_CLIENT_SECRET, and PORT_BETA_FEATURES_ENABLED=true before you run Terraform.
provider "port" {}

resource "port_blueprint" "microservice" {
  title      = "Microservice"
  icon       = "Microservice"
  identifier = "examples-sc-migration-svc"
  properties = {
    string_props = {
      author = {
        type  = "string"
        title = "Author"
      }
    }
  }
}

resource "port_blueprint" "database" {
  title      = "Database"
  icon       = "Database"
  identifier = "examples-sc-migration-db"
  properties = {
    string_props = {
      author = {
        type  = "string"
        title = "Author"
      }
    }
  }
}

# Step 1 (before migration): the standalone scorecard was managed like this.
#
# resource "port_scorecard" "readiness" {
#   identifier = "production-readiness"
#   title      = "Production Readiness"
#   blueprint  = port_blueprint.microservice.identifier
#   rules = [...]
# }
#
# Step 2: remove the port_scorecard block above and remove it from the state
# without deleting it in Port:
#
#   terraform state rm port_scorecard.readiness
#
# Step 3: add the scorecard group below and run terraform apply. Port keeps the
# identifier and rule results of "production-readiness" and creates the scorecard
# for the database blueprint as "examples-sc-migration-db_production-readiness".
resource "port_scorecard_group" "readiness" {
  identifier             = "production-readiness"
  title                  = "Production Readiness"
  convert_from_scorecard = "production-readiness"
  blueprints = [
    port_blueprint.microservice.identifier,
    port_blueprint.database.identifier,
  ]
  rules = [{
    identifier = "has-author"
    title      = "Has Author"
    level      = "Gold"
    query = {
      combinator = "and"
      conditions = [jsonencode({
        property = "author"
        operator = "isNotEmpty"
      })]
    }
  }]
}
