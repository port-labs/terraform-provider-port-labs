// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

var (
	_ resource.Resource                = (*aggregationPropertiesResource)(nil)
	_ resource.ResourceWithConfigure   = (*aggregationPropertiesResource)(nil)
	_ resource.ResourceWithImportState = (*aggregationPropertiesResource)(nil)
	_ resource.ResourceWithIdentity    = (*aggregationPropertiesResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*aggregationPropertiesResource)(nil)
)

func init() {
	framework.RegisterResource("port_aggregation_properties", NewAggregationPropertiesResource)
}

// NewAggregationPropertiesResource returns the port_aggregation_properties resource.
func NewAggregationPropertiesResource() resource.Resource {
	return &aggregationPropertiesResource{}
}

type aggregationPropertiesResource struct {
	client *portclient.Client
}

func (r *aggregationPropertiesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_aggregation_properties"
}

func (r *aggregationPropertiesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = aggregationPropertiesResourceSchema()
}

func (r *aggregationPropertiesResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = aggregationPropertiesIdentitySchema()
}

func (r *aggregationPropertiesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *aggregationPropertiesResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider before managing aggregation properties.")
		return false
	}
	return true
}

// ModifyPlan does two things for an update (a plan with prior state):
//
//  1. It records the configured keys as owned when no record exists. That is the case after an import: nothing
//     is owned until the configuration names it, and a key that Read found but the configuration does not name
//     is never sent. Terraform persists the record only when an apply follows.
//  2. It settles measure_time_by of the keys the configuration leaves it unset for. A key that is not sent
//     cannot change, so the plan promises its stored value; a key that is written may get a new value from
//     Port, so the plan leaves it unknown. Terraform proposes the prior value for both, and the
//     framework only marks an attribute unknown when the proposal is null.
func (r *aggregationPropertiesResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var configured, prior types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("properties"), &configured)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("properties"), &prior)...)
	if resp.Diagnostics.HasError() || configured.IsNull() || configured.IsUnknown() {
		return
	}
	keys := make([]string, 0, len(configured.Elements()))
	for key := range configured.Elements() {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	if resp.Private != nil {
		var recorded bool
		if req.Private != nil {
			_, found, diags := readAggregationPropertiesOwned(ctx, req.Private)
			resp.Diagnostics.Append(diags...)
			recorded = found
		}
		if !recorded {
			resp.Diagnostics.Append(writeAggregationPropertiesOwned(ctx, resp.Private, keys)...)
			var left []string
			if !prior.IsNull() && !prior.IsUnknown() {
				for key := range prior.Elements() {
					if _, ok := configured.Elements()[key]; !ok {
						left = append(left, key)
					}
				}
			}
			if len(left) > 0 {
				sort.Strings(left)
				resp.Diagnostics.AddWarning("Aggregation properties outside the configuration",
					fmt.Sprintf("The keys %s exist on the blueprint but are not in properties. They stay in Port, leave the state, and are never sent or removed by this resource.", strings.Join(left, ", ")))
			}
		}
	}

	if prior.IsNull() || prior.IsUnknown() {
		return
	}
	for key, element := range configured.Elements() {
		priorElement, ok := prior.Elements()[key]
		if !ok {
			continue
		}
		configObject, configOK := element.(types.Object)
		priorObject, priorOK := priorElement.(types.Object)
		if !configOK || !priorOK || !aggregationPropertiesFullyKnown(configObject) || !aggregationPropertiesFullyKnown(priorObject) {
			continue
		}
		wanted, err := aggregationPropertiesExpandProperty(configObject)
		if err != nil {
			continue
		}
		stored, err := aggregationPropertiesExpandProperty(priorObject)
		if err != nil {
			continue
		}
		changed, _ := aggregationPropertiesDiff(stored, wanted)
		for _, variant := range []string{"average_entities", "average_by_property"} {
			configVariant, ok := aggregationPropertiesVariant(configObject, variant)
			if !ok {
				continue
			}
			if _, set := aggregationPropertiesString(configVariant, "measure_time_by"); set {
				continue
			}
			target := path.Root("properties").AtMapKey(key).AtName("method").AtName(variant).AtName("measure_time_by")
			var planned types.String
			resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, target, &planned)...)
			if resp.Diagnostics.HasError() {
				return
			}
			switch {
			case changed && !planned.IsUnknown():
				// The key is written, so Port may choose a new value: the plan must not promise the old one.
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, target, types.StringUnknown())...)
			case !changed && planned.IsUnknown():
				if priorVariant, ok := aggregationPropertiesVariant(priorObject, variant); ok {
					priorMeasure, _ := priorVariant["measure_time_by"].(types.String)
					resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, target, priorMeasure)...)
				}
			}
		}
	}
}

func aggregationPropertiesVariant(object types.Object, variant string) (map[string]attr.Value, bool) {
	method, ok := aggregationPropertiesObjectAttr(object.Attributes(), "method")
	if !ok {
		return nil, false
	}
	return aggregationPropertiesObjectAttr(method, variant)
}

func aggregationPropertiesFullyKnown(value attr.Value) bool {
	if value.IsUnknown() {
		return false
	}
	switch v := value.(type) {
	case types.Object:
		for _, child := range v.Attributes() {
			if !aggregationPropertiesFullyKnown(child) {
				return false
			}
		}
	case types.List:
		for _, child := range v.Elements() {
			if !aggregationPropertiesFullyKnown(child) {
				return false
			}
		}
	}
	return true
}

func (r *aggregationPropertiesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan aggregationPropertiesResourceModel
	var configured types.Map
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("properties"), &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint := plan.Blueprint.ValueString()
	summary := aggregationPropertiesSummary("Creating", blueprint)

	desired, err := aggregationPropertiesExpandMap(configured)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	keys := aggregationPropertiesKeys(desired)

	current, err := r.client.GetAggregationProperties(ctx, blueprint)
	if err != nil {
		aggregationPropertiesReadFailure(&resp.Diagnostics, summary, blueprint, err)
		return
	}
	existing := map[string]portclient.AggregationProperty{}
	for _, key := range keys {
		if stored, ok := current[key]; ok {
			existing[key] = stored
		}
	}
	if len(existing) > 0 && !plan.Force.ValueBool() {
		for _, key := range aggregationPropertiesKeys(existing) {
			resp.Diagnostics.AddAttributeError(path.Root("properties").AtMapKey(key), summary, aggregationPropertiesConflictDetail(key, blueprint))
		}
		return
	}

	stored, err := r.write(ctx, blueprint, aggregationPropertiesBuildSteps(desired, existing, nil))
	if err != nil {
		aggregationPropertiesWriteDiagnostics(&resp.Diagnostics, summary, err, keys)
		return
	}

	properties, diags := aggregationPropertiesFlattenKeys(blueprint, stored, keys, true)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if missing := aggregationPropertiesMissing(keys, properties); len(missing) > 0 {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("Port did not return the keys %s after writing them.", strings.Join(missing, ", ")))
		return
	}

	state := plan
	state.Properties = properties
	if resp.Private != nil {
		resp.Diagnostics.Append(writeAggregationPropertiesOwned(ctx, resp.Private, keys)...)
	}
	resp.Diagnostics.Append(setAggregationPropertiesIdentity(ctx, resp.Identity, state.Blueprint)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// write sends the steps in order and returns the aggregation properties of the blueprint after the last one.
// A PATCH is never sent again after a 5xx: one GET decides whether the step took effect.
func (r *aggregationPropertiesResource) write(ctx context.Context, blueprint string, steps []aggregationPropertiesStep) (map[string]portclient.AggregationProperty, error) {
	var stored map[string]portclient.AggregationProperty
	for _, step := range steps {
		result, err := r.client.PatchAggregationProperties(ctx, blueprint, step)
		if err != nil {
			apiErr, isAPIError := aggregationPropertiesAPIError(err)
			if !isAPIError || apiErr.StatusCode < 500 {
				return nil, err
			}
			readBack, getErr := r.client.GetAggregationProperties(ctx, blueprint)
			if getErr != nil || !aggregationPropertiesStepApplied(step, readBack) {
				return nil, err
			}
			result = readBack
		}
		if result == nil {
			readBack, getErr := r.client.GetAggregationProperties(ctx, blueprint)
			if getErr != nil {
				return nil, getErr
			}
			result = readBack
		}
		stored = result
	}
	return stored, nil
}

func aggregationPropertiesReadFailure(diags *diag.Diagnostics, summary, blueprint string, err error) {
	if errors.Is(err, portclient.ErrNotFound) {
		diags.AddAttributeError(path.Root("blueprint"), summary, fmt.Sprintf("Blueprint %q was not found. Create the blueprint first.", blueprint))
		return
	}
	diags.AddError(summary, err.Error())
}

func aggregationPropertiesMissing(keys []string, properties types.Map) []string {
	var missing []string
	for _, key := range keys {
		if _, ok := properties.Elements()[key]; !ok {
			missing = append(missing, key)
		}
	}
	return missing
}

func (r *aggregationPropertiesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state aggregationPropertiesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint := state.Blueprint.ValueString()

	gone := func(detail string) {
		resp.Diagnostics.AddWarning("Aggregation properties not found", detail)
		resp.Diagnostics.Append(setAggregationPropertiesIdentity(ctx, resp.Identity, state.Blueprint)...)
		resp.State.RemoveResource(ctx)
	}

	current, err := r.client.GetAggregationProperties(ctx, blueprint)
	if errors.Is(err, portclient.ErrNotFound) {
		gone(fmt.Sprintf("port_aggregation_properties for blueprint %q no longer exists and has been removed from state.", blueprint))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(aggregationPropertiesSummary("Reading", blueprint), err.Error())
		return
	}

	var owned []string
	var recorded bool
	if req.Private != nil {
		var diags diag.Diagnostics
		owned, recorded, diags = readAggregationPropertiesOwned(ctx, req.Private)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	// With a record only the owned keys are read: a key another tool adds later never enters state. Without one
	// (after an import) every key is read, so the state can be verified and the plan shows what leaves it.
	keys := owned
	if !recorded {
		keys = aggregationPropertiesStoredKeys(current)
	}
	properties, diags := aggregationPropertiesFlattenKeys(blueprint, current, keys, recorded)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(properties.Elements()) == 0 {
		gone(fmt.Sprintf("port_aggregation_properties for blueprint %q has no aggregation property left and has been removed from state.", blueprint))
		return
	}

	state.Properties = properties
	resp.Diagnostics.Append(setAggregationPropertiesIdentity(ctx, resp.Identity, state.Blueprint)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *aggregationPropertiesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan, prior aggregationPropertiesResourceModel
	var configured types.Map
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("properties"), &configured)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint := plan.Blueprint.ValueString()
	summary := aggregationPropertiesSummary("Updating", blueprint)

	desired, err := aggregationPropertiesExpandMap(configured)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	keys := aggregationPropertiesKeys(desired)

	owned := keys
	if req.Private != nil {
		recordedKeys, found, diags := readAggregationPropertiesOwned(ctx, req.Private)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		if found {
			owned = recordedKeys
		}
	}

	current, err := r.client.GetAggregationProperties(ctx, blueprint)
	if err != nil {
		aggregationPropertiesReadFailure(&resp.Diagnostics, summary, blueprint, err)
		return
	}

	priorElements := map[string]attr.Value{}
	if !prior.Properties.IsNull() && !prior.Properties.IsUnknown() {
		priorElements = prior.Properties.Elements()
	}

	set := map[string]portclient.AggregationProperty{}
	existing := map[string]portclient.AggregationProperty{}
	for _, key := range keys {
		wanted := desired[key]
		storedNow, presentNow := current[key]
		priorElement, inPrior := priorElements[key]
		if !inPrior {
			if presentNow {
				if !plan.Force.ValueBool() {
					resp.Diagnostics.AddAttributeError(path.Root("properties").AtMapKey(key), summary, aggregationPropertiesConflictDetail(key, blueprint))
					continue
				}
				existing[key] = storedNow
			}
			set[key] = wanted
			continue
		}
		priorObject, _ := priorElement.(types.Object)
		priorProperty, expandErr := aggregationPropertiesExpandProperty(priorObject)
		if expandErr != nil {
			resp.Diagnostics.AddError(summary, fmt.Sprintf("properties[%q] in state is not readable: %s", key, expandErr))
			continue
		}
		if !presentNow {
			set[key] = wanted
			continue
		}
		if changed, _ := aggregationPropertiesDiff(priorProperty, wanted); changed {
			set[key] = wanted
			existing[key] = priorProperty
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	var remove []string
	for _, key := range owned {
		if _, stillConfigured := desired[key]; stillConfigured {
			continue
		}
		if _, present := current[key]; present {
			remove = append(remove, key)
		}
	}
	sort.Strings(remove)

	steps := aggregationPropertiesBuildSteps(set, existing, remove)
	var stored map[string]portclient.AggregationProperty
	if len(steps) > 0 {
		stored, err = r.write(ctx, blueprint, steps)
		if err != nil {
			aggregationPropertiesWriteDiagnostics(&resp.Diagnostics, summary, err, append(append([]string{}, keys...), remove...))
			return
		}
	}

	elements := map[string]attr.Value{}
	for _, key := range keys {
		if _, sent := set[key]; !sent {
			elements[key] = priorElements[key]
			continue
		}
		if _, ok := stored[key]; !ok {
			resp.Diagnostics.AddError(summary, fmt.Sprintf("Port did not return the key %q after writing it.", key))
			return
		}
		object, flattenErr := aggregationPropertiesFlattenProperty(stored[key])
		if flattenErr != nil {
			resp.Diagnostics.AddError(summary, fmt.Sprintf("key %q: %s", key, flattenErr))
			return
		}
		elements[key] = object
	}
	properties, diags := types.MapValue(aggregationPropertiesPropertyType(), elements)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	next := plan
	next.Properties = properties
	if resp.Private != nil {
		resp.Diagnostics.Append(writeAggregationPropertiesOwned(ctx, resp.Private, keys)...)
	}
	resp.Diagnostics.Append(setAggregationPropertiesIdentity(ctx, resp.Identity, next.Blueprint)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *aggregationPropertiesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state aggregationPropertiesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint := state.Blueprint.ValueString()
	summary := aggregationPropertiesSummary("Deleting", blueprint)

	var owned []string
	var recorded bool
	if req.Private != nil {
		var diags diag.Diagnostics
		owned, recorded, diags = readAggregationPropertiesOwned(ctx, req.Private)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if !recorded {
		var keys []string
		if !state.Properties.IsNull() && !state.Properties.IsUnknown() {
			for key := range state.Properties.Elements() {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		resp.Diagnostics.AddWarning("No aggregation property removed",
			fmt.Sprintf("port_aggregation_properties for blueprint %q was imported and never applied, so it owns no key and nothing was removed from Port (keys read: %s). "+
				"Run an apply once with the keys to manage in the configuration, then destroy, to remove them.", blueprint, strings.Join(keys, ", ")))
		return
	}

	current, err := r.client.GetAggregationProperties(ctx, blueprint)
	if errors.Is(err, portclient.ErrNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	var remove []string
	for _, key := range owned {
		if _, present := current[key]; present {
			remove = append(remove, key)
		}
	}
	if len(remove) == 0 {
		return
	}
	sort.Strings(remove)

	step := aggregationPropertiesStep{}
	for _, key := range remove {
		step[key] = nil
	}
	_, err = r.client.PatchAggregationProperties(ctx, blueprint, step)
	if err == nil {
		return
	}
	apiErr, isAPIError := aggregationPropertiesAPIError(err)
	if !isAPIError {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	switch {
	case apiErr.StatusCode == 404:
		return
	case apiErr.StatusCode == 400 || apiErr.StatusCode == 422 || apiErr.StatusCode >= 500:
		readBack, getErr := r.client.GetAggregationProperties(ctx, blueprint)
		if errors.Is(getErr, portclient.ErrNotFound) {
			return
		}
		if getErr == nil && aggregationPropertiesStepApplied(step, readBack) {
			return
		}
	}
	resp.Diagnostics.AddError(summary, err.Error())
}

// ImportState accepts the blueprint identifier as the ID, or a resource identity (Terraform 1.12+).
func (r *aggregationPropertiesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var blueprint string
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity aggregationPropertiesIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		blueprint = identity.Blueprint.ValueString()
	} else {
		blueprint = req.ID
	}
	if err := validate.AggregationPropertiesCheckBlueprintIdentifier(blueprint); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected <blueprint>, the identifier of the blueprint, got %q: %s", blueprint, err))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("blueprint"), blueprint)...)
	resp.Diagnostics.Append(setAggregationPropertiesIdentity(ctx, resp.Identity, types.StringValue(blueprint))...)
}

func setAggregationPropertiesIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, blueprint types.String) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, aggregationPropertiesIdentityModel{Blueprint: blueprint})
}
