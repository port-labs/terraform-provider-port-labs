package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNonJSONResponseError(t *testing.T) {
	calls := map[string]func(*PortClient) error{
		"create blueprint": func(c *PortClient) error {
			_, err := c.CreateBlueprint(context.Background(), &Blueprint{Identifier: "service"}, nil)
			return err
		},
		"delete blueprint": func(c *PortClient) error {
			return c.DeleteBlueprint(context.Background(), "service")
		},
		"create scorecard": func(c *PortClient) error {
			_, err := c.CreateScorecard(context.Background(), "service", &Scorecard{Identifier: "readiness"})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusGatewayTimeout)
				_, _ = w.Write([]byte("<html>504 Gateway Time-out" + strings.Repeat("x", 2*maxErrorBodyLength) + "END</html>"))
			}))
			defer server.Close()
			client, err := New(server.URL)
			require.NoError(t, err)

			err = call(client)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "status 504")
			assert.Contains(t, err.Error(), "/v1/blueprints")
			assert.Contains(t, err.Error(), "<html>504 Gateway Time-out")
			assert.Contains(t, err.Error(), "(truncated)")
			assert.NotContains(t, err.Error(), "END")
			var syntaxErr *json.SyntaxError
			assert.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, int32(1), requests.Load(), "a non-JSON response must not be retried")
		})
	}
}
