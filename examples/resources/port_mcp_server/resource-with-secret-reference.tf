resource "port_mcp_server" "example" {
  identifier = "example-mcp-server"
  url        = "https://mcp.example.com/mcp"

  headers = {
    Authorization = "Bearer {{ .secrets[\"EXAMPLE_TOKEN\"] }}"
  }

  allowed_tools = ["^read_.*"]
}
