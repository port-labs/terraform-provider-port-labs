// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func blueprintRelationTestDecode(t *testing.T, raw string) *portclient.BlueprintRelation {
	t.Helper()
	var relation portclient.BlueprintRelation
	if err := json.Unmarshal([]byte(raw), &relation); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return &relation
}

func TestBlueprintRelationFlattenCreateEqualsGet(t *testing.T) {
	t.Parallel()

	const body = `{"target":"team","many":false,"required":true,"title":null,"description":"","type":"single","union":false}`
	fromCreate := blueprintRelationValuesFrom(blueprintRelationTestDecode(t, body))
	fromGet := blueprintRelationValuesFrom(blueprintRelationTestDecode(t, body))
	if fromCreate != fromGet {
		t.Fatalf("create and get flatten differ:\ncreate=%#v\nget=%#v", fromCreate, fromGet)
	}
	if !fromCreate.Title.IsNull() || !fromCreate.Description.IsNull() {
		t.Fatalf("title = %v, description = %v, want known nulls for null and empty values", fromCreate.Title, fromCreate.Description)
	}
	if fromCreate.Title.IsUnknown() || fromCreate.Description.IsUnknown() {
		t.Fatal("title and description must be known after apply")
	}
	if fromCreate.Target.ValueString() != "team" || fromCreate.Many.ValueBool() || !fromCreate.Required.ValueBool() {
		t.Fatalf("values = %#v", fromCreate)
	}
}

func TestBlueprintRelationFlattenKeepsSetValues(t *testing.T) {
	t.Parallel()

	values := blueprintRelationValuesFrom(blueprintRelationTestDecode(t, `{"target":"team","many":true,"required":false,"title":"Owner","description":"Who owns it"}`))
	if values.Title.ValueString() != "Owner" || values.Description.ValueString() != "Who owns it" || !values.Many.ValueBool() {
		t.Fatalf("values = %#v", values)
	}
}

func TestBlueprintRelationExpandUsesPriorStateForUnsetValues(t *testing.T) {
	t.Parallel()

	prior := blueprintRelationResourceModel{
		Title:       types.StringValue("Owner"),
		Description: types.StringNull(),
		Many:        types.BoolValue(true),
		Required:    types.BoolValue(true),
	}
	plan := blueprintRelationResourceModel{
		Target:      types.StringValue("team"),
		Title:       types.StringUnknown(),
		Description: types.StringUnknown(),
		Many:        types.BoolUnknown(),
		Required:    types.BoolValue(false),
	}
	got := expandBlueprintRelation(plan, prior)
	if got.Target != "team" || !got.Many || got.Required {
		t.Fatalf("input = %+v, want many from state and required from plan", got)
	}
	if got.Title == nil || *got.Title != "Owner" || got.Description != nil {
		t.Fatalf("input = %+v, want the state title kept and no description", got)
	}

	create := expandBlueprintRelation(blueprintRelationResourceModel{
		Target: types.StringValue("team"), Title: types.StringUnknown(), Description: types.StringUnknown(),
		Many: types.BoolUnknown(), Required: types.BoolUnknown(),
	}, blueprintRelationResourceModel{})
	if create.Many || create.Required || create.Title != nil || create.Description != nil {
		t.Fatalf("create input = %+v, want the API defaults and no title or description", create)
	}
}

func TestBlueprintRelationImportIDSplitsOnFirstComma(t *testing.T) {
	t.Parallel()

	blueprint, identifier, err := parseBlueprintRelationImportID("team:platform/a,owner")
	if err != nil {
		t.Fatalf("parseBlueprintRelationImportID: %v", err)
	}
	if blueprint != "team:platform/a" || identifier != "owner" {
		t.Fatalf("got (%q, %q), want (team:platform/a, owner)", blueprint, identifier)
	}
	for _, bad := range []string{"", "svc", ",owner", "svc,", "svc,owner,extra", "svc:owner"} {
		_, _, err := parseBlueprintRelationImportID(bad)
		if err == nil || !strings.Contains(err.Error(), "<blueprint>,<identifier>") {
			t.Fatalf("parseBlueprintRelationImportID(%q) = %v, want an error stating the format", bad, err)
		}
	}
}

func TestBlueprintRelationErrorPathNamesTheAttribute(t *testing.T) {
	t.Parallel()

	cases := []struct {
		status  int
		message string
		want    path.Path
	}{
		{http.StatusNotFound, `Blueprint "svc" was not found`, path.Root("blueprint")},
		{http.StatusNotFound, `Target blueprint "x" was not found`, path.Root("target")},
		{http.StatusUnprocessableEntity, "body/relations/owner/title must NOT have more than 100 characters", path.Root("title")},
		{http.StatusBadRequest, "required relation cycle", path.Root("required")},
		{http.StatusBadRequest, "something else", path.Root("identifier")},
	}
	for _, tc := range cases {
		if got := blueprintRelationErrorPath(tc.status, tc.message); !got.Equal(tc.want) {
			t.Errorf("blueprintRelationErrorPath(%d, %q) = %s, want %s", tc.status, tc.message, got, tc.want)
		}
	}
}

// blueprintRelationValidationCases is shared with TestAccPortBlueprintRelation_validation: one case per
// validator, each with the summary line the framework prints for it (summaries are never line-wrapped).
var blueprintRelationValidationCases = []struct {
	name, attribute, value, pattern string
}{
	{"empty blueprint", "blueprint", "", "Invalid Attribute Value Length"},
	{"blueprint too long", "blueprint", strings.Repeat("a", 101), "Invalid Attribute Value Length"},
	{"blueprint characters", "blueprint", "a b", "Invalid Attribute Value Match"},
	{"dot blueprint", "blueprint", "..", "Invalid Attribute Value"},
	{"empty identifier", "identifier", "", "Invalid Attribute Value Length"},
	{"identifier too long", "identifier", strings.Repeat("a", 101), "Invalid Attribute Value Length"},
	{"identifier characters", "identifier", "a:b", "Invalid Attribute Value Match"},
	{"empty target", "target", "", "Invalid Attribute Value Length"},
	{"target characters", "target", "a,b", "Invalid Attribute Value Match"},
	{"dot target", "target", ".", "Invalid Attribute Value"},
	{"empty title", "title", "", "Invalid Attribute Value Length"},
	{"title too long", "title", strings.Repeat("t", 101), "Invalid Attribute Value Length"},
	{"empty description", "description", "", "Invalid Attribute Value Length"},
}

func TestBlueprintRelationValidatorsRejectInvalidConfig(t *testing.T) {
	ctx := context.Background()
	server := blueprintRelationReviewServer(t, newBlueprintRelationFake())
	typ := blueprintRelationReviewResourceType(t, server)

	for _, tc := range blueprintRelationValidationCases {
		t.Run(tc.name, func(t *testing.T) {
			config := blueprintRelationReviewConfig("owner", "team", map[string]tftypes.Value{
				tc.attribute: blueprintRelationReviewString(tc.value),
			})
			resp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
				TypeName: "port_blueprint_relation",
				Config:   blueprintRelationReviewDynamic(t, typ, blueprintRelationReviewObject(typ, config)),
			})
			if err != nil {
				t.Fatal(err)
			}
			errs := blueprintRelationReviewErrors(resp.Diagnostics)
			if errs == "" {
				t.Fatal("invalid configuration passed plan-time validation")
			}
			if !regexp.MustCompile(tc.pattern).MatchString(errs) {
				t.Fatalf("diagnostic %q does not match %q: the acceptance ExpectError step would not match", errs, tc.pattern)
			}
		})
	}

	valid := blueprintRelationReviewConfig("owner_1-@=", "target.v2", map[string]tftypes.Value{
		"blueprint":   blueprintRelationReviewString("svc:x/y@z+1.0_a-b"),
		"title":       blueprintRelationReviewString(strings.Repeat("t", 100)),
		"description": blueprintRelationReviewString("d"),
	})
	resp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_blueprint_relation",
		Config:   blueprintRelationReviewDynamic(t, typ, blueprintRelationReviewObject(typ, valid)),
	})
	if err != nil {
		t.Fatal(err)
	}
	blueprintRelationReviewNoErrors(t, "ValidateResourceConfig of a valid config", resp.Diagnostics)
}

func blueprintRelationTestCreate(ctx context.Context, t *testing.T, fake *blueprintRelationFake, force types.Bool) *resource.CreateResponse {
	t.Helper()
	s := blueprintRelationResourceSchema()
	plan := blueprintRelationReviewModel("owner")
	plan.Force = force
	plan.Title = types.StringUnknown()
	plan.Description = types.StringUnknown()
	plan.Many = types.BoolUnknown()
	plan.Required = types.BoolUnknown()

	r := &blueprintRelationResource{client: blueprintRelationReviewClient(t, fake)}
	nullState := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	resp := &resource.CreateResponse{State: nullState, Identity: blueprintRelationReviewIdentity(ctx)}
	planned := tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	if diags := planned.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("building plan: %v", diags)
	}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, resp)
	return resp
}

func TestBlueprintRelationCreateFailsWhenKeyExistsUnlessForced(t *testing.T) {
	ctx := context.Background()

	fake := newBlueprintRelationFake()
	fake.seed("owner", map[string]any{"target": "team", "many": false, "required": false})
	resp := blueprintRelationTestCreate(ctx, t, fake, types.BoolNull())
	if !resp.Diagnostics.HasError() {
		t.Fatal("Create over an existing key succeeded without force")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(detail, `"owner"`) || !strings.Contains(detail, "terraform import port_blueprint_relation.<name> svc,owner") {
		t.Fatalf("detail = %q, want the key and the import command", detail)
	}
	for _, request := range fake.recorded() {
		if request.Method != http.MethodGet {
			t.Fatalf("request %s sent although the key exists and force is unset", request.Method)
		}
	}

	forced := blueprintRelationTestCreate(ctx, t, fake, types.BoolValue(true))
	if forced.Diagnostics.HasError() {
		t.Fatalf("Create with force failed: %v", forced.Diagnostics)
	}
	if forced.State.Raw.IsNull() {
		t.Fatal("Create with force left no state")
	}
}

func TestBlueprintRelationCreateReportsMissingBlueprintOnBlueprint(t *testing.T) {
	ctx := context.Background()
	fake := newBlueprintRelationFake()
	fake.exists = false

	resp := blueprintRelationTestCreate(ctx, t, fake, types.BoolNull())
	if !resp.Diagnostics.HasError() {
		t.Fatal("Create on a missing blueprint succeeded")
	}
	if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, "does not exist") {
		t.Fatalf("detail = %q, want the missing blueprint named", detail)
	}
	for _, request := range fake.recorded() {
		if request.Method != http.MethodGet {
			t.Fatalf("request %s sent for a missing blueprint", request.Method)
		}
	}
}

func TestBlueprintRelationSchemaCarriesIdentityAndNoId(t *testing.T) {
	t.Parallel()

	s := blueprintRelationResourceSchema()
	if _, ok := s.Attributes["id"]; ok {
		t.Fatal("schema has an id attribute; Port relations are keyed by blueprint and identifier")
	}
	identity := blueprintRelationIdentitySchema()
	for _, name := range []string{"blueprint", "identifier"} {
		if attr, ok := identity.Attributes[name]; !ok || !attr.IsRequiredForImport() {
			t.Fatalf("identity attribute %q missing or not required for import", name)
		}
	}
	for name, attribute := range s.Attributes {
		if attribute.IsComputed() && attribute.IsRequired() {
			t.Fatalf("attribute %q is Required and Computed", name)
		}
	}
}

func TestBlueprintRelationUpdateWithOnlyForceChangedSendsNothing(t *testing.T) {
	ctx := context.Background()
	s := blueprintRelationResourceSchema()
	fake := newBlueprintRelationFake()
	r := &blueprintRelationResource{client: blueprintRelationReviewClient(t, fake)}

	prior := blueprintRelationReviewModel("owner")
	prior.Title = types.StringValue("Owner")
	plan := prior
	plan.Force = types.BoolValue(true)
	plan.Description = types.StringUnknown()

	planned := tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	if diags := planned.Set(ctx, &plan); diags.HasError() {
		t.Fatalf("building plan: %v", diags)
	}
	resp := &resource.UpdateResponse{
		State:    blueprintRelationReviewTfsdkState(ctx, s, prior),
		Identity: blueprintRelationReviewIdentity(ctx),
	}
	r.Update(ctx, resource.UpdateRequest{Plan: planned, State: blueprintRelationReviewTfsdkState(ctx, s, prior)}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if got := fake.recorded(); len(got) != 0 {
		t.Fatalf("requests = %+v, want none when only force changed", got)
	}
	var next blueprintRelationResourceModel
	if diags := resp.State.Get(ctx, &next); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if !next.Force.ValueBool() || next.Description.IsUnknown() || next.Title.ValueString() != "Owner" {
		t.Fatalf("state = %+v, want force set and every computed value known", next)
	}
}
