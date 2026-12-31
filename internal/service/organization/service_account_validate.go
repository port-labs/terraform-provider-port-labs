// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// serviceAccountIdentifierPattern is the entity identifier grammar of the Port API (without its lookahead, which
// RE2 does not have: "." and ".." are rejected separately).
var serviceAccountIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/='-]+$`)

// serviceAccountSecretNamePattern is the part of the organization secret name grammar a base name may use.
var serviceAccountSecretNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

const (
	serviceAccountIdentifierMaxLength = 1000
	serviceAccountIdentifierDomain    = "@serviceaccounts.getport.io"
)

// validateServiceAccountIdentifier checks an identifier in a fixed order. Each message states the rule and the
// received value (or its length, for a length rule).
func validateServiceAccountIdentifier(id string) error {
	n := utf8.RuneCountInString(id)
	switch {
	case n == 0:
		return errors.New("must not be empty, got an empty string")
	case n > serviceAccountIdentifierMaxLength:
		return fmt.Errorf("must be at most %d characters, got %d characters", serviceAccountIdentifierMaxLength, n)
	case id == "." || id == "..":
		return fmt.Errorf("must not be \".\" or \"..\", got %q", id)
	case !serviceAccountIdentifierPattern.MatchString(id):
		return fmt.Errorf("may only contain letters, digits and the characters @ _ . + : \\ / = ' -, got %q", id)
	case strings.Count(id, "@") != 1:
		return fmt.Errorf("must contain exactly one \"@\", got %d in %q", strings.Count(id, "@"), id)
	case !strings.HasSuffix(id, serviceAccountIdentifierDomain) || id == serviceAccountIdentifierDomain:
		return fmt.Errorf("must be a name followed by %q, got %q", serviceAccountIdentifierDomain, id)
	}
	for _, r := range id {
		if unicode.IsUpper(r) {
			return fmt.Errorf("must not contain upper-case letters, got %q", id)
		}
	}
	return nil
}

type serviceAccountIdentifierValidator struct{}

func (serviceAccountIdentifierValidator) Description(context.Context) string {
	return "value must be 1 to 1000 characters, use only letters, digits and @ _ . + : \\ / = ' -, contain exactly one @, end with @serviceaccounts.getport.io, and have no upper-case letter"
}

func (v serviceAccountIdentifierValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (serviceAccountIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateServiceAccountIdentifier(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid service account identifier", fmt.Sprintf("The identifier %s.", err))
	}
}

// validateServiceAccountSecretName checks the base name of the hand-off secrets.
func validateServiceAccountSecretName(name string) error {
	n := utf8.RuneCountInString(name)
	switch {
	case n == 0:
		return errors.New("must not be empty, got an empty string")
	case n > portclient.ServiceAccountHandoffMaxBaseLength:
		return fmt.Errorf("must be at most %d characters, got %d characters", portclient.ServiceAccountHandoffMaxBaseLength, n)
	case !serviceAccountSecretNamePattern.MatchString(name):
		return fmt.Errorf("may only contain letters, digits, \"_\" and \"-\", got %q", name)
	}
	return nil
}

type serviceAccountSecretNameValidator struct{}

func (serviceAccountSecretNameValidator) Description(context.Context) string {
	return "value must be 1 to 86 characters and use only letters, digits, _ and -"
}

func (v serviceAccountSecretNameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (serviceAccountSecretNameValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateServiceAccountSecretName(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid credentials secret name", fmt.Sprintf("The credentials secret name %s.", err))
	}
}

// checkServiceAccountType refuses an entity that is not a service account, so a human user can never be read
// into state, imported or deleted by this resource.
func checkServiceAccountType(e *portclient.ServiceAccountEntity) error {
	if e.Properties.PortType == portclient.ServiceAccountPortType {
		return nil
	}
	return fmt.Errorf("%q is a Port user, not a service account. port_service_account manages only service accounts (port_type %q)",
		e.Identifier, portclient.ServiceAccountPortType)
}

// serviceAccountManagedAttributes are the attributes a Port error message can name.
var serviceAccountManagedAttributes = []string{"identifier", "title", "port_role", "moderated_blueprints"}

var serviceAccountManagedAttributePatterns = func() map[string]*regexp.Regexp {
	out := make(map[string]*regexp.Regexp, len(serviceAccountManagedAttributes))
	for _, name := range serviceAccountManagedAttributes {
		out[name] = regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	}
	return out
}()

// serviceAccountAddError adds a diagnostic for an API or transport error. A 400, 413 or 422 that names a managed
// attribute becomes an attribute error on it; 403 names the permission that is missing; a 404 while creating
// says the _user blueprint may be missing. Everything else is a plain error with the status, Port's message
// and the trace id. Port's message is never reworded: the attribute match runs on a lower-cased copy, and any
// text added for the user goes after it. No diagnostic holds a response body.
func serviceAccountAddError(diags *diag.Diagnostics, summary string, err error, creating bool) {
	message := err.Error()
	var apiErr *portclient.ServiceAccountError
	if errors.As(err, &apiErr) {
		message = apiErr.Error()
		switch apiErr.Status {
		case http.StatusForbidden:
			message += ". Managing service accounts requires a Port credential with permission to create and delete users (_user entities)."
		case http.StatusNotFound:
			if creating {
				message += ". The _user blueprint was not found or is not accessible to this credential."
			}
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			lower := strings.ToLower(apiErr.Message)
			for _, name := range serviceAccountManagedAttributes {
				if serviceAccountManagedAttributePatterns[name].MatchString(lower) {
					diags.AddAttributeError(path.Root(name), summary, message)
					return
				}
			}
		}
	}
	diags.AddError(summary, message)
}
