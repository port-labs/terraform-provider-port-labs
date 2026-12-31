// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// blueprintRelationOwnedKey is the private-state key recording the one blueprint key this resource owns,
// `relations.<identifier>`.
const blueprintRelationOwnedKey = "owned_relation_key"

type blueprintRelationPrivateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type blueprintRelationPrivateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// blueprintRelationValues are the attributes Port stores for a relation. Resource, data source, Create,
// Read, Update and Import all flatten through blueprintRelationValuesFrom.
type blueprintRelationValues struct {
	Target      types.String
	Title       types.String
	Description types.String
	Many        types.Bool
	Required    types.Bool
}

// blueprintRelationValuesFrom is the one flatten. Port omits title and description when they are unset and
// may send them empty or null; all of these are a known null in state. The relation fields
// `type` and `union` are not modelled and never reach state.
func blueprintRelationValuesFrom(relation *portclient.BlueprintRelation) blueprintRelationValues {
	return blueprintRelationValues{
		Target:      types.StringValue(relation.Target),
		Title:       blueprintRelationOptionalString(relation.Title),
		Description: blueprintRelationOptionalString(relation.Description),
		Many:        types.BoolValue(relation.Many),
		Required:    types.BoolValue(relation.Required),
	}
}

func blueprintRelationOptionalString(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func (m *blueprintRelationResourceModel) applyValues(values blueprintRelationValues) {
	m.Target = values.Target
	m.Title = values.Title
	m.Description = values.Description
	m.Many = values.Many
	m.Required = values.Required
}

func (values blueprintRelationValues) dataSourceModel(blueprint, identifier types.String) blueprintRelationDataSourceModel {
	return blueprintRelationDataSourceModel{
		Blueprint:   blueprint,
		Description: values.Description,
		Identifier:  identifier,
		Many:        values.Many,
		Required:    values.Required,
		Target:      values.Target,
		Title:       values.Title,
	}
}

// expandBlueprintRelation builds the whole relation object from the plan. Port requires target, many and
// required in it, so an unset many or required takes the prior state value, else the API default `false`.
// An unset title or description keeps the value already in state: removal from configuration never clears
// them.
func expandBlueprintRelation(plan, prior blueprintRelationResourceModel) portclient.BlueprintRelationInput {
	return portclient.BlueprintRelationInput{
		Target:      plan.Target.ValueString(),
		Many:        blueprintRelationBool(plan.Many, prior.Many),
		Required:    blueprintRelationBool(plan.Required, prior.Required),
		Title:       blueprintRelationString(plan.Title, prior.Title),
		Description: blueprintRelationString(plan.Description, prior.Description),
	}
}

func blueprintRelationBool(planned, prior types.Bool) bool {
	if !planned.IsNull() && !planned.IsUnknown() {
		return planned.ValueBool()
	}
	return !prior.IsNull() && !prior.IsUnknown() && prior.ValueBool()
}

func blueprintRelationString(planned, prior types.String) *string {
	for _, candidate := range []types.String{planned, prior} {
		if !candidate.IsNull() && !candidate.IsUnknown() && candidate.ValueString() != "" {
			value := candidate.ValueString()
			return &value
		}
	}
	return nil
}

func blueprintRelationImportID(blueprint, identifier string) string {
	return blueprint + "," + identifier
}

// parseBlueprintRelationImportID splits `<blueprint>,<identifier>` on the first comma. Neither identifier
// grammar allows a comma, and both allow `:` and `/`, so no other delimiter is safe (port-api section 7).
func parseBlueprintRelationImportID(id string) (blueprint, identifier string, err error) {
	blueprint, identifier, found := strings.Cut(id, ",")
	if !found || blueprint == "" || identifier == "" || strings.Contains(identifier, ",") {
		return "", "", fmt.Errorf("expected an import ID of the form <blueprint>,<identifier>, got %q", id)
	}
	return blueprint, identifier, nil
}

func blueprintRelationSummary(action string, blueprint, identifier types.String) string {
	return fmt.Sprintf("%s port_blueprint_relation (%s)", action, blueprintRelationImportID(blueprint.ValueString(), identifier.ValueString()))
}

// blueprintRelationWriteDiagnostics maps a failed call to diagnostics. Input errors (400, 404, 422) name the
// attribute they concern; authentication, rate-limit and server errors are resource-level.
func blueprintRelationWriteDiagnostics(diags *diag.Diagnostics, summary string, err error) {
	apiErr, ok := asBlueprintRelationAPIError(err)
	if !ok {
		diags.AddError(summary, err.Error())
		return
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		diags.AddAttributeError(blueprintRelationErrorPath(apiErr.StatusCode, apiErr.Message), summary, apiErr.Error())
	default:
		diags.AddError(summary, apiErr.Error())
	}
}

func blueprintRelationErrorPath(status int, message string) path.Path {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "target"):
		return path.Root("target")
	case status == http.StatusNotFound:
		return path.Root("blueprint")
	case strings.Contains(lower, "title"):
		return path.Root("title")
	case strings.Contains(lower, "description"):
		return path.Root("description")
	case strings.Contains(lower, "required"):
		return path.Root("required")
	case strings.Contains(lower, "many"):
		return path.Root("many")
	}
	return path.Root("identifier")
}

func readBlueprintRelationOwnership(ctx context.Context, private blueprintRelationPrivateReader) (string, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, blueprintRelationOwnedKey)
	if diags.HasError() || len(raw) == 0 {
		return "", diags
	}
	var identifier string
	if err := json.Unmarshal(raw, &identifier); err != nil {
		diags.AddError("Reading owned relation key", fmt.Sprintf("private state %q is not a JSON string: %s", blueprintRelationOwnedKey, err))
		return "", diags
	}
	return identifier, diags
}

func writeBlueprintRelationOwnership(ctx context.Context, private blueprintRelationPrivateWriter, identifier string) diag.Diagnostics {
	raw, err := json.Marshal(identifier)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Recording owned relation key", err.Error())
		return diags
	}
	return private.SetKey(ctx, blueprintRelationOwnedKey, raw)
}

func asBlueprintRelationAPIError(err error) (*portclient.BlueprintRelationAPIError, bool) {
	var apiErr *portclient.BlueprintRelationAPIError
	return apiErr, errors.As(err, &apiErr)
}

func blueprintRelationInputEqual(a, b portclient.BlueprintRelationInput) bool {
	return a.Target == b.Target && a.Many == b.Many && a.Required == b.Required &&
		blueprintRelationPointersEqual(a.Title, b.Title) && blueprintRelationPointersEqual(a.Description, b.Description)
}

func blueprintRelationPointersEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
