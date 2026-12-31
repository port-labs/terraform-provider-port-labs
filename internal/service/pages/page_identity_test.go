// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestPageImportIdentityTakesPrecedence(t *testing.T) {
	p := newPageProbe(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	ctx := context.Background()
	schemas, err := p.server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "identity schema", schemas.Diagnostics)
	identity := pageDynamic(t, schemas.IdentitySchemas[reviewPageType].ValueType(), map[string]any{"identifier": "identity-value"})
	imported, err := p.server.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{
		TypeName: reviewPageType, ID: "different-id", Identity: &tfprotov6.ResourceIdentityData{IdentityData: identity},
	})
	if err != nil {
		t.Fatal(err)
	}
	pageCheckDiagnostics(t, "import", imported.Diagnostics)
	if len(imported.ImportedResources) != 1 || p.model(t, imported.ImportedResources[0].State).Identifier.ValueString() != "identity-value" {
		t.Fatalf("identity must take precedence over ID: %+v", imported.ImportedResources)
	}
}
