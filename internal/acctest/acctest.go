// SPDX-License-Identifier: MPL-2.0

package acctest

import (
	"context"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var ProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"port": providerserver.NewProtocol6WithError(framework.New("3.0.0")()),
}

func PreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	if os.Getenv("PORT_TOKEN") == "" {
		if os.Getenv("PORT_CLIENT_ID") == "" || os.Getenv("PORT_CLIENT_SECRET") == "" {
			t.Skip("Port credentials missing: set PORT_CLIENT_ID and PORT_CLIENT_SECRET or PORT_TOKEN")
		}
	}
}

func NewPortClient() *portclient.Client {
	baseURL := os.Getenv("PORT_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.port.io"
	}
	return portclient.NewClient(
		baseURL,
		os.Getenv("PORT_CLIENT_ID"),
		os.Getenv("PORT_CLIENT_SECRET"),
		os.Getenv("PORT_TOKEN"),
	)
}

func PortActionClient(t *testing.T) *portclient.Client {
	t.Helper()
	return NewPortClient()
}

func DeletePortAction(t *testing.T, identifier string) {
	t.Helper()
	if err := PortActionClient(t).DeleteAction(context.Background(), identifier); err != nil {
		t.Fatalf("deleting action %q out of band: %v", identifier, err)
	}
}
