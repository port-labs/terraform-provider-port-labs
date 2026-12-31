terraform {
  required_providers {
    port = {
      source  = "port-labs/port-labs"
      version = "3.0.0-beta.1"
    }
  }
}

provider "port" {
  client_id     = var.port_client_id
  client_secret = var.port_client_secret
}

variable "port_client_id" {
  type      = string
  sensitive = true
}

variable "port_client_secret" {
  type      = string
  sensitive = true
}
