// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*blueprintExtensionResource)(nil)
	_ resource.ResourceWithConfigure   = (*blueprintExtensionResource)(nil)
	_ resource.ResourceWithImportState = (*blueprintExtensionResource)(nil)
	_ resource.ResourceWithIdentity    = (*blueprintExtensionResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*blueprintExtensionResource)(nil)
)

const blueprintExtensionPrivateKey = "owned_keys"

func init() {
	framework.RegisterResource("port_blueprint_extension", NewBlueprintExtensionResource)
	framework.RegisterDataSource("port_blueprint_extension", NewBlueprintExtensionDataSource)
}

// NewBlueprintExtensionResource returns the port_blueprint_extension resource.
func NewBlueprintExtensionResource() resource.Resource {
	return &blueprintExtensionResource{}
}

type blueprintExtensionResource struct {
	client *portclient.Client
}

type blueprintExtensionPrivateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type blueprintExtensionPrivateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// readBlueprintExtensionOwned returns the keys this resource manages. Private state is absent only after an import
// (nothing is managed yet): ok is false then.
func readBlueprintExtensionOwned(ctx context.Context, private blueprintExtensionPrivateReader) (blueprintExtensionOwned, bool, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, blueprintExtensionPrivateKey)
	if diags.HasError() || len(raw) == 0 {
		return blueprintExtensionOwned{}, false, diags
	}
	var owned blueprintExtensionOwned
	if err := json.Unmarshal(raw, &owned); err != nil {
		diags.AddError("Reading managed keys", "The private state of this resource is corrupt: "+err.Error())
		return blueprintExtensionOwned{}, false, diags
	}
	return owned, true, diags
}

func writeBlueprintExtensionOwned(ctx context.Context, private blueprintExtensionPrivateWriter, owned blueprintExtensionOwned) diag.Diagnostics {
	raw, err := json.Marshal(owned)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Recording managed keys", err.Error())
		return diags
	}
	return private.SetKey(ctx, blueprintExtensionPrivateKey, raw)
}

func (r *blueprintExtensionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint_extension"
}

func (r *blueprintExtensionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = blueprintExtensionResourceSchema()
}

func (r *blueprintExtensionResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = blueprintExtensionIdentitySchema()
}

func (r *blueprintExtensionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *blueprintExtensionResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with credentials before managing a blueprint extension.")
		return false
	}
	return true
}

// ModifyPlan checks what only the whole plan and the prior state can tell: required names, one namespace per key,
// and the changes Port cannot apply in place.
func (r *blueprintExtensionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan blueprintExtensionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planDocs, diags := plan.docs()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var stateDocs *blueprintExtensionDocs
	if !req.State.Raw.IsNull() {
		var state blueprintExtensionModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if state.Identifier.Equal(plan.Identifier) {
			d, diags := state.docs()
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			stateDocs = &d
		}
	}

	var recorded *blueprintExtensionOwned
	if stateDocs != nil {
		owned, hasOwned, diags := readBlueprintExtensionOwned(ctx, req.Private)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		if hasOwned {
			recorded = &owned
		} else if !plan.anyUnknown() {
			resp.Diagnostics.Append(writeBlueprintExtensionOwned(ctx, resp.Private, blueprintExtensionOwnedFromDocs(blueprintExtensionDocsIntersection(planDocs, *stateDocs)))...)
		}
	}

	if stateDocs != nil && !plan.RequiredProperties.IsUnknown() && !plan.Properties.IsUnknown() {
		for _, problem := range blueprintExtensionRequiredDropProblems(planDocs, *stateDocs, recorded) {
			resp.Diagnostics.AddAttributeError(path.Root(problem.attribute), problem.summary, problem.detail)
		}
	}

	requiredKnown := !plan.RequiredProperties.IsNull() && !plan.RequiredProperties.IsUnknown()
	for _, problem := range blueprintExtensionPlanChecks(planDocs, requiredKnown, !plan.Properties.IsUnknown(), stateDocs, recorded) {
		resp.Diagnostics.AddAttributeError(path.Root(problem.attribute), problem.summary, problem.detail)
	}
}

// blueprintExtensionWriteResult is what a successful write leaves: the blueprint to flatten into state.
type blueprintExtensionWriteResult struct {
	remote    *portclient.BlueprintExtensionBlueprint
	structure *portclient.BlueprintExtensionBlueprint
}

// writeOwned reads the blueprint, refuses Port-managed and foreign keys, and sends one sparse PATCH of the owned keys
// that changed. It never creates, replaces or deletes the blueprint.
func (r *blueprintExtensionResource) writeOwned(ctx context.Context, identifier string, plan, state blueprintExtensionDocs, priorOwned blueprintExtensionOwned, force bool, diags *diag.Diagnostics) *blueprintExtensionWriteResult {
	remote, structure, ok := r.readBlueprint(ctx, identifier, diags)
	if !ok {
		return nil
	}
	remoteDocs := blueprintExtensionRemoteDocs(remote)

	for _, ref := range blueprintExtensionProtectedKeys(plan, blueprintExtensionRemoteDocs(structure)) {
		diags.AddAttributeError(path.Root(ref.section), "Key is managed by Port",
			fmt.Sprintf("%s on blueprint %q is part of the Port-managed base of a system blueprint and cannot be changed. Remove it from the configuration.", ref, identifier))
	}
	if !force {
		for _, ref := range blueprintExtensionConflicts(plan, state, priorOwned, remoteDocs) {
			diags.AddAttributeError(path.Root(ref.section), "Key already exists on the blueprint",
				fmt.Sprintf("%s already exists on blueprint %q and is not managed by this resource. Import the extension (terraform import port_blueprint_extension.<name> %s) and apply once to manage it, or set force = true to take it over.", ref, identifier, identifier))
		}
	}
	if diags.HasError() {
		return nil
	}

	body := buildBlueprintExtensionPatch(plan, state, priorOwned, remoteDocs)
	if len(body) == 0 {
		return &blueprintExtensionWriteResult{remote: remote, structure: structure}
	}
	updated, err := r.patchBlueprint(ctx, identifier, body)
	if err != nil {
		addBlueprintExtensionPatchError(diags, "Writing blueprint "+identifier, err, body)
		return nil
	}
	addStaleRequiredWarning(diags, identifier, staleRequiredNames(priorOwned.Required, updated, plan.required))
	return &blueprintExtensionWriteResult{remote: updated, structure: structure}
}

// patchBlueprint sends one PATCH. Port merges the `schema.required` array into the stored one by index and rejects
// `required: null` ("must be array"), so no PATCH removes a name from it. The plan refuses dropping a
// name whose property stays; staleRequiredNames reports the names that outlive a removed property.
func (r *blueprintExtensionResource) patchBlueprint(ctx context.Context, identifier string, body map[string]any) (*portclient.BlueprintExtensionBlueprint, error) {
	return r.client.PatchBlueprintExtensionBlueprint(ctx, identifier, body)
}

// staleRequiredNames lists the names this resource stopped managing that Port still holds in `schema.required`.
func staleRequiredNames(dropped []string, updated *portclient.BlueprintExtensionBlueprint, kept []string) []string {
	var out []string
	for _, name := range sortedCopy(dropped) {
		if containsString(updated.Required, name) && !containsString(kept, name) {
			out = append(out, name)
		}
	}
	return out
}

func addStaleRequiredWarning(diags *diag.Diagnostics, identifier string, names []string) {
	if len(names) == 0 {
		return
	}
	diags.AddAttributeWarning(path.Root("required_properties"), "Required names stay in Port",
		fmt.Sprintf("Port merges `schema.required` and offers no way to remove a name from it, so %s stay in the required list of blueprint %q after their property was removed. Remove them in Port if they must go.",
			strings.Join(names, ", "), identifier))
}

// readBlueprint reads the blueprint and its Port-managed base. A missing blueprint is an attribute error; a blueprint
// that is not a system blueprint has no base.
func (r *blueprintExtensionResource) readBlueprint(ctx context.Context, identifier string, diags *diag.Diagnostics) (*portclient.BlueprintExtensionBlueprint, *portclient.BlueprintExtensionBlueprint, bool) {
	remote, err := r.client.GetBlueprintExtensionBlueprint(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		diags.AddAttributeError(path.Root("identifier"), "Blueprint not found",
			fmt.Sprintf("Blueprint %q does not exist. This resource extends an existing blueprint; create it first (for example with port_blueprint).", identifier))
		return nil, nil, false
	}
	if err != nil {
		diags.AddError("Reading blueprint "+identifier, err.Error())
		return nil, nil, false
	}
	structure, ok := r.readStructure(ctx, identifier, diags)
	return remote, structure, ok
}

func (r *blueprintExtensionResource) readStructure(ctx context.Context, identifier string, diags *diag.Diagnostics) (*portclient.BlueprintExtensionBlueprint, bool) {
	structure, err := r.client.GetBlueprintExtensionStructure(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		return &portclient.BlueprintExtensionBlueprint{}, true
	}
	if err != nil {
		diags.AddError("Reading the Port-managed structure of blueprint "+identifier, err.Error())
		return nil, false
	}
	return structure, true
}

func blueprintExtensionPatchAttribute(body map[string]any, apiErr *portclient.BlueprintExtensionAPIError) string {
	if apiErr.Status == http.StatusNotFound {
		return "identifier"
	}
	var touched []string
	if schemaBody, ok := body["schema"].(map[string]any); ok {
		if props, ok := schemaBody["properties"].(map[string]any); ok && len(props) > 0 {
			touched = append(touched, blueprintExtensionSectionProperties)
		}
		if _, ok := schemaBody["required"]; ok {
			touched = append(touched, "required_properties")
		}
	}
	for field, attribute := range map[string]string{
		"relations":             blueprintExtensionSectionRelations,
		"mirrorProperties":      blueprintExtensionSectionMirror,
		"calculationProperties": blueprintExtensionSectionCalculated,
		"includeInGlobalSearch": "include_in_global_search",
	} {
		if _, ok := body[field]; ok {
			touched = append(touched, attribute)
		}
	}
	if len(touched) == 1 {
		return touched[0]
	}
	for field, attribute := range map[string]string{
		"mirrorProperties":      blueprintExtensionSectionMirror,
		"calculationProperties": blueprintExtensionSectionCalculated,
		"relations":             blueprintExtensionSectionRelations,
		"required":              "required_properties",
		"schema":                blueprintExtensionSectionProperties,
	} {
		if strings.Contains(apiErr.Message, field) {
			return attribute
		}
	}
	return ""
}

// addBlueprintExtensionPatchError maps 400, 404 and 422 to the attribute the answer names where that is possible;
// authentication, rate limit and server errors are plain errors.
func addBlueprintExtensionPatchError(diags *diag.Diagnostics, summary string, err error, body map[string]any) {
	var apiErr *portclient.BlueprintExtensionAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			if attribute := blueprintExtensionPatchAttribute(body, apiErr); attribute != "" {
				diags.AddAttributeError(path.Root(attribute), summary, apiErr.Error())
				return
			}
		}
	}
	diags.AddError(summary, err.Error())
}

func (r *blueprintExtensionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan blueprintExtensionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planDocs, diags := plan.docs()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := plan.Identifier.ValueString()
	result := r.writeOwned(ctx, identifier, planDocs, newBlueprintExtensionDocs(), blueprintExtensionOwned{}, plan.Force.ValueBool(), &resp.Diagnostics)
	if result == nil {
		return
	}

	owned := blueprintExtensionOwnedFromDocs(planDocs)
	resp.Diagnostics.Append(flattenBlueprintExtensionIntoModel(ctx, result.remote, result.structure, &owned, &plan)...)
	resp.Diagnostics.Append(writeBlueprintExtensionOwned(ctx, resp.Private, owned)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, blueprintExtensionIdentityModel{Identifier: plan.Identifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *blueprintExtensionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state blueprintExtensionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := state.Identifier.ValueString()

	owned, hasOwned, diags := readBlueprintExtensionOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	remote, err := r.client.GetBlueprintExtensionBlueprint(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Blueprint not found",
			fmt.Sprintf("port_blueprint_extension %q: the blueprint no longer exists, so the extension was removed from state.", identifier))
		resp.Diagnostics.Append(resp.Identity.Set(ctx, blueprintExtensionIdentityModel{Identifier: state.Identifier})...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading blueprint "+identifier, err.Error())
		return
	}
	structure, ok := r.readStructure(ctx, identifier, &resp.Diagnostics)
	if !ok {
		return
	}

	var ownedFilter *blueprintExtensionOwned
	if hasOwned {
		ownedFilter = &owned
	}
	resp.Diagnostics.Append(flattenBlueprintExtensionIntoModel(ctx, remote, structure, ownedFilter, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Identity.Set(ctx, blueprintExtensionIdentityModel{Identifier: state.Identifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *blueprintExtensionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan, state blueprintExtensionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planDocs, diags := plan.docs()
	resp.Diagnostics.Append(diags...)
	stateDocs, diags := state.docs()
	resp.Diagnostics.Append(diags...)
	priorOwned, _, diags := readBlueprintExtensionOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := plan.Identifier.ValueString()
	result := r.writeOwned(ctx, identifier, planDocs, stateDocs, priorOwned, plan.Force.ValueBool(), &resp.Diagnostics)
	if result == nil {
		return
	}

	owned := blueprintExtensionOwnedFromDocs(planDocs)
	resp.Diagnostics.Append(flattenBlueprintExtensionIntoModel(ctx, result.remote, result.structure, &owned, &plan)...)
	resp.Diagnostics.Append(writeBlueprintExtensionOwned(ctx, resp.Private, owned)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, blueprintExtensionIdentityModel{Identifier: plan.Identifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete resets only the owned keys and never deletes the blueprint. A missing blueprint is success.
func (r *blueprintExtensionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state blueprintExtensionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	owned, hasOwned, diags := readBlueprintExtensionOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := state.Identifier.ValueString()
	if !hasOwned {
		stateDocs, diags := state.docs()
		resp.Diagnostics.Append(diags...)
		if keys := blueprintExtensionKeyList(stateDocs); len(keys) > 0 {
			resp.Diagnostics.AddWarning("Managed keys stay in Port",
				fmt.Sprintf("No keys were recorded as managed for blueprint %q: the resource was imported and no apply changed it. Destroy removed it from state only; these keys stay on the blueprint in Port: %s. "+
					"Apply once after an import to record the configured keys, or remove the keys in Port.", identifier, strings.Join(keys, ", ")))
		}
		return
	}
	if blueprintExtensionNothingOwned(owned) {
		return
	}

	remote, err := r.client.GetBlueprintExtensionBlueprint(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading blueprint "+identifier, err.Error())
		return
	}
	body := buildBlueprintExtensionPatch(newBlueprintExtensionDocs(), newBlueprintExtensionDocs(), owned, blueprintExtensionRemoteDocs(remote))
	if len(body) == 0 {
		return
	}
	updated, err := r.patchBlueprint(ctx, identifier, body)
	if err != nil {
		if errors.Is(err, portclient.ErrNotFound) {
			return
		}
		addBlueprintExtensionPatchError(&resp.Diagnostics, "Resetting the managed keys of blueprint "+identifier, err, body)
		return
	}
	addStaleRequiredWarning(&resp.Diagnostics, identifier, staleRequiredNames(owned.Required, updated, nil))
}

func blueprintExtensionNothingOwned(o blueprintExtensionOwned) bool {
	if len(o.Required) > 0 || o.IncludeInGlobalSearch {
		return false
	}
	for _, keys := range o.Sections {
		if len(keys) > 0 {
			return false
		}
	}
	return true
}

func (r *blueprintExtensionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var fromIdentity types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("identifier"), &fromIdentity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		id = fromIdentity.ValueString()
	}
	if id == "" || len(id) > 100 || id == "." || id == ".." || !blueprintExtensionIdentifierPattern.MatchString(id) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected the identifier of the blueprint to extend (letters, digits, and @_.+:\\/-, 1 to 100 characters), got %q.", id))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), id)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("identifier"), id)...)
}
