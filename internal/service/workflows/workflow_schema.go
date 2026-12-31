// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	workflowResourceDescription = "Manages a Port workflow: its settings, its nodes and the connections between them. " +
		"Terraform owns the whole workflow document."
	workflowDataSourceDescription = "Provides details about a Port workflow, read by its identifier."
	workflowIdentityDescription   = "Identifier of the workflow."
)

// workflowWithDerivedRules appends the rules that follow from the field table itself (present-only Required children
// and jq twins) to every object, element and nested field, recursively.
func workflowWithDerivedRules(f workflowField) workflowField {
	kids := make([]workflowField, len(f.kids))
	for i, k := range f.kids {
		kids[i] = workflowWithDerivedRules(k)
	}
	f.kids = kids
	if f.kind != workflowObject && f.kind != workflowObjectList && f.kind != workflowObjectMap {
		return f
	}
	var derived []workflowRule
	var required []string
	var twins [][2]string
	for _, k := range kids {
		if k.presentReq {
			required = append(required, k.name)
		}
		if k.twin {
			twins = append(twins, [2]string{k.name, k.name + "_jq_query"})
		}
	}
	if len(required) > 0 {
		derived = append(derived, workflowRuleRequire(required))
	}
	if len(twins) > 0 {
		derived = append(derived, workflowRuleTwins(twins))
	}
	f.objVals = append(derived, f.objVals...)
	return f
}

func workflowStringValidators(f workflowField) []validator.String {
	var out []validator.String
	if len(f.oneOf) > 0 {
		out = append(out, stringvalidator.OneOf(f.oneOf...))
	}
	switch {
	case f.minLen > 0 && f.maxLen > 0:
		out = append(out, stringvalidator.LengthBetween(f.minLen, f.maxLen))
	case f.maxLen > 0:
		out = append(out, stringvalidator.LengthAtMost(f.maxLen))
	case f.minLen > 0:
		out = append(out, stringvalidator.LengthAtLeast(f.minLen))
	}
	if f.pattern != nil {
		out = append(out, stringvalidator.RegexMatches(f.pattern, f.patternTx))
	}
	if f.kind == workflowJSON && f.jsonKind != workflowJSONAny {
		out = append(out, workflowJSONKindValidator{kind: f.jsonKind})
	}
	return out
}

func workflowObjectValidators(f workflowField) []validator.Object {
	if len(f.objVals) == 0 {
		return nil
	}
	return []validator.Object{workflowObjectValidator{rules: f.objVals}}
}

func workflowNestedAttributes(kids []workflowField) map[string]rschema.Attribute {
	out := make(map[string]rschema.Attribute, len(kids))
	for _, k := range kids {
		out[k.name] = workflowAttribute(k)
	}
	return out
}

func workflowNestedBlocks(kids []workflowField) (map[string]rschema.Attribute, map[string]rschema.Block) {
	attrs := map[string]rschema.Attribute{}
	blocks := map[string]rschema.Block{}
	for _, k := range kids {
		if k.block && (k.kind == workflowObject || k.kind == workflowObjectList) {
			blocks[k.name] = workflowBlock(k)
		} else {
			attrs[k.name] = workflowAttribute(k)
		}
	}
	return attrs, blocks
}

// workflowAttribute renders a field as a resource attribute (nested kinds as nested attributes).
func workflowAttribute(f workflowField) rschema.Attribute {
	desc := f.describe()
	optional, required := !f.req, f.req
	switch f.kind {
	case workflowString:
		return rschema.StringAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required, Validators: workflowStringValidators(f)}
	case workflowJSON:
		return rschema.StringAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required,
			CustomType: jsontypes.NormalizedType{}, Validators: workflowStringValidators(f)}
	case workflowInt64:
		return rschema.Int64Attribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required, Validators: workflowInt64Validators(f)}
	case workflowFloat64:
		return rschema.Float64Attribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required}
	case workflowBool:
		return rschema.BoolAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required}
	case workflowStringList, workflowFloatList, workflowMapList, workflowStringMap:
		return workflowCollectionAttribute(f, desc, optional, required)
	case workflowObject:
		return rschema.SingleNestedAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required,
			Attributes: workflowNestedAttributes(f.kids), Validators: workflowObjectValidators(f)}
	case workflowObjectList:
		return rschema.ListNestedAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required,
			NestedObject: rschema.NestedAttributeObject{Attributes: workflowNestedAttributes(f.kids), Validators: workflowObjectValidators(f)},
			Validators:   workflowListValidators(f)}
	default: // workflowObjectMap
		return rschema.MapNestedAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required,
			NestedObject: rschema.NestedAttributeObject{Attributes: workflowNestedAttributes(f.kids), Validators: workflowObjectValidators(f)}}
	}
}

func workflowCollectionAttribute(f workflowField, desc string, optional, required bool) rschema.Attribute {
	switch f.kind {
	case workflowStringList:
		return rschema.ListAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required, ElementType: types.StringType, Validators: workflowListValidators(f)}
	case workflowFloatList:
		return rschema.ListAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required, ElementType: types.Float64Type, Validators: workflowListValidators(f)}
	case workflowMapList:
		return rschema.ListAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required, ElementType: types.MapType{ElemType: types.StringType}}
	default:
		return rschema.MapAttribute{Description: desc, MarkdownDescription: desc, Optional: optional, Required: required, ElementType: types.StringType, Validators: workflowMapValidators(f)}
	}
}

func workflowInt64Validators(f workflowField) []validator.Int64 {
	switch {
	case f.hasRange:
		return []validator.Int64{int64validator.Between(f.lo, f.hi)}
	case f.minInt:
		return []validator.Int64{int64validator.AtLeast(f.lo)}
	}
	return nil
}

func workflowListValidators(f workflowField) []validator.List {
	if f.maxItems > 0 {
		return []validator.List{listvalidator.SizeAtMost(f.maxItems)}
	}
	return nil
}

func workflowMapValidators(f workflowField) []validator.Map {
	if len(f.mapKeyNot) > 0 {
		return []validator.Map{workflowMapKeysValidator{reserved: f.mapKeyNot}}
	}
	return nil
}

// workflowBlock renders an object or object list field as a block.
func workflowBlock(f workflowField) rschema.Block {
	desc := f.describe()
	attrs, blocks := workflowNestedBlocks(f.kids)
	if f.kind == workflowObject {
		return rschema.SingleNestedBlock{Description: desc, MarkdownDescription: desc, Attributes: attrs, Blocks: blocks, Validators: workflowObjectValidators(f)}
	}
	object := rschema.NestedBlockObject{Attributes: attrs, Blocks: blocks, Validators: workflowObjectValidators(f)}
	return rschema.ListNestedBlock{Description: desc, MarkdownDescription: desc, NestedObject: object, Validators: workflowListValidators(f)}
}

func workflowResourceSchema() rschema.Schema {
	root := workflowRootFields()
	for i := range root {
		root[i] = workflowWithDerivedRules(root[i])
	}
	identifier := workflowIdentifierAttr("identifier", "The identifier of the workflow. Changing it replaces the workflow.")
	identifierAttr := rschema.StringAttribute{
		Description: identifier.describe(), MarkdownDescription: identifier.describe(), Required: true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:    workflowStringValidators(identifier),
	}
	computed := func(desc string) rschema.StringAttribute {
		desc = workflowDescriptionStart(desc)
		return rschema.StringAttribute{Description: desc, MarkdownDescription: desc, Computed: true}
	}
	timestamp := func(desc string) rschema.StringAttribute {
		return rschema.StringAttribute{Description: desc, MarkdownDescription: desc, Computed: true, CustomType: timetypes.RFC3339Type{}}
	}
	createdBy := computed("The user or machine that created the current version of the workflow.")

	attrs := map[string]rschema.Attribute{
		"identifier": identifierAttr,
		"allow_anyone_to_view_runs": rschema.BoolAttribute{
			Description:         "Whether to let any user view this workflow's runs. When omitted, Port applies its default (`true`).",
			MarkdownDescription: "Whether to let any user view this workflow's runs. When omitted, Port applies its default (`true`).",
			Optional:            true, Computed: true,
		},
		"workflow_version_identifier": computed("The identifier of the current workflow version. Every update that changes the workflow creates a new version."),
		"created_at":                  timestamp("When the current version of the workflow was created (Port stamps every version), as an RFC 3339 timestamp."),
		"created_by":                  createdBy,
		"updated_at":                  timestamp("When the workflow was last updated, as an RFC 3339 timestamp."),
		"updated_by":                  computed("The user or machine that last updated the workflow."),
	}
	blocks := map[string]rschema.Block{}
	for _, f := range root {
		if f.block {
			blocks[f.name] = workflowBlock(f)
		} else {
			attrs[f.name] = workflowAttribute(f)
		}
	}
	return rschema.Schema{
		Description:         workflowResourceDescription,
		MarkdownDescription: workflowResourceDescription,
		Attributes:          attrs,
		Blocks:              blocks,
	}
}

func workflowIdentitySchema() identityschema.Schema {
	return identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"identifier": identityschema.StringAttribute{
			Description:       workflowIdentityDescription,
			RequiredForImport: true,
		},
	}}
}

// ---- data source schema: generated from the resource schema so the two cannot diverge

func workflowDataSourceSchema() dschema.Schema {
	rs := workflowResourceSchema()
	attrs := workflowDataSourceAttributes(rs.Attributes, rs.Blocks)
	identifier := workflowIdentifierAttr("identifier", "The identifier of the workflow to read.")
	attrs["identifier"] = dschema.StringAttribute{
		Description: identifier.describe(), MarkdownDescription: identifier.describe(), Required: true,
		Validators: workflowStringValidators(identifier),
	}
	// Port's own order is not relied on: without a configuration to follow, nodes and connections are sorted.
	for name, order := range map[string]string{
		"node":        " Nodes are ordered by `identifier`.",
		"connections": " Connections are ordered by source, target and outlet.",
	} {
		if list, ok := attrs[name].(dschema.ListNestedAttribute); ok {
			list.Description += order
			list.MarkdownDescription += order
			attrs[name] = list
		}
	}
	return dschema.Schema{Description: workflowDataSourceDescription, MarkdownDescription: workflowDataSourceDescription, Attributes: attrs}
}

func workflowDataSourceAttributes(attrs map[string]rschema.Attribute, blocks map[string]rschema.Block) map[string]dschema.Attribute {
	out := make(map[string]dschema.Attribute, len(attrs)+len(blocks))
	for name, a := range attrs {
		out[name] = workflowDataSourceAttribute(a)
	}
	for name, b := range blocks {
		switch blk := b.(type) {
		case rschema.SingleNestedBlock:
			out[name] = dschema.SingleNestedAttribute{Description: blk.Description, MarkdownDescription: blk.MarkdownDescription, Computed: true,
				Attributes: workflowDataSourceAttributes(blk.Attributes, blk.Blocks)}
		case rschema.ListNestedBlock:
			out[name] = dschema.ListNestedAttribute{Description: blk.Description, MarkdownDescription: blk.MarkdownDescription, Computed: true,
				NestedObject: dschema.NestedAttributeObject{Attributes: workflowDataSourceAttributes(blk.NestedObject.Attributes, blk.NestedObject.Blocks)}}
		}
	}
	return out
}

func workflowDataSourceAttribute(a rschema.Attribute) dschema.Attribute {
	switch x := a.(type) {
	case rschema.StringAttribute:
		return dschema.StringAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true, CustomType: x.CustomType}
	case rschema.Int64Attribute:
		return dschema.Int64Attribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true}
	case rschema.Float64Attribute:
		return dschema.Float64Attribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true}
	case rschema.BoolAttribute:
		return dschema.BoolAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true}
	case rschema.ListAttribute:
		return dschema.ListAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true, ElementType: x.ElementType}
	case rschema.MapAttribute:
		return dschema.MapAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true, ElementType: x.ElementType}
	case rschema.SingleNestedAttribute:
		return dschema.SingleNestedAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true,
			Attributes: workflowDataSourceAttributes(x.Attributes, nil)}
	case rschema.ListNestedAttribute:
		return dschema.ListNestedAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true,
			NestedObject: dschema.NestedAttributeObject{Attributes: workflowDataSourceAttributes(x.NestedObject.Attributes, nil)}}
	case rschema.MapNestedAttribute:
		return dschema.MapNestedAttribute{Description: x.Description, MarkdownDescription: x.MarkdownDescription, Computed: true,
			NestedObject: dschema.NestedAttributeObject{Attributes: workflowDataSourceAttributes(x.NestedObject.Attributes, nil)}}
	}
	panic("port_workflow: unsupported resource attribute type in the data source conversion")
}
