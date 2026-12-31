resource "port_organization_secret" "example" {
  secret_name             = "example-secret"
  secret_value_wo         = "example-value"
  secret_value_wo_version = 1
  description             = "Token used by the example integration."
}
