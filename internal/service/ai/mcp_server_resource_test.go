// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	mcpServerTestHeaderValue  = "Bearer sk-plain-header-value"
	mcpServerTestClientID     = "client-id-plain-value"
	mcpServerTestClientSecret = "client-secret \"quoted\" value"
)

func mcpServerCredentialPlan() mcpServerModel {
	plan := mcpServerMinimalPlan("example", "https://x.example.com/mcp")
	plan.Headers = types.MapValueMust(types.StringType, map[string]attr.Value{"Authorization": types.StringValue(mcpServerTestHeaderValue)})
	plan.OAuthConfig = &mcpServerOAuthModel{
		ClientID:     types.StringValue(mcpServerTestClientID),
		ClientSecret: types.StringValue(mcpServerTestClientSecret),
		Scope:        types.StringNull(),
		GrantType:    types.StringUnknown(),
	}
	return plan
}

func TestMcpServerRedaction(t *testing.T) {
	echo := "invalid headers: " + mcpServerTestHeaderValue + " and client_id " + mcpServerTestClientID +
		" and secret " + mcpServerJSONEscape(mcpServerTestClientSecret) + " raw " + mcpServerTestClientSecret
	leaks := []string{mcpServerTestHeaderValue, mcpServerTestClientID, mcpServerTestClientSecret, mcpServerJSONEscape(mcpServerTestClientSecret), "sk-plain-header-value"}

	assertRedacted := func(t *testing.T, text string) {
		t.Helper()
		if !strings.Contains(text, "***") {
			t.Errorf("diagnostic has no *** marker: %s", text)
		}
		for _, leak := range leaks {
			if strings.Contains(text, leak) {
				t.Errorf("diagnostic leaks %q: %s", leak, text)
			}
		}
	}

	t.Run("create", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				mcpServerWriteJSON(w, http.StatusUnprocessableEntity, mcpServerErrorBody(echo))
				return
			}
			mcpServerWriteJSON(w, http.StatusNotFound, mcpServerErrorBody("not found"))
		})
		resp := mcpServerRunCreate(t, &mcpServerResource{client: c}, mcpServerCredentialPlan())
		if !resp.Diagnostics.HasError() {
			t.Fatal("create must fail")
		}
		assertRedacted(t, mcpServerDiagText(resp.Diagnostics))
	})

	t.Run("update", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			mcpServerWriteJSON(w, http.StatusBadRequest, mcpServerErrorBody(echo))
		})
		state := mcpServerStateModel(t, mcpServerFullEntity())
		plan := state
		plan.URL = types.StringValue("https://other.example.com/mcp")
		plan.UpdatedAt = mcpServerMinimalPlan("x", "y").UpdatedAt
		plan.UpdatedBy = types.StringUnknown()
		plan.Headers = mcpServerCredentialPlan().Headers
		plan.OAuthConfig = mcpServerCredentialPlan().OAuthConfig
		resp := mcpServerRunUpdate(t, &mcpServerResource{client: c}, plan, state)
		if !resp.Diagnostics.HasError() {
			t.Fatal("update must fail")
		}
		assertRedacted(t, mcpServerDiagText(resp.Diagnostics))
		if got := mcpServerStateOf(t, resp.State); got.URL.ValueString() != state.URL.ValueString() {
			t.Errorf("a failed update must keep the prior state, got url %s", got.URL)
		}
	})

	t.Run("403 names the required roles", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			mcpServerWriteJSON(w, http.StatusForbidden, mcpServerErrorBody("forbidden"))
		})
		resp := mcpServerRunCreate(t, &mcpServerResource{client: c}, mcpServerMinimalPlan("example", "https://x.example.com/mcp"))
		text := mcpServerDiagText(resp.Diagnostics)
		if !strings.Contains(text, "Admin") || !strings.Contains(text, "_mcp_server-moderator") {
			t.Errorf("403 diagnostic must name the Admin and _mcp_server-moderator roles: %s", text)
		}
	})
}

func TestMcpServerCreateConflict(t *testing.T) {
	plan := func() mcpServerModel { return mcpServerMinimalPlan("example", "https://x.example.com/mcp") }

	t.Run("409 gives an import hint and no further request", func(t *testing.T) {
		c, rec := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			mcpServerWriteJSON(w, http.StatusConflict, mcpServerErrorBody("entity exists"))
		})
		resp := mcpServerRunCreate(t, &mcpServerResource{client: c}, plan())
		text := mcpServerDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "already exists") || !strings.Contains(text, "terraform import port_mcp_server.<name> example") {
			t.Errorf("want an already-exists error with an import hint, got: %s", text)
		}
		if got := rec.all(); len(got) != 1 || got[0].Method != http.MethodPost {
			t.Errorf("requests = %+v, want exactly one POST", got)
		}
	})

	t.Run("422 and the entity exists gives the import hint without writes", func(t *testing.T) {
		c, rec := newMcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				mcpServerWriteJSON(w, http.StatusOK, mcpServerEntityBody(mcpServerFullEntity()))
				return
			}
			mcpServerWriteJSON(w, http.StatusUnprocessableEntity, mcpServerErrorBody("entity already exists"))
		})
		resp := mcpServerRunCreate(t, &mcpServerResource{client: c}, plan())
		text := mcpServerDiagText(resp.Diagnostics)
		if !strings.Contains(text, "already exists") || !strings.Contains(text, "terraform import") {
			t.Errorf("want the import hint, got: %s", text)
		}
		for _, method := range []string{http.MethodPatch, http.MethodPut, http.MethodDelete} {
			if rec.count(method) != 0 {
				t.Errorf("unexpected %s request: %+v", method, rec.all())
			}
		}
		if rec.count(http.MethodPost) != 1 || rec.count(http.MethodGet) != 1 {
			t.Errorf("requests = %+v, want one POST and one GET", rec.all())
		}
	})

	t.Run("422 and no entity returns the API error", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				mcpServerWriteJSON(w, http.StatusNotFound, mcpServerErrorBody("not found"))
				return
			}
			mcpServerWriteJSON(w, http.StatusUnprocessableEntity, mcpServerErrorBody("property url is invalid"))
		})
		resp := mcpServerRunCreate(t, &mcpServerResource{client: c}, plan())
		text := mcpServerDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "property url is invalid") || strings.Contains(text, "already exists") {
			t.Errorf("want the API error only, got: %s", text)
		}
	})

	t.Run("500 says the server may exist and is sent once without adoption", func(t *testing.T) {
		c, rec := newMcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			mcpServerWriteJSON(w, http.StatusInternalServerError, mcpServerErrorBody("boom"))
		})
		resp := mcpServerRunCreate(t, &mcpServerResource{client: c}, plan())
		text := mcpServerDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "may have been created") {
			t.Errorf("want a may-have-been-created error, got: %s", text)
		}
		if rec.count(http.MethodPost) != 1 || rec.count(http.MethodGet) != 0 {
			t.Errorf("requests = %+v, want exactly one POST and no GET", rec.all())
		}
		if !resp.State.Raw.IsNull() {
			t.Error("a failed create must not write state")
		}
	})
}

func TestMcpServerImportState(t *testing.T) {
	entity := mcpServerFullEntity()
	entity.Identifier = "a:b/c"
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/v1/blueprints/_mcp_server/entities/a:b%2Fc" {
			mcpServerWriteJSON(w, http.StatusOK, mcpServerEntityBody(entity))
			return
		}
		mcpServerWriteJSON(w, http.StatusNotFound, mcpServerErrorBody("not found"))
	}

	t.Run("the id is the identifier verbatim", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, handler)
		resp := mcpServerRunImport(&mcpServerResource{client: c}, "a:b/c", nil)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		if got := mcpServerStateOf(t, resp.State).Identifier.ValueString(); got != "a:b/c" {
			t.Errorf("state identifier = %q", got)
		}
		if got := mcpServerIdentityOf(t, resp.Identity); got != "a:b/c" {
			t.Errorf("identity identifier = %q", got)
		}
	})

	t.Run("a present identity wins over the id", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, handler)
		resp := mcpServerRunImport(&mcpServerResource{client: c}, "other", mcpServerTestIdentity(t, "a:b/c"))
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		if got := mcpServerStateOf(t, resp.State).Identifier.ValueString(); got != "a:b/c" {
			t.Errorf("state identifier = %q, want the identity value", got)
		}
	})

	t.Run("a missing entity is an error naming it", func(t *testing.T) {
		c, _ := newMcpServerTestClient(t, handler)
		resp := mcpServerRunImport(&mcpServerResource{client: c}, "missing-one", nil)
		if !resp.Diagnostics.HasError() || !strings.Contains(mcpServerDiagText(resp.Diagnostics), "missing-one") {
			t.Errorf("want an error naming the identifier, got %s", mcpServerDiagText(resp.Diagnostics))
		}
	})

	t.Run("an invalid id states the expected format and sends no request", func(t *testing.T) {
		c, rec := newMcpServerTestClient(t, handler)
		resp := mcpServerRunImport(&mcpServerResource{client: c}, "a,b", nil)
		text := mcpServerDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "Expected an MCP server identifier matching") || !strings.Contains(text, "a,b") {
			t.Errorf("want the expected-format error, got %s", text)
		}
		if len(rec.all()) != 0 {
			t.Errorf("unexpected requests: %+v", rec.all())
		}
	})
}
