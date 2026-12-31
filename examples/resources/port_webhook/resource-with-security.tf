# The secret is write-only: Terraform sends it but never stores it in state.
# Increment secret_wo_version to send a new secret.
resource "port_webhook" "example" {
  identifier = "example-webhook"
  title      = "Example webhook"

  mappings = [{
    blueprint = "example-service"
    entity = {
      identifier = ".body.service.name"
      title      = ".body.service.title"
    }
  }]

  security = {
    signature_header_name   = "X-Hub-Signature-256"
    signature_algorithm     = "sha256"
    signature_prefix        = "sha256="
    request_identifier_path = ".body.delivery_id"
    secret_wo               = "replace-with-the-shared-secret"
    secret_wo_version       = 1
  }
}
