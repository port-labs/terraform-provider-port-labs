package workflow

import (
	"fmt"
	"strings"
)

const secretNodesNonAdminAPIPrefix = "Only admins can add or change nodes that reference secrets"

func formatWorkflowAPIError(operation string, err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if !strings.Contains(message, secretNodesNonAdminAPIPrefix) {
		return message
	}
	return fmt.Sprintf(
		"%s\n\nThe Port API only lets admins and machine users add or change workflow nodes that reference organization secrets (for example `{{ .secrets.MY_TOKEN }}` in a webhook header). "+
			"Use admin or machine credentials in the provider block or in `PORT_CLIENT_ID` / `PORT_CLIENT_SECRET` when managing those nodes with Terraform.",
		message,
	)
}