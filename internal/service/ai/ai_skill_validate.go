// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// aiSkillIdentifierPattern is the entity identifier grammar of the Port API (without its lookahead, which RE2
// does not have: "." and ".." are rejected separately).
var aiSkillIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/='-]+$`)

// aiSkillNamePattern is the pattern of the name property of the _ai_skill blueprint.
var aiSkillNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// aiSkillTeamNamePattern is the Port team name grammar.
var aiSkillTeamNamePattern = regexp.MustCompile(`^[^;#/\?\s][^;#/\?]*[^;#/\?\s]$`)

const aiSkillIdentifierMaxLength = 1000

// validateAiSkillIdentifier checks an entity identifier against the Port API grammar and length.
func validateAiSkillIdentifier(id string) error {
	n := utf8.RuneCountInString(id)
	switch {
	case n == 0:
		return errors.New("must not be empty")
	case n > aiSkillIdentifierMaxLength:
		return fmt.Errorf("must be at most %d characters, got %d", aiSkillIdentifierMaxLength, n)
	case id == "." || id == "..":
		return errors.New("must not be \".\" or \"..\"")
	case !aiSkillIdentifierPattern.MatchString(id):
		return errors.New("may only contain letters, digits and the characters @ _ . + : \\ / = ' -")
	}
	return nil
}

type aiSkillIdentifierValidator struct{}

func (aiSkillIdentifierValidator) Description(context.Context) string {
	return "value must be a valid AI skill identifier (1 to 1000 characters)"
}

func (v aiSkillIdentifierValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (aiSkillIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateAiSkillIdentifier(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid AI skill identifier", fmt.Sprintf("The identifier %s.", err))
	}
}

// validateAiSkillMetadata checks that a JSON document is an object with at least one key.
func validateAiSkillMetadata(raw string) error {
	var doc any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return fmt.Errorf("is not valid JSON: %w", err)
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return errors.New("must be a JSON object")
	}
	if len(obj) == 0 {
		return errors.New("must contain at least one key")
	}
	return nil
}

type aiSkillMetadataValidator struct{}

func (aiSkillMetadataValidator) Description(context.Context) string {
	return "value must be a JSON object with at least one key"
}

func (v aiSkillMetadataValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (aiSkillMetadataValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	// A string that is not JSON at all is reported by the JSON type itself.
	var probe any
	if json.Unmarshal([]byte(req.ConfigValue.ValueString()), &probe) != nil {
		return
	}
	if err := validateAiSkillMetadata(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid AI skill metadata", fmt.Sprintf("The metadata %s.", err))
	}
}

// aiSkillManagedProperties are the blueprint properties the resource manages, which are also its attribute names.
var aiSkillManagedProperties = []string{
	"name", "description", "instructions", "license", "compatibility", "allowed_tools", "metadata", "files",
	"expose_through_port_ai", "expose_through_port_mcp",
}

var aiSkillManagedPropertyPatterns = func() map[string]*regexp.Regexp {
	out := make(map[string]*regexp.Regexp, len(aiSkillManagedProperties))
	for _, name := range aiSkillManagedProperties {
		out[name] = regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	}
	return out
}()

// aiSkillAddError adds a diagnostic for an API or transport error. A 400, 413 or 422 that names a managed
// property becomes an attribute error on that property; 403 names the roles that may write; a 404 while
// creating says the blueprint may be missing. Everything else is a plain error with Port's message and trace id.
func aiSkillAddError(diags *diag.Diagnostics, summary string, err error, creating bool) {
	message := err.Error()
	var apiErr *portclient.AISkillAPIError
	if errors.As(err, &apiErr) {
		message = apiErr.Error()
		switch apiErr.StatusCode {
		case http.StatusForbidden:
			message += ". Managing AI skills requires a Port credential with the Admin or _ai_skill-moderator role."
		case http.StatusNotFound:
			if creating {
				message += ". The _ai_skill blueprint may be missing from this organization, or the credential may not be allowed to see it."
			}
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			lower := strings.ToLower(apiErr.Message)
			for _, name := range aiSkillManagedProperties {
				if aiSkillManagedPropertyPatterns[name].MatchString(lower) {
					diags.AddAttributeError(path.Root(name), summary, message)
					return
				}
			}
		}
	}
	diags.AddError(summary, message)
}
