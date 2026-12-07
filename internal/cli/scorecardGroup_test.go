package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-resty/resty/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateScorecardGroupFromScorecard(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody ScorecardGroup

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &gotBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"scorecardGroup": {
				"identifier": "readiness",
				"title": "Readiness",
				"blueprints": ["service", "database"],
				"rules": [{"identifier": "has-owner", "title": "Has Owner", "level": "Gold", "query": {"combinator": "and", "conditions": [{"property": "$team", "operator": "isNotEmpty"}]}}]
			}
		}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	group, err := client.CreateScorecardGroupFromScorecard(context.Background(), "readiness", &ScorecardGroup{
		Identifier: "readiness",
		Title:      "Readiness",
		Blueprints: []string{"service", "database"},
	})
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/v1/scorecard-groups/from-scorecard/readiness", gotPath)
	assert.Equal(t, "readiness", gotBody.Identifier)
	assert.Equal(t, []string{"service", "database"}, gotBody.Blueprints)
	assert.Equal(t, "readiness", group.Identifier)
	assert.Equal(t, []string{"service", "database"}, group.Blueprints)
}

func TestCreateScorecardGroupFromScorecardReadsGroupWhenResponseIsEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/scorecard-groups/from-scorecard/readiness":
			_, _ = w.Write([]byte(`{"ok": true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/scorecard-groups/readiness":
			_, _ = w.Write([]byte(`{"ok": true, "scorecardGroup": {"identifier": "readiness", "title": "Readiness", "blueprints": ["service"]}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	group, err := client.CreateScorecardGroupFromScorecard(context.Background(), "readiness", &ScorecardGroup{Identifier: "readiness"})
	require.NoError(t, err)
	assert.Equal(t, "readiness", group.Identifier)
	assert.Equal(t, []string{"service"}, group.Blueprints)
}

func TestDeleteScorecardGroupIgnoresNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok": false, "error": "not_found", "message": "Scorecard group was not found"}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	require.NoError(t, client.DeleteScorecardGroup(context.Background(), "gone"))
}

func TestCreateScorecardGroupInvalidatesFeatureFlagCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"scorecardGroup": {"identifier": "readiness", "title": "Readiness", "blueprints": ["service"]}
		}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{
		Client:       resty.New().SetBaseURL(server.URL),
		featureFlags: []string{"OTHER_FLAG"},
	}
	_, err := client.CreateScorecardGroup(context.Background(), &ScorecardGroup{
		Identifier: "readiness",
		Title:      "Readiness",
		Blueprints: []string{"service"},
	})
	require.NoError(t, err)
	assert.Nil(t, client.featureFlags)
}

func TestCreateScorecardGroupFromScorecardReturnsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok": false, "error": "not_found", "message": "scorecard not found"}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	_, err := client.CreateScorecardGroupFromScorecard(context.Background(), "missing", &ScorecardGroup{Identifier: "missing"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scorecard not found")
}
