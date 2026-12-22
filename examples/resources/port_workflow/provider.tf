terraform {
  required_providers {
    port = {
      source  = "port-labs/port-labs"
      version = "~> 2"
    }
  }
}
provider "port" {
  # Admin or machine credentials are required when Terraform adds or changes workflow
  # nodes that reference organization secrets (for example {{ .secrets.NAME }} in a webhook).
  client_id = "" # or set the environment variable PORT_CLIENT_ID
  secret    = "" # or set the environment variable PORT_CLIENT_SECRET
  base_url  = "https://api.getport.io"
}
