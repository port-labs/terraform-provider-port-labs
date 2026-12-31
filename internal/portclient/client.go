// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrNotFound indicates the Port API returned HTTP 404.
var ErrNotFound = errors.New("port: resource not found")

// ErrConflict indicates HTTP 409 (object already exists).
var ErrConflict = errors.New("port: resource already exists")

// Client is a minimal Port REST client for the Port provider.
type Client struct {
	baseURL    string
	httpClient *http.Client

	clientID     string
	clientSecret string
	staticToken  string

	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

// NewClient constructs a Port API client.
func NewClient(baseURL, clientID, clientSecret, staticToken string) *Client {
	return &Client{
		baseURL:      strings.TrimRight(baseURL, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		staticToken:  staticToken,
		httpClient: &http.Client{
			Timeout: 2 * time.Minute,
		},
	}
}

// ServerError is the Port API error envelope (serverError schema).
type ServerError struct {
	OK        bool   `json:"ok"`
	ErrorCode string `json:"error"`
	Message   string `json:"message"`
	TraceID   string `json:"-"`
}

func (e *ServerError) Error() string {
	if e.Message != "" {
		if e.TraceID != "" {
			return fmt.Sprintf("%s (trace_id=%s)", e.Message, e.TraceID)
		}
		return e.Message
	}
	return e.ErrorCode
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}

	var reqBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		reqBody = bytes.NewReader(encoded)
	}

	reqURL := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling Port API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(resp.Body)
	traceID := resp.Header.Get("X-Trace-Id")

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}

	if resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" {
		c.tokenMu.Lock()
		c.accessToken = ""
		c.tokenExpiry = time.Time{}
		c.tokenMu.Unlock()
		token, tokenErr := c.bearerToken(ctx)
		if tokenErr == nil {
			return c.redo(ctx, method, path, body, token)
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var se ServerError
		_ = json.Unmarshal(raw, &se)
		se.TraceID = traceID
		if se.Message == "" {
			se.Message = fmt.Sprintf("Port API returned HTTP %d", resp.StatusCode)
		}
		switch resp.StatusCode {
		case http.StatusConflict:
			return nil, fmt.Errorf("%w: %s", ErrConflict, se.Error())
		case http.StatusPreconditionFailed:
			return nil, fmt.Errorf("workflow precondition failed: %s", se.Error())
		default:
			return nil, &se
		}
	}

	return raw, nil
}

func (c *Client) redo(ctx context.Context, method, path string, body any, token string) ([]byte, error) {
	var reqBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reqBody = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var se ServerError
		_ = json.Unmarshal(raw, &se)
		se.TraceID = resp.Header.Get("X-Trace-Id")
		return nil, &se
	}
	return raw, nil
}

func (c *Client) bearerToken(ctx context.Context) (string, error) {
	if c.staticToken != "" {
		return c.staticToken, nil
	}

	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()

	if c.accessToken != "" && time.Now().Before(c.tokenExpiry) {
		return c.accessToken, nil
	}

	payload := map[string]string{
		"clientId":     c.clientID,
		"clientSecret": c.clientSecret,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/access_token", bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("authenticating with Port: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var se ServerError
		_ = json.Unmarshal(raw, &se)
		se.TraceID = resp.Header.Get("X-Trace-Id")
		if se.Message == "" {
			se.Message = fmt.Sprintf("authentication failed (HTTP %d)", resp.StatusCode)
		}
		return "", &se
	}

	var auth struct {
		OK          bool   `json:"ok"`
		AccessToken string `json:"accessToken"`
		ExpiresIn   int64  `json:"expiresIn"`
	}
	if err := json.Unmarshal(raw, &auth); err != nil {
		return "", fmt.Errorf("decoding auth response: %w", err)
	}
	if !auth.OK || auth.AccessToken == "" {
		return "", errors.New("Port authentication response missing access token")
	}

	c.accessToken = auth.AccessToken
	if auth.ExpiresIn > 60 {
		c.tokenExpiry = time.Now().Add(time.Duration(auth.ExpiresIn-30) * time.Second)
	} else {
		c.tokenExpiry = time.Now().Add(2*time.Hour + 30*time.Minute)
	}
	return c.accessToken, nil
}

// Do exposes authenticated HTTP for unit tests.
func (c *Client) Do(ctx context.Context, method, path string, body any) ([]byte, error) {
	return c.do(ctx, method, path, body)
}
