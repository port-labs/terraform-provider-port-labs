// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"testing"

	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestProviderFactory(t *testing.T) {
	t.Parallel()

	factory := providerserver.NewProtocol6WithError(New("test")())
	if factory == nil {
		t.Fatal("expected provider factory")
	}

	var _ = factory
}

// TestProviderSchemaLoads guards every resource at once: the Plugin Framework
// rejects the whole provider for schema mistakes go build/vet cannot see (e.g. a Default on a
// non-Computed attribute), which would otherwise fail every acceptance test at step 1.
func TestProviderSchemaLoads(t *testing.T) {
	t.Parallel()

	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Errorf("schema error: %s: %s", d.Summary, d.Detail)
		}
	}
	if len(resp.ResourceSchemas) != len(framework.RegisteredResources) {
		t.Errorf("resource schemas %d != registered resources %d", len(resp.ResourceSchemas), len(framework.RegisteredResources))
	}
}

// TestListResourceRegistry guards list-resource registration: a list resource
// registered from its own file must appear in the provider's list schemas, and a duplicate must panic.
func TestListResourceRegistry(t *testing.T) {
	const typeName = "port_registry_probe"
	framework.RegisterListResource(typeName, func() list.ListResource { return nil })
	t.Cleanup(func() { delete(framework.RegisteredListResources, typeName) })

	found := false
	for range New("test")().(*framework.PortProvider).ListResources(context.Background()) {
		found = true
	}
	if !found {
		t.Fatal("ListResources returned no factories after registerListResource")
	}

	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic on duplicate list resource registration")
		}
	}()
	framework.RegisterListResource(typeName, func() list.ListResource { return nil })
}
