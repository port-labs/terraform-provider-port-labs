// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// ---- JSON documents

// integrationIsEmpty reports a value Port adds on its own: null, {} and [].
func integrationIsEmpty(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// integrationPrune removes null, {} and [] values at every depth of an object (an array keeps its elements, each
// pruned inside). It returns nil when nothing is left.
func integrationPrune(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			if pruned := integrationPrune(child); !integrationIsEmpty(pruned) {
				out[k] = pruned
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(v) == 0 {
			return nil
		}
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = integrationPrune(child)
		}
		return out
	}
	return value
}

func integrationRat(value any) (*big.Rat, bool) {
	switch n := value.(type) {
	case json.Number:
		return new(big.Rat).SetString(string(n))
	case float64:
		rat := new(big.Rat)
		if rat.SetFloat64(n) == nil {
			return nil, false
		}
		return rat, true
	}
	return nil, false
}

func integrationNumberEqual(a, b any) (equal, comparable bool) {
	ra, okA := integrationRat(a)
	rb, okB := integrationRat(b)
	if !okA || !okB {
		return false, false
	}
	return ra.Cmp(rb) == 0, true
}

// integrationEqual compares two JSON values semantically: numbers by value, and null, {} and [] values like absent keys.
func integrationEqual(a, b any) bool {
	if integrationIsEmpty(a) && integrationIsEmpty(b) {
		return true
	}
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			return false
		}
		for k, child := range av {
			if integrationIsEmpty(child) && integrationIsEmpty(bv[k]) {
				continue
			}
			other, present := bv[k]
			if !present || !integrationEqual(child, other) {
				return false
			}
		}
		for k, child := range bv {
			if _, present := av[k]; !present && !integrationIsEmpty(child) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !integrationEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	}
	if equal, comparable := integrationNumberEqual(a, b); comparable {
		return equal
	}
	return reflect.DeepEqual(a, b)
}

// integrationDocOf decodes a configured spec or config. present is false for null and unknown.
func integrationDocOf(value jsontypes.Normalized) (doc map[string]any, present bool, err error) {
	if value.IsNull() || value.IsUnknown() {
		return nil, false, nil
	}
	parsed, ok := integrationParseJSON(value.ValueString())
	if !ok {
		return nil, false, fmt.Errorf("not valid JSON")
	}
	doc, isObject := parsed.(map[string]any)
	if !isObject {
		return nil, false, fmt.Errorf("not a JSON object")
	}
	return doc, true, nil
}

// integrationDocValue encodes a document the way jsonencode does; nil is null.
func integrationDocValue(doc map[string]any) jsontypes.Normalized {
	if doc == nil {
		return jsontypes.NewNormalizedNull()
	}
	text, err := integrationJSONCompact(doc)
	if err != nil {
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(text)
}

func integrationAsMap(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

// integrationProjectDoc is the state value of spec or config. Without a record (import, data source) and in full
// mode it is Port's whole document. With a record that owns the document (it was configured at the last write) it is
// also Port's whole document: a key another writer added shows up, and the next apply removes it. The comparison
// value (the plan in Create and Update, the prior state in Read) is kept byte for byte when it is semantically equal
// to Port's document, so configured text, explicit empty values and number spellings never cause a difference. With
// a record that does not own the document it is a known null: Port's value is not tracked. The null, {} and []
// values Port adds are pruned.
func integrationProjectDoc(api map[string]any, comparison jsontypes.Normalized, record *integrationOwnership, owned, full bool) jsontypes.Normalized {
	if !full && record != nil && !owned {
		return jsontypes.NewNormalizedNull()
	}
	if !full && record != nil {
		if previous, present, err := integrationDocOf(comparison); err == nil && present && integrationEqual(previous, api) {
			return comparison
		}
	}
	pruned, _ := integrationPrune(api).(map[string]any)
	return integrationDocValue(pruned)
}

// integrationProjectSpec is the state value of spec.
func integrationProjectSpec(api map[string]any, comparison jsontypes.Normalized, record *integrationOwnership, full bool) jsontypes.Normalized {
	return integrationProjectDoc(api, comparison, record, record != nil && record.Spec != nil, full)
}

// integrationProjectConfig is the state value of config.
func integrationProjectConfig(api map[string]any, comparison jsontypes.Normalized, record *integrationOwnership, full bool) jsontypes.Normalized {
	return integrationProjectDoc(api, comparison, record, record != nil && record.Config != nil, full)
}

// ---- changelog destination

func integrationChangelogObject(model integrationChangelogDestinationModel) types.Object {
	return types.ObjectValueMust(integrationChangelogDestinationAttrTypes, map[string]attr.Value{
		"type": model.Type, "url": model.URL, "agent": model.Agent,
	})
}

func integrationChangelogModel(ctx context.Context, value types.Object) (integrationChangelogDestinationModel, diag.Diagnostics) {
	var model integrationChangelogDestinationModel
	if value.IsNull() || value.IsUnknown() {
		return model, nil
	}
	return model, value.As(ctx, &model, basetypes.ObjectAsOptions{})
}

// integrationFlattenChangelog maps Port's destination to state. Port answers {} for no destination: that is null,
// unless the prior value is the explicit {} variant.
func integrationFlattenChangelog(api *portclient.IntegrationChangelogDestination, prior types.Object) types.Object {
	null := types.ObjectNull(integrationChangelogDestinationAttrTypes)
	if api.Empty() {
		if !prior.IsNull() && !prior.IsUnknown() {
			attrs := prior.Attributes()
			if attrs["type"].IsNull() && attrs["url"].IsNull() && attrs["agent"].IsNull() {
				return types.ObjectValueMust(integrationChangelogDestinationAttrTypes, map[string]attr.Value{
					"type": types.StringNull(), "url": types.StringNull(), "agent": types.BoolNull(),
				})
			}
		}
		return null
	}
	return types.ObjectValueMust(integrationChangelogDestinationAttrTypes, map[string]attr.Value{
		"type": types.StringPointerValue(api.Type), "url": types.StringPointerValue(api.URL), "agent": types.BoolPointerValue(api.Agent),
	})
}

// ---- flatten

// integrationStringOrPrior is Port's value, or the prior value when Port's answer omits the field (installation_app_type
// and installation_type: an omitted field never plans a replacement).
func integrationStringOrPrior(api *string, prior types.String) types.String {
	if api != nil {
		return types.StringValue(*api)
	}
	if prior.IsUnknown() {
		return types.StringNull()
	}
	return prior
}

// flattenIntegration is the one flatten of Create, Read, Update, import and the data source (full mode). prior is
// the plan or the state the new value is compared with. create_port_resources_origin is never read from Port.
func flattenIntegration(api *portclient.Integration, prior integrationResourceModel, record *integrationOwnership, full bool) integrationResourceModel {
	out := integrationResourceModel{
		InstallationID:            types.StringValue(api.InstallationID),
		InstallationAppType:       integrationStringOrPrior(api.InstallationAppType, prior.InstallationAppType),
		InstallationType:          integrationStringOrPrior(api.InstallationType, prior.InstallationType),
		CreatePortResourcesOrigin: prior.CreatePortResourcesOrigin,
		Title:                     types.StringPointerValue(api.Title),
		Version:                   types.StringPointerValue(api.Version),
		PinnedVersion:             types.StringPointerValue(api.PinnedVersion),
		Spec:                      integrationProjectSpec(api.Spec, prior.Spec, record, full),
		Config:                    integrationProjectConfig(api.Config, prior.Config, record, full),
		ChangelogDestination:      integrationFlattenChangelog(api.ChangelogDestination, prior.ChangelogDestination),
		Status:                    types.StringPointerValue(api.Status),
	}
	if out.CreatePortResourcesOrigin.IsUnknown() {
		out.CreatePortResourcesOrigin = types.StringNull()
	}
	return out
}

func flattenIntegrationDataSource(api *portclient.Integration) integrationDataSourceModel {
	flat := flattenIntegration(api, integrationResourceModel{}, nil, true)
	return integrationDataSourceModel{
		InstallationID:       flat.InstallationID,
		InstallationAppType:  flat.InstallationAppType,
		InstallationType:     flat.InstallationType,
		Title:                flat.Title,
		Version:              flat.Version,
		PinnedVersion:        flat.PinnedVersion,
		Spec:                 flat.Spec,
		Config:               flat.Config,
		ChangelogDestination: flat.ChangelogDestination,
		Status:               flat.Status,
	}
}

// ---- request bodies

func integrationStringConfigured(value types.String) (string, bool) {
	if value.IsNull() || value.IsUnknown() {
		return "", false
	}
	return value.ValueString(), true
}

// integrationChangelogBody is the variant object of a configured changelog destination.
func integrationChangelogBody(model integrationChangelogDestinationModel) map[string]any {
	body := map[string]any{}
	if v, ok := integrationStringConfigured(model.Type); ok {
		body["type"] = v
	}
	if v, ok := integrationStringConfigured(model.URL); ok {
		body["url"] = v
	}
	if !model.Agent.IsNull() && !model.Agent.IsUnknown() {
		body["agent"] = model.Agent.ValueBool()
	}
	return body
}

// integrationCreateBody is the POST body: installationId, installationAppType and every configured attribute.
// Attributes that are not configured are absent.
func integrationCreateBody(ctx context.Context, cfg integrationResourceModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{
		"installationId":      cfg.InstallationID.ValueString(),
		"installationAppType": cfg.InstallationAppType.ValueString(),
	}
	for name, value := range map[string]types.String{
		"installationType":          cfg.InstallationType,
		"title":                     cfg.Title,
		"version":                   cfg.Version,
		"pinnedVersion":             cfg.PinnedVersion,
		"createPortResourcesOrigin": cfg.CreatePortResourcesOrigin,
	} {
		if v, ok := integrationStringConfigured(value); ok {
			body[name] = v
		}
	}
	for name, value := range map[string]jsontypes.Normalized{"spec": cfg.Spec, "config": cfg.Config} {
		doc, present, err := integrationDocOf(value)
		if err != nil {
			diags.AddAttributeError(path.Root(name), "Invalid JSON", err.Error())
			continue
		}
		if present {
			body[name] = doc
		}
	}
	if !cfg.ChangelogDestination.IsNull() && !cfg.ChangelogDestination.IsUnknown() {
		model, d := integrationChangelogModel(ctx, cfg.ChangelogDestination)
		diags.Append(d...)
		body["changelogDestination"] = integrationChangelogBody(model)
	}
	return body, diags
}

// integrationPatchInput is everything the PATCH of an update is built from. CfgSpec and CfgConfig are the configured
// documents (nil when not configured), PriorSpec and PriorConfig the documents of the prior state.
type integrationPatchInput struct {
	Config, Plan, Prior       integrationResourceModel
	CfgSpec, CfgConfig        map[string]any
	PriorSpec, PriorConfig    map[string]any
	Record                    *integrationOwnership
	ChangelogDiffersFromPrior bool
}

// integrationPatchBody builds the one PATCH of an update. An empty result means no request: an empty PATCH makes
// Port resync. A configured spec or config is owned whole: when the prior record does not own it, or when it is not
// semantically equal to the prior state, it is sent complete, never as a subset of its keys and never merged with Port's or the prior state's keys. A document
// that is not configured is never in the body. installationId, installationType, installationAppType and
// createPortResourcesOrigin are never in it.
func integrationPatchBody(ctx context.Context, in integrationPatchInput) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{}
	for _, item := range []struct {
		field         string
		attr          string
		cfg, previous types.String
	}{
		{"title", "title", in.Config.Title, in.Prior.Title},
		{"version", "version", in.Config.Version, in.Prior.Version},
		{"pinnedVersion", "pinned_version", in.Config.PinnedVersion, in.Prior.PinnedVersion},
	} {
		wanted, configured := integrationStringConfigured(item.cfg)
		switch {
		case configured:
			if item.previous.IsNull() || item.previous.IsUnknown() || item.previous.ValueString() != wanted {
				body[item.field] = wanted
			}
		case item.cfg.IsNull() && in.Record.ownsAttr(item.attr) && item.field != "version":
			body[item.field] = nil
		}
	}
	if !in.Config.ChangelogDestination.IsNull() && !in.Config.ChangelogDestination.IsUnknown() {
		wanted, d := integrationChangelogModel(ctx, in.Config.ChangelogDestination)
		diags.Append(d...)
		if in.ChangelogDiffersFromPrior {
			body["changelogDestination"] = integrationChangelogBody(wanted)
		}
	}
	// When a record exists and does not own the document, the prior state is the known null of an untracked
	// document ("not tracked", not "Port holds nothing"), so a configured document is sent whole without comparing it.
	// When the record owns it, or there is no record (import mode), the prior state is Port's document and
	// an equal configured document is not sent.
	if in.CfgConfig != nil && (in.Record != nil && in.Record.Config == nil || !integrationEqual(in.CfgConfig, in.PriorConfig)) {
		body["config"] = in.CfgConfig
	}
	if in.CfgSpec != nil && (in.Record != nil && in.Record.Spec == nil || !integrationEqual(in.CfgSpec, in.PriorSpec)) {
		body["spec"] = in.CfgSpec
	}
	return body, diags
}

// integrationChangelogDiffers reports whether the configured changelog destination differs from the prior state: the
// type or url, or an agent that is configured. An agent Port filled in is not a difference.
func integrationChangelogDiffers(wanted, prior integrationChangelogDestinationModel, priorNull bool) bool {
	if priorNull {
		return true
	}
	if wanted.Type.ValueString() != prior.Type.ValueString() || wanted.Type.IsNull() != prior.Type.IsNull() {
		return true
	}
	if wanted.URL.ValueString() != prior.URL.ValueString() || wanted.URL.IsNull() != prior.URL.IsNull() {
		return true
	}
	if !wanted.Agent.IsNull() && !wanted.Agent.IsUnknown() {
		return prior.Agent.IsNull() || prior.Agent.ValueBool() != wanted.Agent.ValueBool()
	}
	return false
}

// ---- values Port stored differently

type integrationMismatch struct {
	Attribute string // the attribute path
	Detail    string
}

// integrationDocDifferences names the top-level keys of config, or the section keys of spec, whose configured value
// differs from Port's, or that Port holds and the configuration lacks (whole-document comparison). Port's empty
// values count as absent.
func integrationDocDifferences(prefix string, wanted, got map[string]any, nested bool) []string {
	var out []string
	for _, key := range integrationSortedKeys(wanted) {
		held, present := got[key]
		if !present && integrationIsEmpty(wanted[key]) {
			continue
		}
		if present && integrationEqual(wanted[key], held) {
			continue
		}
		wantedSection, wantedIsMap := wanted[key].(map[string]any)
		gotSection, gotIsMap := held.(map[string]any)
		if nested && wantedIsMap && (gotIsMap || !present) {
			out = append(out, integrationDocDifferences(prefix+"."+key, wantedSection, gotSection, false)...)
			continue
		}
		out = append(out, prefix+"."+key)
	}
	for _, key := range integrationSortedKeys(got) {
		if _, configured := wanted[key]; configured || integrationIsEmpty(got[key]) {
			continue
		}
		if section, isMap := got[key].(map[string]any); nested && isMap {
			out = append(out, integrationDocDifferences(prefix+"."+key, nil, section, false)...)
			continue
		}
		out = append(out, prefix+"."+key)
	}
	sort.Strings(out)
	return out
}

// integrationMismatches compares the configured values with the readback: top-level attributes and the whole
// documents spec and config. The state already holds Port's value; the caller reports each difference on its attribute.
func integrationMismatches(ctx context.Context, cfg, stored integrationResourceModel, cfgSpec, cfgConfig map[string]any) []integrationMismatch {
	var out []integrationMismatch
	for _, item := range []struct {
		attr          string
		cfg, previous types.String
	}{
		{"installation_type", cfg.InstallationType, stored.InstallationType},
		{"title", cfg.Title, stored.Title},
		{"version", cfg.Version, stored.Version},
		{"pinned_version", cfg.PinnedVersion, stored.PinnedVersion},
	} {
		wanted, configured := integrationStringConfigured(item.cfg)
		if !configured {
			continue
		}
		if item.previous.IsNull() {
			out = append(out, integrationMismatch{item.attr, fmt.Sprintf("configured %q, Port has no value", wanted)})
		} else if item.previous.ValueString() != wanted {
			out = append(out, integrationMismatch{item.attr, fmt.Sprintf("configured %q, Port stored %q", wanted, item.previous.ValueString())})
		}
	}
	storedSpec, _, _ := integrationDocOf(stored.Spec)
	storedConfig, _, _ := integrationDocOf(stored.Config)
	if cfgSpec != nil && !integrationEqual(cfgSpec, storedSpec) {
		for _, key := range integrationDocDifferences("spec", cfgSpec, storedSpec, true) {
			out = append(out, integrationMismatch{"spec", key + " differs in Port"})
		}
	}
	if cfgConfig != nil && !integrationEqual(cfgConfig, storedConfig) {
		for _, key := range integrationDocDifferences("config", cfgConfig, storedConfig, false) {
			out = append(out, integrationMismatch{"config", key + " differs in Port"})
		}
	}
	if !cfg.ChangelogDestination.IsNull() && !cfg.ChangelogDestination.IsUnknown() {
		wanted, _ := integrationChangelogModel(ctx, cfg.ChangelogDestination)
		got, _ := integrationChangelogModel(ctx, stored.ChangelogDestination)
		if stored.ChangelogDestination.IsNull() || integrationChangelogDiffers(wanted, got, false) {
			out = append(out, integrationMismatch{"changelog_destination", "the changelog destination Port stored differs from the configuration"})
		}
	}
	return out
}
