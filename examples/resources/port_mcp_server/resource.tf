resource "port_mcp_server" "example" {
  identifier  = "example-mcp-server"
  url         = "https://mcp.example.com/mcp"
  title       = "Example MCP server"
  description = "Tools from an example MCP server."
  exposed     = false
}
