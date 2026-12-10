package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-resty/resty/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetPortGithubAppInstallationExists(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/v1/integration/github-oauth-prod/github-installation", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"exists":true}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	exists, err := client.GetPortGithubAppInstallationExists(context.Background(), "github-oauth-prod")
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestGetPortGithubAppInstallationExists_NotInstalled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"exists":false}`))
	}))
	t.Cleanup(server.Close)

	client := &PortClient{Client: resty.New().SetBaseURL(server.URL)}
	exists, err := client.GetPortGithubAppInstallationExists(context.Background(), "github-oauth-prod")
	require.NoError(t, err)
	assert.False(t, exists)
}