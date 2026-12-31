resource "port_mcp_server" "example" {
  identifier = "example-mcp-server"
  url        = "https://mcp.example.com/mcp"

  oauth_config = {
    client_id     = "{{ .secrets[\"EXAMPLE_CLIENT_ID\"] }}"
    client_secret = "{{ .secrets[\"EXAMPLE_CLIENT_SECRET\"] }}"
    scope         = "read"
    grant_type    = "client_credentials"
  }
}
