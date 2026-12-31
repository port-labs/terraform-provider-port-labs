# Create this folder in Port before applying the page.
resource "port_page" "example" {
  identifier = "example-nested-page"
  type       = "dashboard"
  title      = "Nested dashboard"
  parent     = "existing-folder"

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
