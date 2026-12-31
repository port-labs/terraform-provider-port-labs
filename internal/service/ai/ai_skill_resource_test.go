// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestAiSkillErrorMapping(t *testing.T) {
	plan := func() aiSkillModel { return aiSkillMinimalPlan("example") }

	t.Run("422 naming compatibility is an attribute error on compatibility", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				aiSkillWriteJSON(w, http.StatusNotFound, aiSkillErrorBody("not found"))
				return
			}
			aiSkillWriteJSON(w, http.StatusUnprocessableEntity, aiSkillErrorBody("property compatibility must be at most 500 characters"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		if !resp.Diagnostics.HasError() {
			t.Fatal("create must fail")
		}
		var onCompatibility bool
		for _, d := range resp.Diagnostics.Errors() {
			if withPath, ok := d.(diag.DiagnosticWithPath); ok && withPath.Path().Equal(path.Root("compatibility")) {
				onCompatibility = true
			}
		}
		if !onCompatibility {
			t.Errorf("want an attribute error on compatibility, got: %s", aiSkillDiagText(resp.Diagnostics))
		}
	})

	t.Run("403 names the Admin and _ai_skill-moderator roles", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			aiSkillWriteJSON(w, http.StatusForbidden, aiSkillErrorBody("forbidden"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		text := aiSkillDiagText(resp.Diagnostics)
		if !strings.Contains(text, "Admin") || !strings.Contains(text, "_ai_skill-moderator") {
			t.Errorf("403 diagnostic must name the Admin and _ai_skill-moderator roles: %s", text)
		}
	})

	t.Run("404 on create mentions the _ai_skill blueprint", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			aiSkillWriteJSON(w, http.StatusNotFound, aiSkillErrorBody("blueprint not found"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		text := aiSkillDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "_ai_skill blueprint") {
			t.Errorf("404 on create must mention the _ai_skill blueprint: %s", text)
		}
	})

	t.Run("a 5xx on update keeps the prior state", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			aiSkillWriteJSON(w, http.StatusInternalServerError, aiSkillErrorBody("boom"))
		})
		state := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))
		next := state
		next.Description = types.StringValue("changed")
		next.ExposeThroughPortAI = types.BoolUnknown()
		next.ExposeThroughPortMCP = types.BoolUnknown()
		resp := aiSkillRunUpdate(t, &aiSkillResource{client: c}, next, state)
		if !resp.Diagnostics.HasError() {
			t.Fatal("update must fail")
		}
		if got := aiSkillStateOf(t, resp.State); got.Description.ValueString() != "An example skill" {
			t.Errorf("a failed update must keep the prior state, got description %s", got.Description)
		}
	})
}

func TestAiSkillCreateConflict(t *testing.T) {
	plan := func() aiSkillModel { return aiSkillMinimalPlan("example") }

	t.Run("409 gives an import hint and no further request", func(t *testing.T) {
		c, rec := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			aiSkillWriteJSON(w, http.StatusConflict, aiSkillErrorBody("entity exists"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		text := aiSkillDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "already exists") || !strings.Contains(text, "terraform import port_ai_skill.<name> example") {
			t.Errorf("want an already-exists error with an import hint, got: %s", text)
		}
		if got := rec.all(); len(got) != 1 || got[0].Method != http.MethodPost {
			t.Errorf("requests = %+v, want exactly one POST", got)
		}
	})

	t.Run("422 and the entity exists gives the import hint without writes", func(t *testing.T) {
		c, rec := newAiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(aiSkillFullEntityJSON))
				return
			}
			aiSkillWriteJSON(w, http.StatusUnprocessableEntity, aiSkillErrorBody("entity already exists"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		text := aiSkillDiagText(resp.Diagnostics)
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
		if !resp.State.Raw.IsNull() {
			t.Error("a failed create must not write state")
		}
	})

	t.Run("422 and no entity returns the API error", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				aiSkillWriteJSON(w, http.StatusNotFound, aiSkillErrorBody("not found"))
				return
			}
			aiSkillWriteJSON(w, http.StatusUnprocessableEntity, aiSkillErrorBody("the value is invalid"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		text := aiSkillDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "the value is invalid") || strings.Contains(text, "already exists") {
			t.Errorf("want the API error only, got: %s", text)
		}
	})

	t.Run("500 says the skill may exist and is sent once without adoption", func(t *testing.T) {
		c, rec := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			aiSkillWriteJSON(w, http.StatusInternalServerError, aiSkillErrorBody("boom"))
		})
		resp := aiSkillRunCreate(t, &aiSkillResource{client: c}, plan())
		text := aiSkillDiagText(resp.Diagnostics)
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

func TestAiSkillImportState(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/v1/blueprints/_ai_skill/entities/a:b%2Fc" {
			aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(strings.Replace(aiSkillFullEntityJSON, `"identifier":"example"`, `"identifier":"a:b/c"`, 1)))
			return
		}
		aiSkillWriteJSON(w, http.StatusNotFound, aiSkillErrorBody("not found"))
	}

	t.Run("the id is the identifier verbatim", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, handler)
		resp := aiSkillRunImport(&aiSkillResource{client: c}, "a:b/c", nil)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		if got := aiSkillStateOf(t, resp.State).Identifier.ValueString(); got != "a:b/c" {
			t.Errorf("state identifier = %q", got)
		}
		if got := aiSkillIdentityOf(t, resp.Identity); got != "a:b/c" {
			t.Errorf("identity identifier = %q", got)
		}
	})

	t.Run("a present identity wins over the id", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, handler)
		resp := aiSkillRunImport(&aiSkillResource{client: c}, "other", aiSkillTestIdentity(t, "a:b/c"))
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		if got := aiSkillStateOf(t, resp.State).Identifier.ValueString(); got != "a:b/c" {
			t.Errorf("state identifier = %q, want the identity value", got)
		}
	})

	t.Run("a missing entity is an error naming it", func(t *testing.T) {
		c, _ := newAiSkillTestClient(t, handler)
		resp := aiSkillRunImport(&aiSkillResource{client: c}, "missing-one", nil)
		if !resp.Diagnostics.HasError() || !strings.Contains(aiSkillDiagText(resp.Diagnostics), "missing-one") {
			t.Errorf("want an error naming the identifier, got %s", aiSkillDiagText(resp.Diagnostics))
		}
	})

	t.Run("an invalid id states the expected format and sends no request", func(t *testing.T) {
		c, rec := newAiSkillTestClient(t, handler)
		resp := aiSkillRunImport(&aiSkillResource{client: c}, "a,b", nil)
		text := aiSkillDiagText(resp.Diagnostics)
		if !resp.Diagnostics.HasError() || !strings.Contains(text, "Expected an AI skill identifier matching") || !strings.Contains(text, "a,b") {
			t.Errorf("want the expected-format error, got %s", text)
		}
		if len(rec.all()) != 0 {
			t.Errorf("unexpected requests: %+v", rec.all())
		}
	})
}

func TestAiSkillResourceLifecycle(t *testing.T) {
	// A create and an update with the minimal plan write the response into state, and an update that changes
	// no API field (only timeouts) sends no request.
	created := `{"identifier":"example","team":[],"properties":{"name":"example","description":"An example skill","metadata":null,"files":[],"expose_through_port_ai":true,"expose_through_port_mcp":true}}`
	c, rec := newAiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			aiSkillWriteJSON(w, http.StatusCreated, aiSkillEntityBody(created))
			return
		}
		aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(created))
	})
	r := &aiSkillResource{client: c}

	createResp := aiSkillRunCreate(t, r, aiSkillMinimalPlan("example"))
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}
	state := aiSkillStateOf(t, createResp.State)
	if state.ExposeThroughPortAI.IsUnknown() || !state.ExposeThroughPortAI.ValueBool() || !state.Files.IsNull() {
		t.Errorf("create state = %+v", state)
	}
	if got := aiSkillIdentityOf(t, createResp.Identity); got != "example" {
		t.Errorf("identity = %q", got)
	}

	plan := state
	plan.ExposeThroughPortAI = types.BoolUnknown()
	plan.ExposeThroughPortMCP = types.BoolUnknown()
	updateResp := aiSkillRunUpdate(t, r, plan, state)
	if updateResp.Diagnostics.HasError() {
		t.Fatal(updateResp.Diagnostics)
	}
	if rec.count(http.MethodPatch) != 0 {
		t.Errorf("an update that changes no API field must send no request: %+v", rec.all())
	}
	if got := aiSkillStateOf(t, updateResp.State); got.ExposeThroughPortAI.IsUnknown() || !got.ExposeThroughPortAI.ValueBool() {
		t.Errorf("flags after a no-op update = %s %s, want the prior values", got.ExposeThroughPortAI, got.ExposeThroughPortMCP)
	}
}
