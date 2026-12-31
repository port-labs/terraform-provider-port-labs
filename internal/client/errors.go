// SPDX-License-Identifier: MPL-2.0

package client

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// APIError is a parsed Port API error response.
type APIError struct {
	StatusCode int
	Message    string
	TraceID    string
}

func (e *APIError) Error() string {
	if e.TraceID != "" {
		return fmt.Sprintf("port api error (%d): %s (trace: %s)", e.StatusCode, e.Message, e.TraceID)
	}
	return fmt.Sprintf("port api error (%d): %s", e.StatusCode, e.Message)
}

// ErrNotFound is returned when an object does not exist.
var ErrNotFound = fmt.Errorf("not found")

// ErrConflict is returned when a create conflicts with an existing object.
var ErrConflict = fmt.Errorf("conflict")

func decodeAPIError(status int, traceID string, body []byte) error {
	var payload struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(body, &payload)

	message := payload.Message
	if message == "" {
		message = payload.Error
	}
	if message == "" {
		message = http.StatusText(status)
	}

	apiErr := &APIError{
		StatusCode: status,
		Message:    message,
		TraceID:    traceID,
	}

	switch status {
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, apiErr.Error())
	case http.StatusConflict:
		return fmt.Errorf("%w: %s", ErrConflict, apiErr.Error())
	default:
		return apiErr
	}
}
