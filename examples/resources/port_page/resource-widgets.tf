resource "port_page" "example" {
  identifier = "example-widget-page"
  type       = "dashboard"
  title      = "Team dashboard"

  widgets = [
    jsonencode({
      id   = "dashboardWidget"
      type = "dashboard-widget"
      layout = [{
        height  = 400
        columns = [{ id = "welcome", size = 12 }]
      }]
      widgets = [{
        id       = "welcome"
        type     = "markdown"
        title    = "Welcome"
        source   = "custom"
        markdown = "Welcome to the team dashboard."
      }]
    })
  ]
}
