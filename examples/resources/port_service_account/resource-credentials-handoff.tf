# The provider writes the client ID and the client secret to the organization secrets
# example_bot_client_id and example_bot_client_secret. Terraform cannot read them back:
# use them from Port, for example as {{ .secrets["example_bot_client_secret"] }} in a workflow.
resource "port_service_account" "example" {
  identifier              = "example-bot@serviceaccounts.getport.io"
  title                   = "Example bot"
  credentials_secret_name = "example_bot"
}
