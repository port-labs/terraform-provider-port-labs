# Organization secrets are referenced in workflow templates as {{ .secrets.<secret_name> }}.
# Only admin or machine Port credentials can add or change nodes that use those references.

resource "port_organization_secret" "ci_token" {
  secret_name  = "examples-ci-token"
  secret_value = "replace-me"
  description  = "Example token for authenticating outbound webhooks from a workflow"
}

resource "port_blueprint" "service" {
  identifier = "examples_workflow_webhook_secret_service"
  title      = "Example service"
  properties = {
    string_props = {
      name = {
        title = "Name"
      }
    }
  }
}

resource "port_workflow" "notify_on_change" {
  identifier = "examples-workflow-webhook-org-secret"
  title      = "Notify on service change"

  node {
    identifier = "trigger"
    title      = "Service updated"

    event_trigger {
      type                = "ENTITY_UPDATED"
      blueprint_identifier = port_blueprint.service.identifier
    }
  }

  node {
    identifier = "notify"

    webhook {
      url    = "https://ci.example.com/hooks/deploy"
      method = "POST"
      headers = {
        Authorization = format("Bearer {{ .secrets.%s }}", port_organization_secret.ci_token.secret_name)
      }
      body = jsonencode({
        service = "{{ .outputs.trigger.entity.identifier }}"
      })
    }
  }

  connections {
    source_identifier = "trigger"
    target_identifier = "notify"
  }
}