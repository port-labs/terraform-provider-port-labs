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
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultFolderSidebar is the catalog sidebar used when none is specified.
const DefaultFolderSidebar = "catalog"

const (
	// folderMaxRateAttempts bounds how often one request is sent while Port answers 429.
	folderMaxRateAttempts = 6
	// folderMaxServerAttempts bounds how often an idempotent request is sent while Port answers 5xx or the
	// connection fails. A POST is never sent twice for that reason.
	folderMaxServerAttempts = 3
	// folderMaxWait caps every single wait between two attempts.
	folderMaxWait = 60 * time.Second
	// folderBackoffCap caps the exponential backoff that is used when Port sends no wait hint.
	folderBackoffCap = 30 * time.Second
	// folderEpochSeconds tells an epoch timestamp from a number of seconds in x-ratelimit-reset.
	folderEpochSeconds = 1_000_000_000
)

// Package-level settings. Variables so that unit tests can shorten them; the defaults are the production values.
var (
	// FolderSettleMaxWait bounds how long a write waits for the values the configuration sets to show up in
	// the sidebar (read-after-write, standards §8).
	FolderSettleMaxWait = 2 * time.Minute
	// FolderSettleInterval is the pause between two reads while waiting.
	FolderSettleInterval = 500 * time.Millisecond

	folderRetryBase = time.Second
	folderSleep     = folderSleepContext
)

// ErrFolderDuplicate is returned when a sidebar holds more than one folder with the requested identifier.
var ErrFolderDuplicate = errors.New("port: sidebar holds more than one folder with this identifier")

// ErrFolderNotSettled is returned when the values a write sent do not show up within FolderSettleMaxWait.
var ErrFolderNotSettled = errors.New("port: folder did not settle")

// Folder is a sidebar folder.
type Folder struct {
	Identifier string  `json:"identifier"`
	Title      string  `json:"title,omitempty"`
	Parent     *string `json:"parent,omitempty"`
	After      *string `json:"after,omitempty"`
	Icon       *string `json:"icon,omitempty"`
}

// FolderAPIError is a non-2xx answer of the Port API for a folder or sidebar request. It wraps ErrNotFound for
// 404 and ErrConflict for 409.
type FolderAPIError struct {
	StatusCode int
	Code       string
	Message    string
	TraceID    string
	cause      error
}

// Error describes the status, Port's message and the trace id.
func (e *FolderAPIError) Error() string {
	msg := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, e.Message)
	if e.TraceID != "" {
		msg += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return msg
}

// Unwrap exposes ErrNotFound for 404 and ErrConflict for 409.
func (e *FolderAPIError) Unwrap() error { return e.cause }

func newFolderAPIError(status int, header http.Header, raw []byte) *FolderAPIError {
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &payload)
	message := payload.Message
	if message == "" {
		message = payload.Error
	}
	if message == "" {
		message = http.StatusText(status)
	}
	apiErr := &FolderAPIError{StatusCode: status, Code: payload.Error, Message: message, TraceID: header.Get("X-Trace-Id")}
	switch status {
	case http.StatusNotFound:
		apiErr.cause = ErrNotFound
	case http.StatusConflict:
		apiErr.cause = ErrConflict
	}
	return apiErr
}

// folderServerStatus reports a status that says Port failed, not the request.
func folderServerStatus(status int) bool {
	return status == http.StatusInternalServerError || status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

// doFolder sends one folder or sidebar request. It refreshes the token once on 401 and replays 429 with backoff
// for every method, a POST included (Port rejects a 429 before processing it). A 5xx answer or a connection
// error is replayed only for idempotent methods; a POST is sent once, because after a 5xx the folder may or may
// not exist.
func (c *Client) doFolder(ctx context.Context, method, path string, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		payload = encoded
	}
	idempotent := method != http.MethodPost

	refreshed := false
	rateAttempt, serverAttempt := 1, 1
	for {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if payload != nil {
			reader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if idempotent && serverAttempt < folderMaxServerAttempts && ctx.Err() == nil {
				if sleepErr := folderSleep(ctx, folderBackoff(serverAttempt)); sleepErr != nil {
					return nil, sleepErr
				}
				serverAttempt++
				continue
			}
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("reading Port API response: %w", readErr)
		}

		if resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" && !refreshed {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests && rateAttempt < folderMaxRateAttempts {
			if sleepErr := folderSleep(ctx, folderRetryDelay(resp.Header, rateAttempt)); sleepErr != nil {
				return nil, sleepErr
			}
			rateAttempt++
			continue
		}
		if idempotent && folderServerStatus(resp.StatusCode) && serverAttempt < folderMaxServerAttempts {
			if sleepErr := folderSleep(ctx, folderBackoff(serverAttempt)); sleepErr != nil {
				return nil, sleepErr
			}
			serverAttempt++
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, newFolderAPIError(resp.StatusCode, resp.Header, raw)
		}
		return raw, nil
	}
}

// folderBackoff is the exponential wait before attempt+1: the retry base, doubled per attempt, capped.
func folderBackoff(attempt int) time.Duration {
	wait := folderRetryBase << (attempt - 1)
	if wait > folderBackoffCap || wait <= 0 {
		wait = folderBackoffCap
	}
	return wait
}

// folderRetryDelay is how long to wait before the next try of a 429 answer: Retry-After (seconds or an HTTP
// date), else x-ratelimit-reset (seconds, or an epoch timestamp), else exponential backoff. Port does not
// always send the headers, so none of them is required.
func folderRetryDelay(header http.Header, attempt int) time.Duration {
	wait := folderBackoff(attempt)
	if v := strings.TrimSpace(header.Get("Retry-After")); v != "" {
		if seconds, err := strconv.ParseInt(v, 10, 64); err == nil && seconds >= 0 {
			wait = time.Duration(seconds) * time.Second
		} else if at, err := http.ParseTime(v); err == nil {
			wait = time.Until(at)
		}
	} else if v := strings.TrimSpace(header.Get("X-Ratelimit-Reset")); v != "" {
		if seconds, err := strconv.ParseInt(v, 10, 64); err == nil && seconds >= 0 {
			if seconds > folderEpochSeconds {
				wait = time.Until(time.Unix(seconds, 0))
			} else {
				wait = time.Duration(seconds) * time.Second
			}
		}
	}
	if wait < 0 {
		wait = 0
	}
	if wait > folderMaxWait {
		wait = folderMaxWait
	}
	return wait
}

func folderSleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func folderSidebarPath(sidebar string) string {
	return "/v1/sidebars/" + url.PathEscape(folderSidebarOrDefault(sidebar))
}

func folderPath(sidebar, identifier string) string {
	return folderSidebarPath(sidebar) + "/folders/" + url.PathEscape(identifier)
}

func folderSidebarOrDefault(sidebar string) string {
	if sidebar == "" {
		return DefaultFolderSidebar
	}
	return sidebar
}

type folderSidebarItem struct {
	Identifier  string `json:"identifier"`
	Title       string `json:"title"`
	Sidebar     string `json:"sidebar"`
	Parent      string `json:"parent"`
	After       string `json:"after"`
	Icon        string `json:"icon"`
	SidebarType string `json:"sidebarType"`
}

type folderSidebarDocument struct {
	Identifier string              `json:"identifier"`
	Items      []folderSidebarItem `json:"items"`
}

// The sidebar cache serves resource and data source reads of one run from a single GET of the sidebar. Entries
// are keyed by the client pointer value and the sidebar, never by a formatted address (a reused address would
// serve another client's entry). Every write bumps the generation of its entry before and after the request,
// and a fetch stores its result only when the generation did not change while it ran, so a read that started
// before a write can never cache the sidebar from before it.
type folderCacheKey struct {
	client  *Client
	sidebar string
}

type folderCacheEntry struct {
	generation uint64
	document   *folderSidebarDocument
}

var (
	folderCacheMu      sync.Mutex
	folderSidebarCache = map[folderCacheKey]*folderCacheEntry{}
)

func folderCacheEntryLocked(key folderCacheKey) *folderCacheEntry {
	entry, ok := folderSidebarCache[key]
	if !ok {
		entry = &folderCacheEntry{}
		folderSidebarCache[key] = entry
	}
	return entry
}

func folderCacheBump(c *Client, sidebar string) {
	folderCacheMu.Lock()
	defer folderCacheMu.Unlock()
	entry := folderCacheEntryLocked(folderCacheKey{client: c, sidebar: sidebar})
	entry.generation++
	entry.document = nil
}

// getFolderSidebar reads the sidebar. With useCache it serves a cached document when one exists; the result is
// stored under the generation rule in either case.
func (c *Client) getFolderSidebar(ctx context.Context, sidebar string, useCache bool) (*folderSidebarDocument, error) {
	key := folderCacheKey{client: c, sidebar: sidebar}
	folderCacheMu.Lock()
	entry := folderCacheEntryLocked(key)
	if useCache && entry.document != nil {
		doc := entry.document
		folderCacheMu.Unlock()
		return doc, nil
	}
	started := entry.generation
	folderCacheMu.Unlock()

	raw, err := c.doFolder(ctx, http.MethodGet, folderSidebarPath(sidebar), nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		OK      bool                   `json:"ok"`
		Sidebar *folderSidebarDocument `json:"sidebar"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding sidebar response: %w", err)
	}
	if !envelope.OK || envelope.Sidebar == nil {
		return nil, errors.New("unexpected sidebar response: ok is false or the sidebar is missing")
	}

	folderCacheMu.Lock()
	if current := folderCacheEntryLocked(key); current.generation == started {
		current.document = envelope.Sidebar
	}
	folderCacheMu.Unlock()
	return envelope.Sidebar, nil
}

func folderFromSidebarItem(item folderSidebarItem) *Folder {
	f := &Folder{Identifier: item.Identifier, Title: item.Title}
	if item.Parent != "" {
		parent := item.Parent
		f.Parent = &parent
	}
	if item.After != "" {
		after := item.After
		f.After = &after
	}
	if item.Icon != "" {
		icon := item.Icon
		f.Icon = &icon
	}
	return f
}

// findFolder selects the folder item with the identifier. Pages share the item list and are ignored.
func findFolder(doc *folderSidebarDocument, sidebar, identifier string) (*Folder, error) {
	var found *Folder
	for _, item := range doc.Items {
		if item.SidebarType != "folder" || item.Identifier != identifier {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("%w: folder %q in sidebar %q", ErrFolderDuplicate, identifier, sidebar)
		}
		found = folderFromSidebarItem(item)
	}
	if found == nil {
		return nil, ErrNotFound
	}
	return found, nil
}

// GetFolder locates a folder by scanning the sidebar document (Port has no single-folder GET). The sidebar may
// come from the per-run cache. A folder that is not in the sidebar is ErrNotFound, like an unknown sidebar.
func (c *Client) GetFolder(ctx context.Context, sidebar, identifier string) (*Folder, error) {
	sidebar = folderSidebarOrDefault(sidebar)
	doc, err := c.getFolderSidebar(ctx, sidebar, true)
	if err != nil {
		return nil, err
	}
	return findFolder(doc, sidebar, identifier)
}

// GetFolderFresh is GetFolder without the cache. Reads that follow a write use it.
func (c *Client) GetFolderFresh(ctx context.Context, sidebar, identifier string) (*Folder, error) {
	sidebar = folderSidebarOrDefault(sidebar)
	doc, err := c.getFolderSidebar(ctx, sidebar, false)
	if err != nil {
		return nil, err
	}
	return findFolder(doc, sidebar, identifier)
}

// decodeFolderWrite returns the folder of a write response, or nil when the response has none that can be used.
func decodeFolderWrite(raw []byte) *Folder {
	var envelope struct {
		OK     bool    `json:"ok"`
		Folder *Folder `json:"folder"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || !envelope.OK || envelope.Folder == nil || envelope.Folder.Identifier == "" {
		return nil
	}
	return envelope.Folder
}

// CreateFolder adds a folder to a sidebar. It sends one POST and never replays it after a 5xx. The returned
// folder is nil when Port answered 2xx without a usable folder.
func (c *Client) CreateFolder(ctx context.Context, sidebar string, body map[string]any) (*Folder, error) {
	sidebar = folderSidebarOrDefault(sidebar)
	folderCacheBump(c, sidebar)
	defer folderCacheBump(c, sidebar)
	raw, err := c.doFolder(ctx, http.MethodPost, folderSidebarPath(sidebar)+"/folders", body)
	if err != nil {
		return nil, err
	}
	return decodeFolderWrite(raw), nil
}

// UpdateFolder sends one sparse PATCH. The returned folder is nil when Port answered 2xx without a usable folder.
func (c *Client) UpdateFolder(ctx context.Context, sidebar, identifier string, body map[string]any) (*Folder, error) {
	sidebar = folderSidebarOrDefault(sidebar)
	folderCacheBump(c, sidebar)
	defer folderCacheBump(c, sidebar)
	raw, err := c.doFolder(ctx, http.MethodPatch, folderPath(sidebar, identifier), body)
	if err != nil {
		return nil, err
	}
	return decodeFolderWrite(raw), nil
}

// DeleteFolder removes a folder. A folder that is already gone is success.
func (c *Client) DeleteFolder(ctx context.Context, sidebar, identifier string) error {
	sidebar = folderSidebarOrDefault(sidebar)
	folderCacheBump(c, sidebar)
	defer folderCacheBump(c, sidebar)
	_, err := c.doFolder(ctx, http.MethodDelete, folderPath(sidebar, identifier), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// WaitFolderSettled reads the sidebar without the cache until settled reports true for the folder, for at most
// FolderSettleMaxWait. It returns the last folder it saw (nil when the folder never showed up) and
// ErrFolderNotSettled on timeout. A sidebar that answers 404 is an error, never "not settled": the folder was
// just written, so an unknown sidebar must not be taken for a removal.
func (c *Client) WaitFolderSettled(ctx context.Context, sidebar, identifier string, settled func(*Folder) bool) (*Folder, error) {
	deadline := time.Now().Add(FolderSettleMaxWait)
	var last *Folder
	for {
		folder, err := c.GetFolderFresh(ctx, sidebar, identifier)
		switch {
		case err == nil:
			last = folder
			if settled(folder) {
				return folder, nil
			}
		case errors.Is(err, ErrNotFound) && !IsFolderSidebarMissing(err):
			// The folder is not listed yet: keep waiting.
		default:
			return last, err
		}
		if !time.Now().Before(deadline) {
			return last, ErrFolderNotSettled
		}
		if err := folderSleep(ctx, FolderSettleInterval); err != nil {
			return last, err
		}
	}
}

// IsFolderSidebarMissing reports whether err is Port answering 404 for the sidebar itself. A sidebar that does
// not list the folder is ErrNotFound without this.
func IsFolderSidebarMissing(err error) bool {
	var apiErr *FolderAPIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}
