package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-resty/resty/v2"
)

const maxErrorBodyLength = 500

// unmarshalResponse decodes a JSON response body into target. When the body isn't valid JSON, for example an HTML error
// page from a gateway, the error includes the request, the HTTP status and the start of the body.
func unmarshalResponse(resp *resty.Response, target any) error {
	err := json.Unmarshal(resp.Body(), target)
	if err == nil {
		return nil
	}
	body := strings.TrimSpace(string(resp.Body()))
	if runes := []rune(body); len(runes) > maxErrorBodyLength {
		body = string(runes[:maxErrorBodyLength]) + "... (truncated)"
	}
	return fmt.Errorf("failed to parse the response of %s %s as JSON (status %d): %w, got: %q",
		resp.Request.Method, resp.Request.URL, resp.StatusCode(), err, body)
}
