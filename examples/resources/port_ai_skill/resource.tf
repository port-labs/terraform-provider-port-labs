resource "port_ai_skill" "example" {
  identifier  = "example-skill"
  name        = "example-skill"
  description = "Greets people in a friendly way. Use it when someone says hello."

  instructions = <<-EOT
    # Example skill

    Greet the person by name and ask how you can help.
  EOT
}
