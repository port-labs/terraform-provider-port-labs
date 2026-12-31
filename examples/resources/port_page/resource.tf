# Port requires title and widgets for a dashboard page: this is the minimum dashboard.
resource "port_page" "example" {
  identifier = "example-page"
  type       = "dashboard"
  title      = "Example page"

  widgets = [
    jsonencode({
      id     = "dashboardWidget"
      type   = "dashboard-widget"
      layout = [{ height = 400, columns = [{ id = "welcome", size = 12 }] }]
      widgets = [{
        id       = "welcome"
        type     = "markdown"
        title    = "Welcome"
        source   = "custom"
        markdown = "Hello"
      }]
    })
  ]
}
