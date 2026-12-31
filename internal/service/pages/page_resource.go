// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*pageResource)(nil)
	_ resource.ResourceWithConfigure   = (*pageResource)(nil)
	_ resource.ResourceWithImportState = (*pageResource)(nil)
	_ resource.ResourceWithIdentity    = (*pageResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*pageResource)(nil)
)

const pageOwnershipKey = "page_ownership_v1"

// Missing private state is deliberately partial ownership, never evidence that
// Terraform created the object. This also protects imports of ordinary pages.
// Which configured keys the resource manages is visible state (managed_fields),
// because only an apply persists provider data. An "owned" key written by an
// earlier build is ignored.
type pageOwnership struct {
	Exclusive bool `json:"exclusive"`
}

type pagePrivateReader interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}

type pagePrivateWriter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

type pageIdentity struct {
	Identifier types.String `tfsdk:"identifier"`
}

type pageResource struct {
	client *portclient.Client
}

func NewPageResource() resource.Resource { return &pageResource{} }

func init() { framework.RegisterResource("port_page", NewPageResource) }

func (r *pageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_page"
}

func (r *pageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = pageResourceSchema()
}

func (r *pageResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"identifier": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       "Identifier of the page.",
			},
		},
	}
}

func (r *pageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client = framework.ResourceClient(req, resp)
	}
}

func pageReadOwnership(ctx context.Context, private pagePrivateReader) (pageOwnership, diag.Diagnostics) {
	var ownership pageOwnership
	var diags diag.Diagnostics
	if private == nil {
		return ownership, diags
	}
	raw, readDiags := private.GetKey(ctx, pageOwnershipKey)
	diags.Append(readDiags...)
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &ownership); err != nil {
			diags.AddError("Invalid page ownership state", "Cannot safely manage this page: "+err.Error())
		}
	}
	return ownership, diags
}

func pageWriteOwnership(ctx context.Context, private pagePrivateWriter, ownership pageOwnership) diag.Diagnostics {
	var diags diag.Diagnostics
	raw, err := json.Marshal(ownership)
	if err != nil {
		diags.AddError("Invalid page ownership state", err.Error())
		return diags
	}
	if private == nil {
		diags.AddError("Missing page private state", "Cannot safely record ownership of this page.")
		return diags
	}
	diags.Append(private.SetKey(ctx, pageOwnershipKey, raw)...)
	return diags
}

// Terraform names and wire names are deliberately enumerated so provider-only
// and computed attributes can never accidentally enter a write request.
var pageWireFields = map[string]string{
	"identifier": "identifier", "type": "type", "blueprint": "blueprint",
	"title": "title", "description": "description", "icon": "icon",
	"sidebar": "sidebar", "parent": "parent", "after": "after",
	"locked": "locked", "required_query_params": "requiredQueryParams",
	"widgets": "widgets", "visibility": "visibility", "page_filters": "pageFilters",
	"page_filter_presets": "pageFilterPresets", "page_date_filter": "pageDateFilter",
	"show_in_sidebar": "showInSidebar", "section": "section",
}

func pageValues(m pageModel) map[string]attr.Value {
	return map[string]attr.Value{
		"identifier": m.Identifier, "type": m.Type, "blueprint": m.Blueprint,
		"title": m.Title, "description": m.Description, "icon": m.Icon,
		"sidebar": m.Sidebar, "parent": m.Parent, "after": m.After,
		"locked": m.Locked, "required_query_params": m.RequiredQueryParams,
		"widgets": m.Widgets, "visibility": m.Visibility, "page_filters": m.PageFilters,
		"page_filter_presets": m.PageFilterPresets, "page_date_filter": m.PageDateFilter,
		"show_in_sidebar": m.ShowInSidebar, "section": m.Section,
	}
}

func pageNestedField(name string) bool {
	switch name {
	case "widgets", "page_filters", "page_filter_presets", "page_date_filter":
		return true
	default:
		return false
	}
}

// pageManagedCandidates are the Terraform names of the writable page fields that
// managed_fields can list. identifier and type are required, force is
// provider-only, and id, protected and the audit fields are never configured.
func pageManagedCandidates() []string {
	var names []string
	for name := range pageWireFields {
		if name != "identifier" && name != "type" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func pageManagedSet(list types.List) map[string]bool {
	set := map[string]bool{}
	if list.IsNull() || list.IsUnknown() {
		return set
	}
	for _, element := range list.Elements() {
		if s, ok := element.(types.String); ok && !s.IsNull() && !s.IsUnknown() {
			set[s.ValueString()] = true
		}
	}
	return set
}

func pageManagedList(set map[string]bool) types.List {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	elements := make([]attr.Value, len(names))
	for i, name := range names {
		elements[i] = types.StringValue(name)
	}
	return types.ListValueMust(types.StringType, elements)
}

// pageManagedAfter is the set of keys the page manages once the configuration is
// applied: the keys already listed plus every configured writable key. The
// second result is true when a configured value is still unknown.
func pageManagedAfter(prior types.List, configured map[string]attr.Value) (map[string]bool, bool) {
	set := pageManagedSet(prior)
	unknown := false
	for _, name := range pageManagedCandidates() {
		value := configured[name]
		if value.IsNull() {
			continue
		}
		if value.IsUnknown() {
			unknown = true
			continue
		}
		set[name] = true
	}
	return set, unknown
}

// pageNoPatchField reports fields that are never written in place.
func pageNoPatchField(name string) bool {
	return name == "sidebar" || name == "required_query_params" || pageNestedField(name)
}

// pageRemoteEqual compares a configured value with the value Port reports.
func pageRemoteEqual(name string, want, got any) bool {
	if !pageNestedField(name) {
		return pageSemanticEqual(want, got)
	}
	wantJSON, errWant := json.Marshal(want)
	gotJSON, errGot := json.Marshal(got)
	if errWant != nil || errGot != nil {
		return false
	}
	wantValue, errWant := pageDecodeJSONValue(string(wantJSON))
	gotValue, errGot := pageDecodeJSONValue(string(gotJSON))
	return errWant == nil && errGot == nil && pageJSONConfigEqual(wantValue, gotValue)
}

func pageUnsafeChange(name string, before, after attr.Value) string {
	if after.IsUnknown() || before.IsUnknown() || before.Equal(after) {
		return ""
	}
	if name == "type" {
		return "Changing page type is not known to be safe."
	}
	if name == "sidebar" || name == "required_query_params" {
		return "This field is not accepted by PATCH; replacing the page could overwrite other writers."
	}
	if after.IsNull() {
		return "Clearing this field is not known to be safe."
	}
	if pageNestedField(name) {
		if pageNestedEqual(before, after) {
			return ""
		}
		return "Nested values can be set only when the page is created, or must equal Port's current value; the API's nested and array merge behavior is not established."
	}
	return ""
}

// pageValueUnchanged reports whether a planned value is the stored value, treating
// a nested JSON value that differs only in Port-generated metadata as unchanged.
func pageValueUnchanged(name string, before, after attr.Value) bool {
	if before.Equal(after) {
		return true
	}
	return pageNestedField(name) && pageNestedEqual(before, after)
}

// pageCreateRefusal names why a page of this kind cannot be created, or "".
func pageCreateRefusal(identifier, pageType types.String) (string, string) {
	if !identifier.IsNull() && !identifier.IsUnknown() && identifier.ValueString() == "$home" {
		return "identifier", "Port creates this page; import it (identifier $home) before managing its fields."
	}
	if !pageType.IsNull() && !pageType.IsUnknown() && (pageType.ValueString() == "home" || pageType.ValueString() == "entity") {
		return "type", fmt.Sprintf("Port creates pages of type %q; import the existing page before managing its fields.", pageType.ValueString())
	}
	return "", ""
}

func pageRefuseChange(diags *diag.Diagnostics, name, reason string) {
	diags.AddAttributeError(path.Root(name), "Unsafe page change", reason+" Manage this change in Port until safe update semantics are established.")
}

func (r *pageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config pageModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	configured := pageValues(config)
	if req.State.Raw.IsNull() {
		if name, detail := pageCreateRefusal(config.Identifier, config.Type); name != "" {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Page must be imported", detail)
			return
		}
		pagePlanManagedFields(ctx, resp, types.ListNull(types.StringType), configured)
		return
	}
	var plan, state pageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Identifier.Equal(state.Identifier) {
		// An identifier change is RequiresReplace (the framework adds it after
		// this method returns, so it is not in resp yet). A replacement deletes the
		// old page and creates a new one with the configured body, so the in-place refusals do not apply: nothing is
		// patched. Terraform plans the create again with no prior state, and that
		// create is refused for a page kind Port creates, so refuse it here
		// before the old page is deleted.
		if name, detail := pageCreateRefusal(config.Identifier, config.Type); name != "" {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Page must be imported", detail)
			return
		}
		pagePlanManagedFields(ctx, resp, types.ListNull(types.StringType), configured)
		return
	}
	owned := pageManagedSet(state.ManagedFields)
	planned, previous := pageValues(plan), pageValues(state)
	for name := range pageWireFields {
		if name == "identifier" {
			continue
		}
		// Unconfigured computed values are not managed, but a formerly owned
		// key disappearing from configuration must not silently be cleared.
		if configured[name].IsNull() {
			if owned[name] {
				pageRefuseChange(&resp.Diagnostics, name, "Removing an owned field is not known to be safe.")
			}
			continue
		}
		if reason := pageUnsafeChange(name, previous[name], planned[name]); reason != "" {
			pageRefuseChange(&resp.Diagnostics, name, reason)
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if pageOnlyNestedEqualDiffers(req.Config.Raw.IsFullyKnown(), config, plan, state) {
		restored := pageRestoreComputed(plan, state, config)
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &restored)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	pagePlanManagedFields(ctx, resp, state.ManagedFields, configured)
}

// pageOnlyNestedEqualDiffers reports whether the planned values differ from the
// prior state only in managed_fields and in configured nested JSON attributes
// whose planned value is the configuration and equals the stored value under the
// metadata rule (for example a top-level widget configured without the id
// that Port generated). Terraform core sees such a configuration as a change and
// the framework then plans every unconfigured Computed attribute as unknown,
// although the apply writes nothing. Any other difference, an unknown value or an
// identifier change keeps the framework's unknown marking, because the apply may
// then change those values.
func pageOnlyNestedEqualDiffers(configKnown bool, config, plan, state pageModel) bool {
	if !configKnown || !plan.Identifier.Equal(state.Identifier) {
		return false
	}
	if !config.Force.IsNull() && !config.Force.Equal(state.Force) {
		return false
	}
	configured, planned, previous := pageValues(config), pageValues(plan), pageValues(state)
	for name := range pageWireFields {
		if name == "identifier" || configured[name].IsNull() {
			continue
		}
		if configured[name].IsUnknown() || planned[name].IsUnknown() || previous[name].IsUnknown() {
			return false
		}
		if planned[name].Equal(previous[name]) {
			continue
		}
		if !pageNestedField(name) || !planned[name].Equal(configured[name]) || !pageNestedEqual(previous[name], planned[name]) {
			return false
		}
	}
	return true
}

// pageRestoreComputed gives every Computed attribute whose configuration is null
// its prior value: a plan that writes nothing leaves them as they are.
// managed_fields and id are planned separately.
func pageRestoreComputed(plan, state, config pageModel) pageModel {
	if config.Blueprint.IsNull() {
		plan.Blueprint = state.Blueprint
	}
	if config.Title.IsNull() {
		plan.Title = state.Title
	}
	if config.Description.IsNull() {
		plan.Description = state.Description
	}
	if config.Icon.IsNull() {
		plan.Icon = state.Icon
	}
	if config.Locked.IsNull() {
		plan.Locked = state.Locked
	}
	if config.RequiredQueryParams.IsNull() {
		plan.RequiredQueryParams = state.RequiredQueryParams
	}
	if config.Widgets.IsNull() {
		plan.Widgets = state.Widgets
	}
	if config.Visibility.IsNull() {
		plan.Visibility = state.Visibility
	}
	if config.PageFilters.IsNull() {
		plan.PageFilters = state.PageFilters
	}
	if config.PageFilterPresets.IsNull() {
		plan.PageFilterPresets = state.PageFilterPresets
	}
	if config.PageDateFilter.IsNull() {
		plan.PageDateFilter = state.PageDateFilter
	}
	if config.ShowInSidebar.IsNull() {
		plan.ShowInSidebar = state.ShowInSidebar
	}
	if config.Section.IsNull() {
		plan.Section = state.Section
	}
	if config.Force.IsNull() {
		plan.Force = state.Force
	}
	plan.Protected = state.Protected
	plan.Owner = state.Owner
	plan.CreatedAt = state.CreatedAt
	plan.CreatedBy = state.CreatedBy
	plan.UpdatedAt = state.UpdatedAt
	plan.UpdatedBy = state.UpdatedBy
	return plan
}

// pagePlanManagedFields plans the claim: the keys already listed plus every
// configured writable key, or unknown while a configured value is unknown. The
// claim is visible in the plan because only an apply can persist it.
func pagePlanManagedFields(ctx context.Context, resp *resource.ModifyPlanResponse, prior types.List, configured map[string]attr.Value) {
	set, unknown := pageManagedAfter(prior, configured)
	value := pageManagedList(set)
	if unknown {
		value = types.ListUnknown(types.StringType)
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("managed_fields"), value)...)
}

func (r *pageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing pages.")
		return
	}
	var plan, config pageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, value := range pageValues(config) {
		if !value.IsNull() && pageValues(plan)[name].IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown page value", "The configured value must be known before creating the page.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if name, detail := pageCreateRefusal(plan.Identifier, plan.Type); name != "" {
		resp.Diagnostics.AddAttributeError(path.Root(name), "Page must be imported", detail)
		return
	}
	body, diags := expandPage(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Optional+computed values may be present in the plan even though the
	// user did not configure them.
	for name, wire := range pageWireFields {
		if pageValues(config)[name].IsNull() {
			delete(body, wire)
		}
	}
	id := plan.Identifier.ValueString()
	_, err := r.client.CreatePage(ctx, body)
	if errors.Is(err, portclient.ErrConflict) {
		resp.Diagnostics.AddAttributeError(path.Root("identifier"), "Page already exists", fmt.Sprintf("Import page %q instead of creating it.", id))
		return
	}
	if err != nil {
		var apiErr *portclient.PageError
		if !errors.As(err, &apiErr) || apiErr.StatusCode < 500 || apiErr.StatusCode > 599 {
			resp.Diagnostics.AddError("Creating page", err.Error())
			return
		}
		remote, readErr := r.client.GetPage(ctx, id)
		if readErr != nil || !pageCreateMatches(body, remote) {
			resp.Diagnostics.AddError("Creating page", err.Error()+" The outcome is ambiguous; the existing page could not be proven to match. Inspect it and import if appropriate.")
			return
		}
		resp.Diagnostics.AddWarning("Recovered page after server error", "Port returned a server error, but a subsequent read exactly matched the requested page.")
	}
	ownership := pageOwnership{Exclusive: true}
	managed, _ := pageManagedAfter(types.ListNull(types.StringType), pageValues(config))
	plan.ManagedFields = pageManagedList(managed)
	plan.ID = plan.Identifier
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pageIdentity{Identifier: plan.Identifier})...)
	resp.Diagnostics.Append(pageWriteOwnership(ctx, resp.Private, ownership)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	page, err := r.client.GetPage(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Reading created page", err.Error())
		return
	}
	if !pageCheckIdentifier(page, id, &resp.Diagnostics) {
		return
	}
	state, flattenDiags := flattenPage(ctx, page, plan)
	resp.Diagnostics.Append(flattenDiags...)
	if !resp.Diagnostics.HasError() {
		state.ManagedFields = plan.ManagedFields
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

// Recovery is deliberately stricter than a subset match: an unrequested
// non-default mutable field is evidence that this may be somebody else's page.
func pageCreateMatches(request, remote map[string]any) bool {
	if remote == nil {
		return false
	}
	defaults := map[string]any{"visibility": "org", "showInSidebar": true, "section": "software_catalog", "locked": false}
	for _, wire := range pageWireFields {
		want, requested := request[wire]
		got, present := remote[wire]
		if requested {
			if !present || !pageSemanticEqual(want, got) {
				return false
			}
		} else if present && got != nil {
			if items, isList := got.([]any); isList && len(items) == 0 {
				continue
			}
			def, isDefault := defaults[wire]
			if !isDefault || !pageSemanticEqual(def, got) {
				return false
			}
		}
	}
	return true
}

func pageSemanticEqual(a, b any) bool {
	aa, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	av, errA := pageDecodeJSONValue(string(aa))
	bv, errB := pageDecodeJSONValue(string(bb))
	return errA == nil && errB == nil && pageJSONEqual(av, bv)
}

func pageCheckIdentifier(page map[string]any, id string, diags *diag.Diagnostics) bool {
	if got, ok := page["identifier"].(string); !ok || got != id {
		diags.AddError("Invalid page response", fmt.Sprintf("Expected identifier %q, got %v.", id, page["identifier"]))
		return false
	}
	return true
}

func (r *pageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing pages.")
		return
	}
	var state pageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	_, diags := pageReadOwnership(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.Identifier.ValueString()
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pageIdentity{Identifier: state.Identifier})...)
	if resp.Diagnostics.HasError() {
		return
	}
	page, err := r.client.GetPage(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Page not found", fmt.Sprintf("Page %q no longer exists and has been removed from state.", id))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading page", err.Error())
		return
	}
	if !pageCheckIdentifier(page, id, &resp.Diagnostics) {
		return
	}
	// Remote values are always shown; they are never privately owned.
	newState, flattenDiags := flattenPage(ctx, page, state)
	resp.Diagnostics.Append(flattenDiags...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
	}
}

func (r *pageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing pages.")
		return
	}
	var plan, state, config pageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	ownership, diags := pageReadOwnership(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, expandDiags := expandPage(ctx, plan)
	resp.Diagnostics.Append(expandDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	owned := pageManagedSet(state.ManagedFields)
	configured, planned, previous := pageValues(config), pageValues(plan), pageValues(state)
	names := make([]string, 0, len(pageWireFields))
	for name := range pageWireFields {
		if name != "identifier" {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	// Decide every key before anything is written or any state is set: on an
	// error Terraform keeps the prior state, so the claim is not persisted.
	patch := map[string]any{}
	var unowned []string
	for _, name := range names {
		wire := pageWireFields[name]
		if configured[name].IsNull() {
			if owned[name] {
				pageRefuseChange(&resp.Diagnostics, name, "Removing an owned field is not known to be safe.")
			}
			continue
		}
		if reason := pageUnsafeChange(name, previous[name], planned[name]); reason != "" {
			pageRefuseChange(&resp.Diagnostics, name, reason)
			continue
		}
		if name == "type" {
			continue
		}
		if planned[name].IsUnknown() {
			pageRefuseChange(&resp.Diagnostics, name, "The planned value is unknown at apply.")
			continue
		}
		if owned[name] || ownership.Exclusive {
			// An exclusively created page has no foreign keys to protect.
			if !pageValueUnchanged(name, previous[name], planned[name]) {
				value, exists := body[wire]
				if !exists || value == nil {
					pageRefuseChange(&resp.Diagnostics, name, "The requested value cannot be safely encoded.")
					continue
				}
				patch[wire] = value
			}
			continue
		}
		unowned = append(unowned, name)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.Identifier.ValueString()
	if len(unowned) != 0 {
		remote, err := r.client.GetPage(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Reading page before update", err.Error())
			return
		}
		if !pageCheckIdentifier(remote, id, &resp.Diagnostics) {
			return
		}
		for _, name := range unowned {
			wire := pageWireFields[name]
			value, exists := body[wire]
			if !exists || value == nil {
				pageRefuseChange(&resp.Diagnostics, name, "The requested value cannot be safely encoded.")
				continue
			}
			current, present := remote[wire]
			switch {
			case present && current != nil && pageRemoteEqual(name, value, current):
				// Port already holds the configured value: claim it, no write.
			case pageNoPatchField(name):
				pageRefuseChange(&resp.Diagnostics, name, "Port's current value differs and this field is never written in place, with or without force.")
			case !present || current == nil:
				patch[wire] = value
			case config.Force.ValueBool():
				patch[wire] = value
			default:
				resp.Diagnostics.AddAttributeError(path.Root(name), "Page field owned by another writer", "The existing value differs and has not been claimed by this resource. Set force = true to take ownership of this scalar field.")
			}
		}
		if resp.Diagnostics.HasError() {
			return
		}
	}
	managed, _ := pageManagedAfter(state.ManagedFields, configured)
	if len(patch) == 0 && req.Plan.Raw.IsFullyKnown() {
		// A claim without a write: the plan is the new state, so a foreign
		// change between plan and apply cannot make the result inconsistent.
		plan.ManagedFields = pageManagedList(managed)
		resp.Diagnostics.Append(resp.Identity.Set(ctx, &pageIdentity{Identifier: state.Identifier})...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	if len(patch) != 0 {
		if _, err := r.client.PatchPage(ctx, id, patch); err != nil {
			resp.Diagnostics.AddError("Updating page", err.Error())
			return
		}
	}
	page, err := r.client.GetPage(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated page", err.Error())
		return
	}
	if !pageCheckIdentifier(page, id, &resp.Diagnostics) {
		return
	}
	newState, flattenDiags := flattenPage(ctx, page, plan)
	resp.Diagnostics.Append(flattenDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	newState.ManagedFields = pageManagedList(managed)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pageIdentity{Identifier: state.Identifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *pageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	ownership, diags := pageReadOwnership(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.Identifier.ValueString()
	if !ownership.Exclusive || id == "$home" || state.Type.ValueString() == "home" || state.Type.ValueString() == "entity" {
		managed := make([]string, 0)
		for name := range pageManagedSet(state.ManagedFields) {
			managed = append(managed, name)
		}
		sort.Strings(managed)
		detail := fmt.Sprintf("Page %q was imported or is Port-created and will not be deleted.", id)
		if len(managed) != 0 {
			detail += " Reset semantics are unproven; these managed fields remain in Port: " + strings.Join(managed, ", ") + "."
		}
		resp.Diagnostics.AddWarning("Page retained", detail)
		return
	}
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing pages.")
		return
	}
	if err := r.client.DeletePage(ctx, id); err != nil && !errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError("Deleting page", err.Error())
	}
}

func (r *pageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identifier types.String
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("identifier"), &identifier)...)
	} else if req.ID != "" {
		identifier = types.StringValue(req.ID)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if identifier.IsNull() || identifier.IsUnknown() || !pageValidIdentifier(identifier.ValueString()) {
		resp.Diagnostics.AddError("Invalid import identifier", "The import identifier must match the Port page identifier grammar.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identifier)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pageIdentity{Identifier: identifier})...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("managed_fields"), types.ListValueMust(types.StringType, []attr.Value{}))...)
	resp.Diagnostics.Append(pageWriteOwnership(ctx, resp.Private, pageOwnership{})...)
}
