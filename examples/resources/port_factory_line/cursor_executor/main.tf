resource "port_factory_line" "cursor_build" {
  identifier = "cursor-build"
  title      = "Cursor build"

  stage {
    identifier   = "implement"
    executor     = "cursor_managed_agent"
    instructions = "Implement the work item and report via report_work_item."
    timeout      = "2h"

    cursor_managed_agent {
      repository = "https://github.com/org/repo"
      ref        = "main"
      execution_identity = jsonencode({
        type       = "service_account"
        identifier = "bot@serviceaccounts.getport.io"
      })
    }
  }
}