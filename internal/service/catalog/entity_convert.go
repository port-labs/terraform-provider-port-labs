// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// entityModel is the model of the port_entity resource.
type entityModel struct {
	Blueprint                    types.String         `tfsdk:"blueprint"`
	Identifier                   types.String         `tfsdk:"identifier"`
	Title                        types.String         `tfsdk:"title"`
	Icon                         types.String         `tfsdk:"icon"`
	Teams                        types.Set            `tfsdk:"teams"`
	Properties                   jsontypes.Normalized `tfsdk:"properties"`
	Relations                    jsontypes.Normalized `tfsdk:"relations"`
	CreateMissingRelatedEntities types.Bool           `tfsdk:"create_missing_related_entities"`
	RunID                        types.String         `tfsdk:"run_id"`
}

// entityDataModel is the model of the port_entity data source.
type entityDataModel struct {
	Blueprint  types.String         `tfsdk:"blueprint"`
	Identifier types.String         `tfsdk:"identifier"`
	Title      types.String         `tfsdk:"title"`
	Icon       types.String         `tfsdk:"icon"`
	Teams      types.Set            `tfsdk:"teams"`
	Properties jsontypes.Normalized `tfsdk:"properties"`
	Relations  jsontypes.Normalized `tfsdk:"relations"`
}

// entityIdentityModel is the resource identity.
type entityIdentityModel struct {
	Blueprint  types.String `tfsdk:"blueprint"`
	Identifier types.String `tfsdk:"identifier"`
}

// entityValues is the one flattened form of an API entity. Create, Read, Update, Import, the data source
// and the list resource all start from it.
type entityValues struct {
	Identifier string
	Title      *string
	Icon       *string
	Teams      []string
	Properties map[string]json.RawMessage
	Relations  map[string]json.RawMessage
}

// flattenEntity is the only place an API entity becomes entityValues.
func flattenEntity(e *portclient.Entity) entityValues {
	v := entityValues{
		Identifier: e.Identifier,
		Title:      e.Title,
		Icon:       e.Icon,
		Teams:      append([]string{}, e.Team...),
		Properties: map[string]json.RawMessage{},
		Relations:  map[string]json.RawMessage{},
	}
	for k, raw := range e.Properties {
		v.Properties[k] = bytes.TrimSpace(raw)
	}
	for k, raw := range e.Relations {
		v.Relations[k] = bytes.TrimSpace(raw)
	}
	return v
}

func entityIsNull(raw json.RawMessage) bool {
	text := bytes.TrimSpace(raw)
	return len(text) == 0 || bytes.Equal(text, []byte("null"))
}

func entityIsEmptyContainer(raw json.RawMessage) bool {
	text := bytes.TrimSpace(raw)
	return bytes.Equal(text, []byte("[]")) || bytes.Equal(text, []byte("{}"))
}

func entityOptionalString(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

func entityTeamsSet(ctx context.Context, teams []string) (types.Set, diag.Diagnostics) {
	return types.SetValueFrom(ctx, types.StringType, append([]string{}, teams...))
}

// entityNonNull returns the keys of m whose value is not JSON null.
func entityNonNull(m map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m))
	for k, raw := range m {
		if !entityIsNull(raw) {
			out[k] = raw
		}
	}
	return out
}

// entityEncodeObject renders a JSON object with sorted keys and compact values.
func entityEncodeObject(m map[string]json.RawMessage) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(m); err != nil {
		return "{}"
	}
	return strings.TrimSpace(buf.String())
}

// entityDecodeObject decodes a properties or relations document; null, unknown and invalid values give no keys.
func entityDecodeObject(v jsontypes.Normalized) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if v.IsNull() || v.IsUnknown() {
		return out
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal([]byte(v.ValueString()), &decoded); err != nil {
		return out
	}
	for k, raw := range decoded {
		out[k] = raw
	}
	return out
}

func entitySortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// entityJSONEqual compares two JSON values by meaning: numbers by numeric value, objects without key order,
// arrays by position. With relation set, top-level arrays are compared as sets of strings.
func entityJSONEqual(a, b json.RawMessage, relation bool) bool {
	x, okX := entityDecodeAny(a)
	y, okY := entityDecodeAny(b)
	if !okX || !okY {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	if relation {
		if xs, ok := x.([]any); ok {
			if ys, ok := y.([]any); ok {
				return entityStringSetEqual(xs, ys)
			}
		}
	}
	return entityValueEqual(x, y)
}

func entityDecodeAny(raw json.RawMessage) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	if err := decoder.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

func entityStringSetEqual(a, b []any) bool {
	toSet := func(items []any) (map[string]bool, bool) {
		set := make(map[string]bool, len(items))
		for _, item := range items {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			set[s] = true
		}
		return set, true
	}
	x, okX := toSet(a)
	y, okY := toSet(b)
	if !okX || !okY || len(x) != len(y) {
		return false
	}
	for s := range x {
		if !y[s] {
			return false
		}
	}
	return true
}

func entityValueEqual(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case json.Number:
		y, ok := b.(json.Number)
		return ok && entityNumberEqual(x, y)
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !entityValueEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			other, present := y[k]
			if !present || !entityValueEqual(v, other) {
				return false
			}
		}
		return true
	}
	return false
}

// entityNumberEqual compares by exact numeric value, so 1 equals 1.0 and 2^63+1 differs from 2^63.
func entityNumberEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	x, okX := entityRat(a)
	y, okY := entityRat(b)
	return okX && okY && x.Cmp(y) == 0
}

func entityRat(n json.Number) (*big.Rat, bool) {
	text := string(n)
	if i := strings.IndexAny(text, "eE"); i >= 0 && len(strings.TrimLeft(text[i+1:], "+-")) > 4 {
		return nil, false // a huge exponent would make big.Rat allocate without bound
	}
	return new(big.Rat).SetString(text)
}

// entityOwned records what Terraform manages inside the entity, in private state. Properties and Relations
// are nil while the attribute is not configured, else the configured keys.
type entityOwned struct {
	V          int      `json:"v"`
	Title      bool     `json:"title"`
	Icon       bool     `json:"icon"`
	Teams      bool     `json:"teams"`
	Properties []string `json:"properties"`
	Relations  []string `json:"relations"`
}

const entityOwnedKey = "entity_owned"

// entityOwnedFromPlan is the set the configuration names.
func entityOwnedFromPlan(plan entityModel) entityOwned {
	owned := entityOwned{V: 1, Title: !plan.Title.IsNull(), Icon: !plan.Icon.IsNull(), Teams: !plan.Teams.IsNull()}
	if !plan.Properties.IsNull() {
		owned.Properties = entitySortedKeys(entityDecodeObject(plan.Properties))
	}
	if !plan.Relations.IsNull() {
		owned.Relations = entitySortedKeys(entityDecodeObject(plan.Relations))
	}
	return owned
}

// entityOwnedUnion keeps everything either record owns.
func entityOwnedUnion(a, b entityOwned) entityOwned {
	merge := func(x, y []string) []string {
		if x == nil && y == nil {
			return nil
		}
		set := map[string]bool{}
		for _, k := range x {
			set[k] = true
		}
		for _, k := range y {
			set[k] = true
		}
		out := make([]string, 0, len(set))
		for k := range set {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	return entityOwned{
		V:          1,
		Title:      a.Title || b.Title,
		Icon:       a.Icon || b.Icon,
		Teams:      a.Teams || b.Teams,
		Properties: merge(a.Properties, b.Properties),
		Relations:  merge(a.Relations, b.Relations),
	}
}

func entityEncodeOwned(o entityOwned) []byte {
	raw, _ := json.Marshal(o)
	return raw
}

// entityReadOwned loads the ownership record; nil means there is none (a fresh import).
func entityReadOwned(ctx context.Context, private interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}) (*entityOwned, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, entityOwnedKey)
	if diags.HasError() || len(raw) == 0 {
		return nil, diags
	}
	var owned entityOwned
	if err := json.Unmarshal(raw, &owned); err != nil {
		diags.AddError("Reading the ownership record of port_entity", fmt.Sprintf("The private state record is not valid: %s. Run terraform apply to record it again.", err))
		return nil, diags
	}
	return &owned, diags
}

// entityRebuildOwned builds the JSON attribute from the owned keys only. A key Port returns with a value
// keeps the prior text when it means the same, else takes Port's value (drift). A key Port lacks is dropped,
// except a configured empty list or object, which Port may report as null.
func entityRebuildOwned(server map[string]json.RawMessage, owned []string, prior jsontypes.Normalized, relations bool) jsontypes.Normalized {
	priorKeys := entityDecodeObject(prior)
	out := map[string]json.RawMessage{}
	for _, key := range owned {
		serverValue, present := server[key]
		present = present && !entityIsNull(serverValue)
		priorValue, hasPrior := priorKeys[key]
		switch {
		case present && hasPrior && entityJSONEqual(priorValue, serverValue, relations):
			out[key] = priorValue
		case present:
			out[key] = serverValue
		case hasPrior && entityIsEmptyContainer(priorValue):
			out[key] = priorValue
		}
	}
	return jsontypes.NewNormalizedValue(entityEncodeObject(out))
}

// entityOwnedModel is the resource projection of Port's entity: only what Terraform owns.
func entityOwnedModel(ctx context.Context, v entityValues, prior entityModel, owned entityOwned) (entityModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	m := prior
	m.Title, m.Icon = types.StringNull(), types.StringNull()
	if owned.Title {
		m.Title = entityOptionalString(v.Title)
	}
	if owned.Icon {
		m.Icon = entityOptionalString(v.Icon)
	}
	m.Teams = types.SetNull(types.StringType)
	if owned.Teams {
		teams, d := entityTeamsSet(ctx, v.Teams)
		diags.Append(d...)
		m.Teams = teams
	}
	m.Properties, m.Relations = jsontypes.NewNormalizedNull(), jsontypes.NewNormalizedNull()
	if owned.Properties != nil {
		m.Properties = entityRebuildOwned(v.Properties, owned.Properties, prior.Properties, false)
	}
	if owned.Relations != nil {
		m.Relations = entityRebuildOwned(v.Relations, owned.Relations, prior.Relations, true)
	}
	return m, diags
}

// entityImportModel is the import projection: every value Port holds, so that import verification sees the
// whole entity, without the null, empty list and empty object values Port adds on its own. Nothing is
// owned until the first apply.
func entityImportModel(ctx context.Context, v entityValues, prior entityModel) (entityModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	m := prior
	m.Title, m.Icon = entityNonEmptyString(v.Title), entityNonEmptyString(v.Icon)
	m.Teams = types.SetNull(types.StringType)
	if len(v.Teams) > 0 {
		teams, d := entityTeamsSet(ctx, v.Teams)
		diags.Append(d...)
		m.Teams = teams
	}
	m.Properties = entityValuesAttribute(entityCanonicalValues(v.Properties, false), true)
	m.Relations = entityValuesAttribute(entityCanonicalValues(v.Relations, true), true)
	return m, diags
}

// entityCanonicalValues re-encodes every value the way Terraform's jsonencode does (compact, object keys sorted,
// numbers as sent), so an imported attribute reads the same as the configuration it came from whatever order or
// spacing Port used. With relations set, a list of identifiers is sorted too: Port does not promise the order of
// the targets of a relation, and the provider treats them as a set. Values that do not decode are kept as sent.
func entityCanonicalValues(m map[string]json.RawMessage, relations bool) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m))
	for k, raw := range m {
		decoded, ok := entityDecodeAny(raw)
		if !ok {
			out[k] = raw
			continue
		}
		if list, isList := decoded.([]any); isList && relations {
			names := make([]string, 0, len(list))
			for _, item := range list {
				name, isString := item.(string)
				if !isString {
					names = nil
					break
				}
				names = append(names, name)
			}
			if names != nil {
				sort.Strings(names)
				sorted := make([]any, len(names))
				for i, name := range names {
					sorted[i] = name
				}
				decoded = sorted
			}
		}
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(decoded); err != nil {
			out[k] = raw
			continue
		}
		out[k] = json.RawMessage(strings.TrimSpace(buf.String()))
	}
	return out
}

// entityNonEmptyString is a title or icon Port holds: absent and empty are both null.
func entityNonEmptyString(s *string) types.String {
	if s == nil || *s == "" {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// entityValuesAttribute renders the keys Port holds a value for, or null when there are none. Null values are
// always left out; dropEmpty also leaves out empty lists and objects, which Port adds on its own.
func entityValuesAttribute(m map[string]json.RawMessage, dropEmpty bool) jsontypes.Normalized {
	keys := entityNonNull(m)
	if dropEmpty {
		for k, raw := range keys {
			if entityIsEmptyContainer(raw) {
				delete(keys, k)
			}
		}
	}
	if len(keys) == 0 {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(entityEncodeObject(keys))
}

// entityDataModelOf is the read-only projection used by the data source and the list resource: null keys are
// dropped, empty lists and objects are kept, empty teams are null.
func entityDataModelOf(ctx context.Context, blueprint string, v entityValues) (entityDataModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	m := entityDataModel{
		Blueprint:  types.StringValue(blueprint),
		Identifier: types.StringValue(v.Identifier),
		Title:      entityNonEmptyString(v.Title),
		Icon:       entityNonEmptyString(v.Icon),
		Teams:      types.SetNull(types.StringType),
		Properties: entityValuesAttribute(v.Properties, false),
		Relations:  entityValuesAttribute(v.Relations, false),
	}
	if len(v.Teams) > 0 {
		teams, d := entityTeamsSet(ctx, v.Teams)
		diags.Append(d...)
		m.Teams = teams
	}
	return m, diags
}

// entityWrittenModel is the state after an accepted write: the plan, with the identifier Port answered. Every
// configured attribute is stored as planned, because Terraform requires the applied value to equal the plan;
// Read refreshes them, so a difference Port really has shows in the next plan.
func entityWrittenModel(_ context.Context, plan entityModel, e *portclient.Entity) (entityModel, diag.Diagnostics) {
	m := plan
	m.Identifier = types.StringValue(e.Identifier)
	return m, nil
}

// entityMinimalModel is the state kept when a create was accepted but its response could not be used.
func entityMinimalModel(plan entityModel) entityModel {
	return entityModel{
		Blueprint:                    plan.Blueprint,
		Identifier:                   plan.Identifier,
		Title:                        types.StringNull(),
		Icon:                         types.StringNull(),
		Teams:                        types.SetNull(types.StringType),
		Properties:                   jsontypes.NewNormalizedNull(),
		Relations:                    jsontypes.NewNormalizedNull(),
		CreateMissingRelatedEntities: types.BoolNull(),
		RunID:                        types.StringNull(),
	}
}

func entitySetIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, blueprint, identifier string) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, entityIdentityModel{Blueprint: types.StringValue(blueprint), Identifier: types.StringValue(identifier)})
}

func entityTeamNames(ctx context.Context, teams types.Set) ([]string, diag.Diagnostics) {
	names := []string{}
	diags := teams.ElementsAs(ctx, &names, false)
	sort.Strings(names)
	return names, diags
}

// entityCreateBody builds the POST body from the plan, and names the attributes it carries.
func entityCreateBody(ctx context.Context, plan entityModel) (map[string]any, []string, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{}
	var sent []string
	if !plan.Identifier.IsNull() && !plan.Identifier.IsUnknown() {
		body["identifier"] = plan.Identifier.ValueString()
	}
	if !plan.Title.IsNull() {
		body["title"] = plan.Title.ValueString()
		sent = append(sent, "title")
	}
	if !plan.Icon.IsNull() {
		body["icon"] = plan.Icon.ValueString()
		sent = append(sent, "icon")
	}
	if !plan.Teams.IsNull() {
		names, d := entityTeamNames(ctx, plan.Teams)
		diags.Append(d...)
		body["team"] = names
		sent = append(sent, "teams")
	}
	if !plan.Properties.IsNull() {
		body["properties"] = entityDecodeObject(plan.Properties)
		sent = append(sent, "properties")
	}
	if !plan.Relations.IsNull() {
		body["relations"] = entityDecodeObject(plan.Relations)
		sent = append(sent, "relations")
	}
	return body, sent, diags
}

// entityUpdateBody builds the sparse PATCH body: configured values that differ from state, and a clear for
// every attribute or key Terraform owned before and no longer configures. prev is nil when no record exists
// (after import): nothing was owned. The second result names the attributes in the body.
func entityUpdateBody(ctx context.Context, plan, state entityModel, prev *entityOwned) (map[string]any, []string, diag.Diagnostics) {
	var diags diag.Diagnostics
	if prev == nil {
		prev = &entityOwned{}
	}
	body := map[string]any{}
	var sent []string

	for _, field := range []struct {
		name        string
		plan, state types.String
		owned       bool
	}{{"title", plan.Title, state.Title, prev.Title}, {"icon", plan.Icon, state.Icon, prev.Icon}} {
		switch {
		case !field.plan.IsNull() && (field.state.IsNull() || field.plan.ValueString() != field.state.ValueString()):
			body[field.name] = field.plan.ValueString()
			sent = append(sent, field.name)
		case field.plan.IsNull() && field.owned:
			body[field.name] = nil
			sent = append(sent, field.name)
		}
	}

	planTeams, d := entityTeamNames(ctx, plan.Teams)
	diags.Append(d...)
	stateTeams, d := entityTeamNames(ctx, state.Teams)
	diags.Append(d...)
	switch {
	case !plan.Teams.IsNull() && (state.Teams.IsNull() || strings.Join(planTeams, "\x00") != strings.Join(stateTeams, "\x00")):
		body["team"] = planTeams
		sent = append(sent, "teams")
	case plan.Teams.IsNull() && prev.Teams:
		body["team"] = []string{}
		sent = append(sent, "teams")
	}

	if changes := entityKeyChanges(plan.Properties, state.Properties, prev.Properties, false); len(changes) > 0 {
		body["properties"] = changes
		sent = append(sent, "properties")
	}
	if changes := entityKeyChanges(plan.Relations, state.Relations, prev.Relations, true); len(changes) > 0 {
		body["relations"] = changes
		sent = append(sent, "relations")
	}
	return body, sent, diags
}

// entityKeyChanges returns the keys to send for one JSON attribute: configured keys whose value differs from
// state, and null for keys owned before that are no longer configured.
func entityKeyChanges(plan, state jsontypes.Normalized, previouslyOwned []string, relations bool) map[string]json.RawMessage {
	planKeys, stateKeys := entityDecodeObject(plan), entityDecodeObject(state)
	changes := map[string]json.RawMessage{}
	for key, value := range planKeys {
		if current, ok := stateKeys[key]; !ok || !entityJSONEqual(value, current, relations) {
			changes[key] = value
		}
	}
	for _, key := range previouslyOwned {
		if _, configured := planKeys[key]; !configured {
			changes[key] = json.RawMessage("null")
		}
	}
	return changes
}
