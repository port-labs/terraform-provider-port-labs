// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// actionMarshalJSON encodes a decoded JSON document canonically (sorted keys, no HTML escaping, no trailing newline).
func actionMarshalJSON(doc any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// expandAction builds the complete request body of POST and PUT /v1/actions from the values. A null or unknown
// attribute is not sent, so removing an optional argument clears it through the PUT, and a value Port computes is never
// sent unless the user configured it. incomplete is true when something was unknown or not valid JSON: the body is then
// not a whole definition and is not validated as one.
func expandAction(v actionValues) (body map[string]any, incomplete bool) {
	st := &actionExpandState{}
	body = map[string]any{}
	for _, s := range []struct {
		key   string
		value types.String
	}{{"identifier", v.Identifier}, {"title", v.Title}, {"icon", v.Icon}, {"description", v.Description}} {
		switch {
		case s.value.IsUnknown():
			st.incomplete = true
		case !s.value.IsNull():
			body[s.key] = s.value.ValueString()
		}
	}
	for _, u := range []struct {
		key   string
		spec  *actionField
		value attr.Value
	}{
		{"trigger", actionSpecTrigger, v.Trigger},
		{"invocationMethod", actionSpecInvocationMethod, v.InvocationMethod},
		{"requiredApproval", actionSpecRequiredApproval, v.RequiredApproval},
		{"approvalNotification", actionSpecApprovalNotification, v.ApprovalNotification},
	} {
		if val, ok := u.spec.expand(u.value, st); ok {
			body[u.key] = val
		}
	}
	for _, b := range []struct {
		key   string
		value types.Bool
	}{{"publish", v.Publish}, {"allowAnyoneToViewRuns", v.AllowAnyoneToViewRuns}} {
		switch {
		case b.value.IsUnknown():
			st.incomplete = true
		case !b.value.IsNull():
			body[b.key] = b.value.ValueBool()
		}
	}
	return body, st.incomplete
}

func actionRawDocument(raw json.RawMessage) (any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	return actionDecodeJSON(string(raw))
}

func actionOptionalString(s *string) types.String {
	if s == nil || *s == "" {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

func actionOptionalBool(b *bool) types.Bool {
	if b == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*b)
}

func actionTimestamp(name string, s *string) (timetypes.RFC3339, error) {
	if s == nil || *s == "" {
		return timetypes.NewRFC3339Null(), nil
	}
	if _, err := time.Parse(time.RFC3339, *s); err != nil {
		return timetypes.NewRFC3339Null(), fmt.Errorf("%s: %q is not an RFC 3339 timestamp: %w", name, *s, err)
	}
	return timetypes.NewRFC3339ValueMust(*s), nil
}

// flattenAction turns a Port action into Terraform values: the one flatten behind Create, Read, Update, import, the data
// source and the list resource. prior only decides representation (it keeps a JSON string that means
// the same, and an empty collection the user configured); it never fills a value Port did not return. It fails closed:
// an unknown variant, a missing definition or a different identifier is an error, never an empty state.
// wantIdentifier is the identifier that was asked for; empty skips that check (a list returns every identifier).
func flattenAction(action *portclient.Action, wantIdentifier string, prior *actionValues) (actionValues, error) {
	if action == nil {
		return actionValues{}, fmt.Errorf("the Port response has no action")
	}
	if action.Identifier == "" {
		return actionValues{}, fmt.Errorf("the Port response has no identifier")
	}
	if wantIdentifier != "" && action.Identifier != wantIdentifier {
		return actionValues{}, fmt.Errorf("asked Port for action %q and it returned action %q", wantIdentifier, action.Identifier)
	}
	var p actionValues
	if prior != nil {
		p = *prior
	}

	out := actionValues{
		Identifier:            types.StringValue(action.Identifier),
		Title:                 actionOptionalString(action.Title),
		Icon:                  actionOptionalString(action.Icon),
		Description:           actionOptionalString(action.Description),
		Publish:               actionOptionalBool(action.Publish),
		AllowAnyoneToViewRuns: actionOptionalBool(action.AllowAnyoneToViewRuns),
		CreatedBy:             actionOptionalString(action.CreatedBy),
		UpdatedBy:             actionOptionalString(action.UpdatedBy),
	}
	var err error
	if out.CreatedAt, err = actionTimestamp("createdAt", action.CreatedAt); err != nil {
		return actionValues{}, err
	}
	if out.UpdatedAt, err = actionTimestamp("updatedAt", action.UpdatedAt); err != nil {
		return actionValues{}, err
	}

	for _, u := range []struct {
		name     string
		required bool
		raw      json.RawMessage
		spec     *actionField
		prior    types.Object
		target   *types.Object
	}{
		{"trigger", true, action.Trigger, actionSpecTrigger, p.Trigger, &out.Trigger},
		{"invocationMethod", true, action.InvocationMethod, actionSpecInvocationMethod, p.InvocationMethod, &out.InvocationMethod},
		{"requiredApproval", false, action.RequiredApproval, actionSpecRequiredApproval, p.RequiredApproval, &out.RequiredApproval},
		{"approvalNotification", false, action.ApprovalNotification, actionSpecApprovalNotification, p.ApprovalNotification, &out.ApprovalNotification},
	} {
		doc, err := actionRawDocument(u.raw)
		if err != nil {
			return actionValues{}, fmt.Errorf("the Port response has an invalid %s: %w", u.name, err)
		}
		if doc == nil && u.required {
			return actionValues{}, fmt.Errorf("the Port response for action %q has no %s", action.Identifier, u.name)
		}
		var priorValue attr.Value
		if !u.prior.IsNull() && !u.prior.IsUnknown() {
			priorValue = u.prior
		}
		value, err := u.spec.flatten(doc, priorValue)
		if err != nil {
			return actionValues{}, fmt.Errorf("reading the %s of action %q: %w", u.name, action.Identifier, err)
		}
		*u.target = value.(types.Object)
	}
	return out, nil
}
