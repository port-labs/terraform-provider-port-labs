resource "port_workflow" "example_branching" {
  identifier = "example-branching-workflow"
  title      = "Example branching workflow"

  node {
    identifier = "trigger"

    event_trigger {
      type                 = "ENTITY_CREATED"
      blueprint_identifier = "example-service"
    }
  }

  node {
    identifier = "check"
    title      = "Is it critical?"

    condition {
      outlets {
        identifier = "critical"
        expression = ".outputs.trigger.entity.properties.tier == \"critical\""
      }
      outlets {
        identifier = "standard"
        expression = ".outputs.trigger.entity.properties.tier == \"standard\""
      }
    }
  }

  node {
    identifier = "page"
    title      = "Notify the on-call"

    kafka {
      payload = jsonencode({ severity = "high" })
    }
  }

  node {
    identifier = "log"
    title      = "Log the entity"

    kafka {
      payload = jsonencode({ severity = "low" })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "check"
  }

  connections {
    source_identifier        = "check"
    source_outlet_identifier = "critical"
    target_identifier        = "page"
  }

  connections {
    source_identifier        = "check"
    source_outlet_identifier = "standard"
    target_identifier        = "log"
  }

  connections {
    source_identifier = "check"
    fallback          = true
    target_identifier = "log"
  }
}
