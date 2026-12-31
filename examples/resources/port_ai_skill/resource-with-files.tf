resource "port_ai_skill" "example" {
  identifier    = "example-skill"
  name          = "example-skill"
  title         = "Example skill"
  description   = "Reviews pull requests against the team checklist. Use it before merging."
  license       = "Apache-2.0"
  compatibility = "Needs read access to the repository"
  allowed_tools = "Read Grep"
  teams         = ["example-team"]

  instructions = "Review the pull request and follow the checklist in references/CHECKLIST.md."

  # Read the content from disk with file("${path.module}/references/CHECKLIST.md") to keep it next to the configuration.
  files = [
    {
      path    = "references/CHECKLIST.md"
      content = "- Tests pass\n- Docs updated\n"
    },
  ]

  metadata = jsonencode({
    version = "1.0"
    author  = "platform"
  })

  expose_through_port_ai  = true
  expose_through_port_mcp = false
}
