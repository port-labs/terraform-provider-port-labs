// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// mcpServerIdentifierPattern is the entity identifier grammar of the Port API (without its lookahead, which
// RE2 does not have: "." and ".." are rejected separately).
var mcpServerIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/='-]+$`)

// mcpServerTeamNamePattern is the Port team name grammar.
var mcpServerTeamNamePattern = regexp.MustCompile(`^[^;#/\?\s][^;#/\?]*[^;#/\?\s]$`)

const mcpServerIdentifierMaxLength = 1000

// validateMcpServerIdentifier checks an entity identifier against the Port API grammar and length.
func validateMcpServerIdentifier(id string) error {
	n := utf8.RuneCountInString(id)
	switch {
	case n == 0:
		return errors.New("must not be empty")
	case n > mcpServerIdentifierMaxLength:
		return fmt.Errorf("must be at most %d characters, got %d", mcpServerIdentifierMaxLength, n)
	case id == "." || id == "..":
		return errors.New("must not be \".\" or \"..\"")
	case !mcpServerIdentifierPattern.MatchString(id):
		return errors.New("may only contain letters, digits and the characters @ _ . + : \\ / = ' -")
	}
	return nil
}

// validateMcpServerURL checks that a URL is absolute and has a host.
func validateMcpServerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("is not a valid URL: %w", err)
	}
	if !u.IsAbs() || u.Host == "" {
		return errors.New("must be an absolute URL with a scheme and a host, for example https://mcp.example.com/mcp")
	}
	return nil
}

type mcpServerIdentifierValidator struct{}

func (mcpServerIdentifierValidator) Description(context.Context) string {
	return "value must be a valid MCP server identifier (1 to 1000 characters)"
}

func (v mcpServerIdentifierValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (mcpServerIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateMcpServerIdentifier(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MCP server identifier", fmt.Sprintf("The identifier %s.", err))
	}
}

type mcpServerURLValidator struct{}

func (mcpServerURLValidator) Description(context.Context) string {
	return "value must be an absolute URL with a scheme and a host"
}

func (v mcpServerURLValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (mcpServerURLValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateMcpServerURL(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid MCP server URL", fmt.Sprintf("The URL %s.", err))
	}
}

// mcpServerOAuthConfigValidator rejects an oauth_config object with no child set.
type mcpServerOAuthConfigValidator struct{}

func (mcpServerOAuthConfigValidator) Description(context.Context) string {
	return "at least one of client_id, client_secret, scope and grant_type must be set"
}

func (v mcpServerOAuthConfigValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (mcpServerOAuthConfigValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, v := range req.ConfigValue.Attributes() {
		if !isNullAttr(v) {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Empty oauth_config",
		"oauth_config must set at least one of client_id, client_secret, scope and grant_type. Remove oauth_config to send no OAuth settings.")
}

func isNullAttr(v attr.Value) bool { return v == nil || v.IsNull() }

var mcpServerManagedProperties = []string{"url", "headers", "oauth_config", "allowed_tools", "exposed", "description"}

// mcpServerRedact replaces every secret value, raw and JSON-escaped, with *** (standards section 10).
func mcpServerRedact(text string, secrets []string) string {
	ordered := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if s != "" {
			ordered = append(ordered, s)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, s := range ordered {
		text = strings.ReplaceAll(text, s, "***")
		if escaped := mcpServerJSONEscape(s); escaped != s {
			text = strings.ReplaceAll(text, escaped, "***")
		}
	}
	return text
}

func mcpServerJSONEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '<':
			b.WriteString(`\u003c`)
		case '>':
			b.WriteString(`\u003e`)
		case '&':
			b.WriteString(`\u0026`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// mcpServerAddError adds a diagnostic for an API or transport error with every secret value redacted. A 400 or
// 422 that names a managed property becomes an attribute error on that property; everything else is a plain
// error.
func mcpServerAddError(diags *diag.Diagnostics, summary string, err error, secrets []string) {
	message := err.Error()
	var apiErr *portclient.MCPServerAPIError
	if errors.As(err, &apiErr) {
		message = apiErr.Error()
		switch apiErr.StatusCode {
		case http.StatusForbidden:
			message += ". Managing MCP servers requires a Port credential with the Admin or _mcp_server-moderator role."
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			lower := strings.ToLower(apiErr.Message)
			for _, name := range mcpServerManagedProperties {
				if regexp.MustCompile(`\b` + name + `\b`).MatchString(lower) {
					diags.AddAttributeError(path.Root(name), summary, mcpServerRedact(message, secrets))
					return
				}
			}
		}
	}
	diags.AddError(summary, mcpServerRedact(message, secrets))
}
