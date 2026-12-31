# Import an existing Port-created home page before managing its fields.
import {
  to = port_page.example
  id = "$home"
}

resource "port_page" "example" {
  identifier = "$home"
  type       = "home"
  title      = "Home"

  # The first apply after import records title in managed_fields. force is needed only
  # when Port already holds a different title and this configuration should replace it.
  force = true
}
