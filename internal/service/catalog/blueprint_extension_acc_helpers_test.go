// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const (
	blueprintExtensionAccResourceName   = "port_blueprint_extension.test"
	blueprintExtensionAccDataSourceName = "data.port_blueprint_extension.test"
)

func testAccBlueprintExtensionRemote(ctx context.Context, identifier string) (*portclient.BlueprintExtensionBlueprint, error) {
	return portacctest.NewPortClient().GetBlueprintExtensionBlueprint(ctx, identifier)
}

// testAccWaitForBlueprintExtensionFixture polls until Port serves the blueprint: a create answer is not proof that a
// later GET or PATCH sees it.
func testAccWaitForBlueprintExtensionFixture(t *testing.T, identifier string) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 20; attempt++ {
		if _, lastErr = testAccBlueprintExtensionRemote(context.Background(), identifier); lastErr == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("blueprint fixture %q never became readable: %v", identifier, lastErr)
}

// testAccDeleteBlueprintExtension deletes the fixture blueprint out of band through the ticket's own client. The
// provider never calls DELETE on a blueprint, so only test code does. A blueprint that is already gone is success.
func testAccDeleteBlueprintExtension(t testing.TB, identifier string) {
	t.Helper()
	path := "/v1/blueprints/" + url.PathEscape(identifier)
	if _, err := portacctest.NewPortClient().Do(context.Background(), http.MethodDelete, path, nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
		t.Fatalf("deleting blueprint fixture %q: %v", identifier, err)
	}
}

// testAccBlueprintExtensionFixture creates an empty custom blueprint with the full payload in one request, registers
// its removal right away and waits until it is readable. schemaBody is the blueprint's `schema` (may be nil).
func testAccBlueprintExtensionFixture(t *testing.T, schemaBody map[string]any) string {
	t.Helper()
	portacctest.PreCheck(t)
	identifier := acctest.RandomWithPrefix("tf-acc-bpext")
	if schemaBody == nil {
		schemaBody = map[string]any{"properties": map[string]any{}}
	}
	body := map[string]any{"identifier": identifier, "title": identifier, "schema": schemaBody}
	if _, err := portacctest.NewPortClient().Do(context.Background(), http.MethodPost, "/v1/blueprints", body); err != nil {
		t.Fatalf("creating blueprint fixture %q: %v", identifier, err)
	}
	t.Cleanup(func() { testAccDeleteBlueprintExtension(t, identifier) })
	testAccWaitForBlueprintExtensionFixture(t, identifier)
	return identifier
}

// testAccPatchBlueprintExtensionFixture changes the fixture the way another tool would.
func testAccPatchBlueprintExtensionFixture(t testing.TB, identifier string, body map[string]any) {
	t.Helper()
	if _, err := portacctest.NewPortClient().PatchBlueprintExtensionBlueprint(context.Background(), identifier, body); err != nil {
		t.Fatalf("patching blueprint fixture %q out of band: %v", identifier, err)
	}
}

// testAccCheckBlueprintExtensionDestroy proves that Destroy left the blueprint in place and reset only the owned keys
// (assertRemote sees the blueprint as Port serves it), then removes the fixture and expects the finder to report
// not-found. CheckDestroy runs even when a step failed, so the fixture never leaks.
func testAccCheckBlueprintExtensionDestroy(identifier string, assertRemote func(*portclient.BlueprintExtensionBlueprint) error) func(*terraform.State) error {
	return func(*terraform.State) error {
		ctx := context.Background()
		remote, err := testAccBlueprintExtensionRemote(ctx, identifier)
		if errors.Is(err, portclient.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading blueprint %q after destroy: %w", identifier, err)
		}
		if assertRemote != nil {
			if err := assertRemote(remote); err != nil {
				return err
			}
		}
		path := "/v1/blueprints/" + url.PathEscape(identifier)
		if _, err := portacctest.NewPortClient().Do(ctx, http.MethodDelete, path, nil); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			return fmt.Errorf("deleting blueprint fixture %q: %w", identifier, err)
		}
		for attempt := 0; attempt < 20; attempt++ {
			if _, err := testAccBlueprintExtensionRemote(ctx, identifier); errors.Is(err, portclient.ErrNotFound) {
				return nil
			}
			time.Sleep(500 * time.Millisecond)
		}
		return fmt.Errorf("blueprint fixture %q still exists after deletion", identifier)
	}
}

func testAccBlueprintExtensionHasProperty(name string, want bool) func(*portclient.BlueprintExtensionBlueprint) error {
	return func(bp *portclient.BlueprintExtensionBlueprint) error {
		if _, ok := bp.Properties[name]; ok != want {
			return fmt.Errorf("property %q present = %v, want %v", name, ok, want)
		}
		return nil
	}
}

// testAccCheckBlueprintExtensionRemote runs an assertion against the blueprint as Port serves it.
func testAccCheckBlueprintExtensionRemote(identifier string, assertRemote func(*portclient.BlueprintExtensionBlueprint) error) func(*terraform.State) error {
	return func(*terraform.State) error {
		remote, err := testAccBlueprintExtensionRemote(context.Background(), identifier)
		if err != nil {
			return fmt.Errorf("reading blueprint %q: %w", identifier, err)
		}
		return assertRemote(remote)
	}
}

// testAccCheckBlueprintExtensionStateExcludes asserts that a JSON attribute of the state never mentions a key.
func testAccCheckBlueprintExtensionStateExcludes(resourceName, attribute, key string) func(*terraform.State) error {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("resource %s not in state", resourceName)
		}
		if value := rs.Primary.Attributes[attribute]; strings.Contains(value, key) {
			return fmt.Errorf("%s of %s must not mention %q, got %s", attribute, resourceName, key, value)
		}
		return nil
	}
}

func testAccBlueprintExtensionBasicConfig(identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    nickname = { type = "string", title = "Nickname", description = "Display name" }
    age      = { type = "number", title = "Age" }
  })
  required_properties = ["nickname"]
  relations = jsonencode({
    squad = { target = "_team", required = false, many = false, title = "Squad" }
  })
}
`, identifier)
}

func testAccBlueprintExtensionUpdatedConfig(identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    nickname = { type = "string", title = "Handle", description = "Public handle" }
    score    = { type = "boolean", title = "Score" }
  })
  required_properties      = ["nickname", "score"]
  include_in_global_search = false
  relations = jsonencode({
    squad = { target = "_team", required = false, many = false, title = "Squad lead" }
  })
}
`, identifier)
}

func testAccBlueprintExtensionDerivedConfig(identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    nickname = { type = "string", title = "Nickname" }
  })
  relations = jsonencode({
    squad = { target = "_team", required = false, many = false }
  })
  mirror_properties = jsonencode({
    squad_title = { path = "squad.$title", title = "Squad title" }
  })
  calculation_properties = jsonencode({
    shout = { type = "string", title = "Shout", calculation = ".properties.nickname | ascii_upcase" }
  })
}
`, identifier)
}

func testAccBlueprintExtensionSingleConfig(identifier, extra string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    mine = { type = "string", title = "Mine" }
  })%s
}
`, identifier, extra)
}

func testAccBlueprintExtensionDataSourceConfig(identifier string) string {
	return fmt.Sprintf(`
provider "port" {}

resource "port_blueprint_extension" "test" {
  identifier = %q
  properties = jsonencode({
    nickname = { type = "string", title = "Nickname" }
  })
  required_properties = ["nickname"]
}

data "port_blueprint_extension" "test" {
  identifier = port_blueprint_extension.test.identifier
  depends_on = [port_blueprint_extension.test]
}
`, identifier)
}
