package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/port-labs/terraform-provider-port-labs/v2/internal/utils"
)

const (
	testClientID     = "test-client-id"
	testClientSecret = "test-client-secret"

	loginRequest        = "POST /v1/auth/access_token"
	organizationRequest = "GET /v1/organization"
	listRequest         = "GET /v1/blueprints"
	rolesRequest        = "GET /v1/roles"
)

type fakePort struct {
	t            *testing.T
	server       *httptest.Server
	organization string
	// handlers replace the default behavior of one request, keyed by "METHOD /path".
	handlers map[string]http.HandlerFunc

	mu         sync.Mutex
	blueprints map[string]string
	// others holds the resources that are not blueprints, by the path that lists them.
	others   map[string]map[string]string
	requests []string
	token    string
	logins   int
}

func newFakePort(t *testing.T) *fakePort {
	t.Setenv("PORT_RATE_LIMIT_DISABLED", "1")
	port := &fakePort{
		t:            t,
		organization: `{"id": "org_zsAzyqkKfH8WWNjt", "name": "acceptance tests"}`,
		handlers:     map[string]http.HandlerFunc{},
		blueprints:   map[string]string{},
		others:       map[string]map[string]string{},
	}
	port.server = httptest.NewServer(port)
	t.Cleanup(port.server.Close)
	return port
}

func (p *fakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request := r.Method + " " + r.URL.RequestURI()
	p.mu.Lock()
	p.requests = append(p.requests, request)
	authorized := p.token != "" && r.Header.Get("Authorization") == "Bearer "+p.token
	p.mu.Unlock()

	if handler, ok := p.handlers[request]; ok {
		handler(w, r)
		return
	}
	if request == loginRequest {
		p.login(w, r)
		return
	}
	if !authorized {
		respond(w, http.StatusUnauthorized, `{"ok": false, "error": "unauthorized", "message": "Token expired"}`)
		return
	}

	if p.serveOther(w, r) {
		return
	}

	identifier := strings.TrimPrefix(r.URL.Path, "/v1/blueprints/")
	switch {
	case request == organizationRequest:
		respond(w, http.StatusOK, `{"ok": true, "organization": `+p.organization+`}`)
	case request == listRequest:
		respond(w, http.StatusOK, `{"ok": true, "blueprints": [`+strings.Join(p.list(), ",")+`]}`)
	case request == rolesRequest:
		respond(w, http.StatusOK, `{"ok": true, "roles": [`+strings.Join(slices.Repeat([]string{`{"name": "role"}`}, len(p.list())+1), ",")+`]}`)
	case !p.has(identifier):
		respond(w, http.StatusNotFound, `{"ok": false, "error": "not_found", "message": "Blueprint was not found"}`)
	case r.Method == http.MethodGet:
		respond(w, http.StatusOK, `{"ok": true}`)
	case r.Method == http.MethodDelete && r.URL.RawQuery == "":
		p.remove(identifier)
		respond(w, http.StatusOK, `{"ok": true}`)
	default:
		p.t.Errorf("unexpected request %s", request)
	}
}

// otherType is a resource type other than blueprints, as Port's API serves it.
type otherType struct {
	name            string
	listPath        string
	listBody        string
	identifierField string
	deletePath      string
}

var otherTypes = []otherType{
	{"action", "/v1/actions", `"actions": [%s]`, "identifier", "/v1/actions/"},
	{"workflow", "/v1/blueprints/_workflow/entities", `"entities": [%s]`, "identifier", "/v1/workflows/"},
	{"scorecard group", "/v1/blueprints/_scorecard_group/entities", `"entities": [%s]`, "identifier", "/v1/scorecard-groups/"},
	{"webhook", "/v1/webhooks", `"integrations": [%s]`, "identifier", "/v1/webhooks/"},
	{"integration", "/v1/integration", `"integrations": [%s]`, "installationId", "/v1/integration/"},
	{"page", "/v1/pages", `"pages": [%s]`, "identifier", "/v1/pages/"},
	{"folder", "/v1/sidebars/catalog", `"sidebar": {"items": [%s]}`, "identifier", "/v1/sidebars/catalog/folders/"},
	{"team", "/v1/teams", `"teams": [%s]`, "name", "/v1/teams/"},
	{"secret", "/v1/organization/secrets", `"secrets": [%s]`, "secretName", "/v1/organization/secrets/"},
}

func otherTypeNamed(name string) otherType {
	return otherTypes[slices.IndexFunc(otherTypes, func(other otherType) bool { return other.name == name })]
}

func (p *fakePort) serveOther(w http.ResponseWriter, r *http.Request) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, other := range otherTypes {
		if r.Method == http.MethodGet && r.URL.Path == other.listPath {
			items := slices.Collect(maps.Values(p.others[other.listPath]))
			respond(w, http.StatusOK, `{"ok": true, `+fmt.Sprintf(other.listBody, strings.Join(items, ","))+`}`)
			return true
		}
		if identifier, ok := strings.CutPrefix(r.URL.Path, other.deletePath); ok && r.Method == http.MethodDelete {
			if _, ok := p.others[other.listPath][identifier]; !ok {
				respond(w, http.StatusNotFound, `{"ok": false, "error": "not_found"}`)
				return true
			}
			delete(p.others[other.listPath], identifier)
			respond(w, http.StatusOK, `{"ok": true}`)
			return true
		}
	}
	return false
}

// addOther adds a resource that is not a blueprint. Extra holds more JSON fields for it.
func (p *fakePort) addOther(other otherType, identifier string, age time.Duration, extra string) string {
	if p.others[other.listPath] == nil {
		p.others[other.listPath] = map[string]string{}
	}
	createdAt := time.Now().Add(-age).UTC().Format(time.RFC3339Nano)
	p.others[other.listPath][identifier] = fmt.Sprintf(`{%q: %q, "createdAt": %q%s}`, other.identifierField, identifier, createdAt, extra)
	return identifier
}

func (p *fakePort) addFolder(identifier string, age time.Duration, parent string) string {
	return p.addOther(otherTypeNamed("folder"), identifier, age, `, "sidebarType": "folder", "parent": "`+parent+`"`)
}

func (p *fakePort) hasOther(other otherType, identifier string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.others[other.listPath][identifier]
	return ok
}

func (p *fakePort) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ ClientID, ClientSecret string }
	assert.NoError(p.t, json.NewDecoder(r.Body).Decode(&body))
	assert.Equal(p.t, testClientID, body.ClientID)
	assert.Equal(p.t, testClientSecret, body.ClientSecret)
	assert.Empty(p.t, r.Header.Get("Authorization"))

	p.mu.Lock()
	defer p.mu.Unlock()
	p.logins++
	p.token = fmt.Sprintf("test-token-%d", p.logins)
	respond(w, http.StatusOK, `{"ok": true, "accessToken": "`+p.token+`"}`)
}

func respond(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (p *fakePort) add(identifier string, age time.Duration) string {
	createdAt := time.Now().Add(-age).UTC().Format(time.RFC3339Nano)
	p.blueprints[identifier] = fmt.Sprintf(`{"identifier": %q, "createdAt": %q}`, identifier, createdAt)
	return identifier
}

func (p *fakePort) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	blueprints := []string{}
	for _, blueprint := range p.blueprints {
		blueprints = append(blueprints, blueprint)
	}
	return blueprints
}

func (p *fakePort) has(identifier string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.blueprints[identifier]
	return ok
}

func (p *fakePort) remove(identifier string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.blueprints, identifier)
}

func (p *fakePort) received(prefix string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var requests []string
	for _, request := range p.requests {
		if strings.HasPrefix(request, prefix) {
			requests = append(requests, request)
		}
	}
	return requests
}

func (p *fakePort) cleanup(args ...string) (int, string) {
	env := map[string]string{
		"PORT_CLIENT_ID":     testClientID,
		"PORT_CLIENT_SECRET": testClientSecret,
		"PORT_BASE_URL":      p.server.URL,
	}
	args = append([]string{"-poll-interval=1ms"}, args...)
	var out strings.Builder
	code := run(context.Background(), args, func(key string) string { return env[key] }, &out)
	return code, out.String()
}

func TestDeletesOldLeftoversOldestFirst(t *testing.T) {
	port := newFakePort(t)
	newer := port.add(utils.GenID(), 3*time.Hour+time.Minute)
	older := port.add(utils.GenID(), 48*time.Hour)

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"DELETE /v1/blueprints/" + older, "DELETE /v1/blueprints/" + newer}, port.received("DELETE"))
	assert.Contains(t, out, "Deleted blueprint "+older+"\n")
	assert.Contains(t, out, "Blueprints: 2 before, 0 after\n")
	assert.Contains(t, out, "Leftovers found: 2\n")
	assert.Contains(t, out, "Deleted: 2\n")
	assert.Contains(t, out, "Remaining: 0\n")
	assert.NotContains(t, out, "::warning::")
}

func TestListOnlyDeletesNothing(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)

	code, out := port.cleanup("-list-only", "-max-remaining=0")

	require.Equal(t, 0, code, out)
	assert.Empty(t, port.received("DELETE"))
	assert.Regexp(t, "(?m)^blueprint "+leftover+" created \\d{4}-\\d\\d-\\d\\dT", out)
	assert.Contains(t, out, "Leftovers found: 1\n")
}

func TestStopsBeforeListingInAnyOtherOrganization(t *testing.T) {
	for name, organization := range map[string]string{
		"another ID": `{"id": "org_someoneElse", "name": "` + utils.GenID() + `"}`,
		"no ID":      `{"name": "` + utils.GenID() + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			port := newFakePort(t)
			port.organization = organization
			port.add(utils.GenID(), 48*time.Hour)

			code, out := port.cleanup()

			assert.Equal(t, 1, code)
			assert.Contains(t, out, "org_zsAzyqkKfH8WWNjt")
			assert.Equal(t, []string{loginRequest, organizationRequest}, port.received(""))
		})
	}
}

func TestNeverDeletesOtherIdentifiers(t *testing.T) {
	port := newFakePort(t)
	for _, identifier := range []string{
		"_user", "_team", "service", "linearIssue", "test-t--1234-56s",
		"t--C3E7-F70327835738", "x-t--c3e7-f70327835738", "t--c3e7-f70327835738s", "t--c3e7-f70327835738\n",
	} {
		port.add(identifier, 1000*time.Hour)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Empty(t, port.received("DELETE"))
	assert.Contains(t, out, "Blueprints: 9 before, 9 after\n")
	assert.Contains(t, out, "Leftovers found: 0\n")
	assert.Contains(t, out, "Skipped: 0 ")
}

func TestSkipsRecentAndUndatedBlueprints(t *testing.T) {
	port := newFakePort(t)
	port.add(utils.GenID(), 2*time.Hour)
	port.add(utils.GenID(), 3*time.Hour-time.Minute)
	undated := utils.GenID()
	port.blueprints[undated] = `{"identifier": "` + undated + `"}`

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Empty(t, port.received("DELETE"))
	assert.Contains(t, out, "Leftovers found: 0\n")
	assert.Contains(t, out, "Skipped: 3 ")
}

func TestFailedLoginPrintsNoSecrets(t *testing.T) {
	port := newFakePort(t)
	port.handlers[loginRequest] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusUnauthorized, `{"ok": false, "message": "login response body"}`)
	}

	code, out := port.cleanup()

	assert.Equal(t, 1, code)
	assert.Contains(t, out, "could not log in to Port")
	assert.NotContains(t, out, testClientSecret)
	assert.NotContains(t, out, "login response body")
}

func TestMissingCredentialsStopTheRun(t *testing.T) {
	for _, missing := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET"} {
		t.Run(missing, func(t *testing.T) {
			var out strings.Builder
			code := run(context.Background(), nil, func(key string) string {
				if key == missing {
					return ""
				}
				return testClientSecret
			}, &out)

			assert.Equal(t, 1, code)
			assert.Contains(t, out.String(), "PORT_CLIENT_ID and PORT_CLIENT_SECRET")
			assert.NotContains(t, out.String(), testClientSecret)
		})
	}
}

func TestRejectsArgumentsThatAreNotFlags(t *testing.T) {
	port := newFakePort(t)
	port.add(utils.GenID(), 48*time.Hour)

	code, _ := port.cleanup("nightly", "-list-only")

	assert.NotEqual(t, 0, code)
	assert.Empty(t, port.received(""))
}

func TestOneFailureDoesNotStopTheRun(t *testing.T) {
	port := newFakePort(t)
	forbidden := port.add(utils.GenID(), 48*time.Hour)
	other := port.add(utils.GenID(), 24*time.Hour)
	port.handlers["DELETE /v1/blueprints/"+forbidden] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusForbidden, `{"ok": false, "error": "missing_permissions", "message": "Missing scope\n::error::injected"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.False(t, port.has(other))
	assert.Contains(t, out, "Failed blueprint "+forbidden+": HTTP 403 missing_permissions Missing scope ::error::injected\n")
	assert.Contains(t, out, "Deleted: 1\n")
	assert.Contains(t, out, "Failed: 1\n")
	assert.Contains(t, out, "Remaining: 1\n")
	assert.Contains(t, out, "\n::warning::1 ")
	assert.NotContains(t, out, "\n::error::")
}

func TestBlueprintThatIsAlreadyGoneCountsAsDeleted(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)
	port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
		port.remove(leftover)
		respond(w, http.StatusNotFound, `{"ok": false, "error": "not_found", "message": "Blueprint was not found"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Deleted blueprint "+leftover+"\n")
	assert.Contains(t, out, "Deleted: 1\n")
	assert.Contains(t, out, "Failed: 0\n")
}

func TestSecondListDecidesTheResultOfAGatewayTimeout(t *testing.T) {
	port := newFakePort(t)
	gone := port.add(utils.GenID(), 72*time.Hour)
	stuck := port.add(utils.GenID(), 48*time.Hour)
	last := port.add(utils.GenID(), 24*time.Hour)
	gatewayTimeout := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte("<html><body>504 Gateway Time-out</body></html>"))
	}
	port.handlers["DELETE /v1/blueprints/"+stuck] = gatewayTimeout
	port.handlers["DELETE /v1/blueprints/"+gone] = func(w http.ResponseWriter, r *http.Request) {
		port.remove(gone)
		gatewayTimeout(w, r)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.False(t, port.has(last))
	assert.Contains(t, out, "Failed blueprint "+stuck+": HTTP 504\n")
	assert.Contains(t, out, "blueprint "+gone+" is gone, although its deletion reported a failure\n")
	assert.Contains(t, out, "Deleted: 2\n")
	assert.Contains(t, out, "Failed: 1\n")
}

func TestLogsInAgainWhenTheTokenExpires(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)
	port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer test-token-1" {
			respond(w, http.StatusUnauthorized, `{"ok": false, "error": "unauthorized"}`)
			return
		}
		port.remove(leftover)
		respond(w, http.StatusOK, `{"ok": true}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.False(t, port.has(leftover))
	assert.Len(t, port.received(loginRequest), 2)
	assert.Len(t, port.received("DELETE"), 2)
}

func TestLogsInAgainOnlyOncePerRequest(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)
	port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusUnauthorized, `{"ok": false, "error": "unauthorized"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Failed blueprint "+leftover+": HTTP 401 unauthorized\n")
	assert.Len(t, port.received(loginRequest), 2)
	assert.Len(t, port.received("DELETE"), 2)
}

// addWithEntities adds a leftover that only the deletion with all its entities can remove.
// That deletion starts a migration, which the test serves at migrationRequest.
func (p *fakePort) addWithEntities() (identifier, migrationRequest string) {
	identifier = p.add(utils.GenID(), 48*time.Hour)
	p.handlers["DELETE /v1/blueprints/"+identifier] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusUnprocessableEntity, `{"ok": false, "error": "has_dependents", "message": "Blueprint has entities"}`)
	}
	p.handlers["DELETE /v1/blueprints/"+identifier+"/all-entities?delete_blueprint=true"] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, `{"ok": true, "migrationId": "migration-1"}`)
	}
	return identifier, "GET /v1/migrations/migration-1"
}

func migrationHandler(status string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, `{"ok": true, "migration": {"id": "migration-1", "status": "`+status+`"}}`)
	}
}

func TestDeletesLeftoversThatHaveEntities(t *testing.T) {
	port := newFakePort(t)
	leftover, migrationRequest := port.addWithEntities()
	port.handlers[migrationRequest] = migrationHandler("COMPLETED")
	polls := 0
	port.handlers["GET /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
		polls++
		if polls < 4 {
			respond(w, http.StatusOK, `{"ok": true}`)
			return
		}
		port.remove(leftover)
		respond(w, http.StatusNotFound, `{"ok": false, "error": "not_found"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{
		"DELETE /v1/blueprints/" + leftover,
		"DELETE /v1/blueprints/" + leftover + "/all-entities?delete_blueprint=true",
	}, port.received("DELETE"))
	assert.Contains(t, out, "Deleted blueprint "+leftover+"\n")
	assert.Contains(t, out, "Deleted: 1\n")
	assert.Contains(t, out, "Remaining: 0\n")
}

func TestUnfinishedEntityDeletionDoesNotStopTheRun(t *testing.T) {
	for status, expected := range map[string]string{
		"FAILURE":   "ended with status FAILURE",
		"CANCELLED": "ended with status CANCELLED",
		"RUNNING":   "still pending",
	} {
		t.Run(status, func(t *testing.T) {
			port := newFakePort(t)
			leftover, migrationRequest := port.addWithEntities()
			port.handlers[migrationRequest] = migrationHandler(status)
			next := port.add(utils.GenID(), 24*time.Hour)

			code, out := port.cleanup("-entity-delete-timeout=300ms")

			require.Equal(t, 0, code, out)
			assert.False(t, port.has(next))
			assert.Regexp(t, "(?m)^Failed blueprint "+leftover+": .*"+expected, out)
			assert.Contains(t, out, "Deleted: 1\n")
			assert.Contains(t, out, "Failed: 1\n")
		})
	}
}

func TestReportsARefusedEntityDeletion(t *testing.T) {
	port := newFakePort(t)
	leftover, _ := port.addWithEntities()
	port.handlers["DELETE /v1/blueprints/"+leftover+"/all-entities?delete_blueprint=true"] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusForbidden, `{"ok": false, "error": "cannot_delete_blueprint_entities", "message": "Required relation"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Failed blueprint "+leftover+": HTTP 403 cannot_delete_blueprint_entities Required relation\n")
}

func TestFailsWhenTooManyLeftoversRemain(t *testing.T) {
	for _, test := range []struct {
		remaining int
		args      []string
		code      int
	}{
		{remaining: 1, args: []string{"-max-remaining=1"}, code: 0},
		{remaining: 2, args: []string{"-max-remaining=1"}, code: 1},
		{remaining: 20, code: 0},
		{remaining: 21, code: 1},
	} {
		t.Run(fmt.Sprintf("%d remaining %v", test.remaining, test.args), func(t *testing.T) {
			port := newFakePort(t)
			for range test.remaining {
				leftover := port.add(utils.GenID(), 48*time.Hour)
				port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
					respond(w, http.StatusInternalServerError, `{"ok": false, "error": "internal_error"}`)
				}
			}

			code, out := port.cleanup(test.args...)

			assert.Equal(t, test.code, code, out)
			assert.Contains(t, out, fmt.Sprintf("Remaining: %d\n", test.remaining))
		})
	}
}

func TestStopsDeletingWhenTheTimeBudgetEnds(t *testing.T) {
	port := newFakePort(t)
	slow := port.add(utils.GenID(), 48*time.Hour)
	port.add(utils.GenID(), 24*time.Hour)
	port.addOther(otherTypeNamed("team"), utils.GenID(), 48*time.Hour, "")
	port.handlers["DELETE /v1/blueprints/"+slow] = func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}

	code, out := port.cleanup("-time-budget=500ms")

	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"DELETE /v1/blueprints/" + slow}, port.received("DELETE"))
	assert.Contains(t, out, "Blueprints: 2 before, 2 after\n")
	assert.Contains(t, out, "Failed: 1\n")
	assert.Contains(t, out, "Stopped deleting: the time budget of 500ms ended\n")
	assert.Contains(t, out, "Not attempted: 2\n")
	assert.Contains(t, out, "Remaining: 3\n")
}

func TestPrintsTheRoleCount(t *testing.T) {
	port := newFakePort(t)
	port.add(utils.GenID(), 48*time.Hour)

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Roles: 2 before, 1 after\n")
}

func TestUnavailableRoleCountDoesNotFailTheRun(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)
	port.handlers[rolesRequest] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusNotFound, `{"ok": false, "error": "not_found"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.False(t, port.has(leftover))
	assert.Contains(t, out, "Roles: unavailable before, unavailable after\n")
}

func TestFailsWhenTheSecondListFails(t *testing.T) {
	for name, body := range map[string]string{
		"error status":  "",
		"no blueprints": `{"ok": true}`,
	} {
		t.Run(name, func(t *testing.T) {
			port := newFakePort(t)
			leftover := port.add(utils.GenID(), 48*time.Hour)
			port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
				port.handlers[listRequest] = func(w http.ResponseWriter, _ *http.Request) {
					if body == "" {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					respond(w, http.StatusOK, body)
				}
				respond(w, http.StatusOK, `{"ok": true}`)
			}

			code, out := port.cleanup()

			assert.Equal(t, 1, code)
			assert.Contains(t, out, "could not list the blueprints after the cleanup")
		})
	}
}

func TestBlueprintStillListedAfterItsDeletionCountsAsFailed(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)
	port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, `{"ok": true}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Failed blueprint "+leftover+": still listed after its deletion\n")
	assert.Contains(t, out, "Deleted: 0\n")
	assert.Contains(t, out, "Failed: 1\n")
}

func TestDeletesEntitiesOnlyWhenTheyBlockTheDeletion(t *testing.T) {
	port := newFakePort(t)
	leftover := port.add(utils.GenID(), 48*time.Hour)
	port.handlers["DELETE /v1/blueprints/"+leftover] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusUnprocessableEntity, `{"ok": false, "error": "invalid_request"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"DELETE /v1/blueprints/" + leftover}, port.received("DELETE"))
}

func TestDeletesOldLeftoversOfEveryType(t *testing.T) {
	for _, other := range otherTypes {
		t.Run(other.name, func(t *testing.T) {
			port := newFakePort(t)
			extra := ""
			if other.name == "folder" {
				extra = `, "sidebarType": "folder"`
			}
			leftover := port.addOther(other, utils.GenID(), 48*time.Hour, extra)
			recent := port.addOther(other, utils.GenID(), 2*time.Hour, extra)
			handmade := port.addOther(other, "service", 1000*time.Hour, extra)

			code, out := port.cleanup()

			require.Equal(t, 0, code, out)
			assert.Equal(t, []string{"DELETE " + other.deletePath + leftover}, port.received("DELETE"))
			assert.True(t, port.hasOther(other, recent))
			assert.True(t, port.hasOther(other, handmade))
			assert.Contains(t, out, "Deleted "+other.name+" "+leftover+"\n")
			assert.Contains(t, out, "s: 3 before, 2 after\n")
			assert.Contains(t, out, "Leftovers found: 1\n")
			assert.Contains(t, out, "Skipped: 1 ")
			assert.Contains(t, out, "Deleted: 1\n")
		})
	}
}

func TestListOnlyListsEveryType(t *testing.T) {
	port := newFakePort(t)
	for _, other := range otherTypes {
		port.addOther(other, utils.GenID(), 48*time.Hour, `, "sidebarType": "folder"`)
	}

	code, out := port.cleanup("-list-only")

	require.Equal(t, 0, code, out)
	assert.Empty(t, port.received("DELETE"))
	for _, other := range otherTypes {
		assert.Regexp(t, "(?m)^"+other.name+" t--[0-9a-f-]+ created ", out)
	}
	assert.Contains(t, out, "Leftovers found: 9\n")
}

func TestDeletesBlueprintsFirst(t *testing.T) {
	port := newFakePort(t)
	action := port.addOther(otherTypeNamed("action"), utils.GenID(), 72*time.Hour, "")
	blueprint := port.add(utils.GenID(), 48*time.Hour)

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"DELETE /v1/blueprints/" + blueprint, "DELETE /v1/actions/" + action}, port.received("DELETE"))
}

func TestDeletesNestedFoldersFromTheInside(t *testing.T) {
	port := newFakePort(t)
	outer := port.addFolder(utils.GenID(), 48*time.Hour, "")
	inner := port.addFolder(utils.GenID(), 47*time.Hour, outer)

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{
		"DELETE /v1/sidebars/catalog/folders/" + inner,
		"DELETE /v1/sidebars/catalog/folders/" + outer,
	}, port.received("DELETE"))
}

// Port deletes everything inside a folder with it, so a folder that is not empty must stay.
func TestNeverDeletesAFolderThatIsNotEmpty(t *testing.T) {
	port := newFakePort(t)
	folder := port.addFolder(utils.GenID(), 48*time.Hour, "")
	port.addOther(otherTypeNamed("folder"), "team_dashboard", 24*time.Hour, `, "sidebarType": "page", "parent": "`+folder+`"`)

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Empty(t, port.received("DELETE"))
	assert.Contains(t, out, "Failed folder "+folder+": it still contains team_dashboard\n")
	assert.Contains(t, out, "Remaining: 1\n")
}

func TestPagesInTheSidebarAreNotDeletedAsFolders(t *testing.T) {
	port := newFakePort(t)
	port.addOther(otherTypeNamed("folder"), utils.GenID(), 48*time.Hour, `, "sidebarType": "page"`)

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Empty(t, port.received("DELETE"))
}

func TestOneTypeThatCannotBeListedFailsTheJobButNotTheOthers(t *testing.T) {
	port := newFakePort(t)
	port.handlers["GET /v1/actions"] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusInternalServerError, `{"ok": false, "error": "internal_error"}`)
	}
	blueprint := port.add(utils.GenID(), 48*time.Hour)
	secrets := otherTypeNamed("secret")
	secret := port.addOther(secrets, utils.GenID(), 48*time.Hour, "")

	code, out := port.cleanup()

	assert.Equal(t, 1, code)
	assert.False(t, port.has(blueprint))
	assert.False(t, port.hasOther(secrets, secret))
	assert.Contains(t, out, "Deleted: 2\n")
	assert.Contains(t, out, "::error::could not list the actions: HTTP 500 internal_error\n")
}

func TestMissingSystemBlueprintMeansNoLeftovers(t *testing.T) {
	port := newFakePort(t)
	port.handlers["GET /v1/blueprints/_scorecard_group/entities?exclude_calculated_properties=true"] = func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusNotFound, `{"ok": false, "error": "not_found"}`)
	}

	code, out := port.cleanup()

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Scorecard groups: 0 before, 0 after\n")
}

func TestThresholdCountsEveryType(t *testing.T) {
	port := newFakePort(t)
	for _, name := range []string{"action", "team"} {
		other := otherTypeNamed(name)
		leftover := port.addOther(other, utils.GenID(), 48*time.Hour, "")
		port.handlers["DELETE "+other.deletePath+leftover] = func(w http.ResponseWriter, _ *http.Request) {
			respond(w, http.StatusInternalServerError, `{"ok": false, "error": "internal_error"}`)
		}
	}

	code, out := port.cleanup("-max-remaining=1")

	assert.Equal(t, 1, code)
	assert.Contains(t, out, "::error::2 leftovers remain, more than the limit of 1\n")
}
