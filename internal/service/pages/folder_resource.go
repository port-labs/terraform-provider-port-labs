// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                   = (*folderResource)(nil)
	_ resource.ResourceWithConfigure      = (*folderResource)(nil)
	_ resource.ResourceWithImportState    = (*folderResource)(nil)
	_ resource.ResourceWithIdentity       = (*folderResource)(nil)
	_ resource.ResourceWithValidateConfig = (*folderResource)(nil)
)

// NewFolderResource returns the port_folder resource.
func NewFolderResource() resource.Resource {
	return &folderResource{}
}

func init() {
	framework.RegisterResource("port_folder", NewFolderResource)
}

type folderResource struct {
	client *portclient.Client
}

func (r *folderResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_folder"
}

func (r *folderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = folderResourceSchema()
}

func (r *folderResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = folderIdentitySchema()
}

func (r *folderResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// ValidateConfig rejects what the configuration alone shows to be wrong: a folder cannot be its own parent or
// follow itself.
func (r *folderResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config folderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || !folderConfigured(config.Identifier) {
		return
	}
	for name, v := range map[string]types.String{"parent": config.Parent, "after": config.After} {
		if folderConfigured(v) && v.ValueString() == config.Identifier.ValueString() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid "+name,
				fmt.Sprintf("%s must differ from identifier: a folder cannot be its own parent or follow itself.", name))
		}
	}
}

func (r *folderResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with Port credentials before managing folders.")
		return false
	}
	return true
}

// setFolderIdentity sets the resource identity. Terraform versions without identity support pass nil.
func setFolderIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, sidebar, identifier string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}
	diags.Append(identity.Set(ctx, &folderIdentityModel{
		Sidebar:    types.StringValue(sidebar),
		Identifier: types.StringValue(identifier),
	})...)
}

// folderStateAfterWrite builds the state a Create or Update stores. It flattens the write response. When the
// response has no usable folder, or shows a different value than one the plan configures, it reads the sidebar
// until the configured values show up or FolderSettleMaxWait ends; values that are not configured are never
// awaited. On a timeout the state holds the last folder seen and unsettled names the attributes that differ.
//
// A write Port answered with a usable folder (or a folder the settle read saw) is confirmed: when the settle read
// then fails (5xx, transport error, cancelled context) the state still holds that folder, readErr carries the
// failure, and unsettled names what the folder does not show. Only when Port confirmed no folder at all is err
// returned and no state built.
func (r *folderResource) folderStateAfterWrite(ctx context.Context, sidebar string, plan folderModel, written *portclient.Folder) (state folderModel, unsettled []string, readErr, err error) {
	settled := folderSettledFunc(plan)
	folder := written
	if folder == nil || !settled(folder) {
		last, waitErr := r.client.WaitFolderSettled(ctx, sidebar, plan.Identifier.ValueString(), settled)
		if waitErr == nil {
			folder = last
		} else {
			if last != nil {
				folder = last
			}
			if folder == nil {
				return folderModel{}, nil, nil, waitErr
			}
			unsettled = folderUnsettledAttributes(plan, folder)
			if !errors.Is(waitErr, portclient.ErrFolderNotSettled) {
				readErr = waitErr
			}
		}
	}
	return flattenFolder(folder, sidebar, plan.After, false), unsettled, readErr, nil
}

func (r *folderResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan folderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !r.requireClient(&resp.Diagnostics) {
		return
	}

	sidebar := folderSidebarValue(plan.Sidebar)
	identifier := plan.Identifier.ValueString()
	body := expandFolderCreate(plan)

	written, err := r.client.CreateFolder(ctx, sidebar, body)
	if err != nil {
		r.addCreateError(ctx, &resp.Diagnostics, sidebar, identifier, body, err)
		return
	}

	state, unsettled, readErr, err := r.folderStateAfterWrite(ctx, sidebar, plan, written)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Creating port_folder (%s)", identifier),
			fmt.Sprintf("Port accepted the request but the folder could not be read back: %s\n\nThe folder %q may exist in sidebar %q. Check it in Port and import it if it does: %s",
				err, identifier, sidebar, folderImportHint(sidebar, identifier)))
		return
	}
	setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	switch {
	case readErr != nil:
		resp.Diagnostics.AddError(fmt.Sprintf("Creating port_folder (%s)", identifier),
			fmt.Sprintf("The folder was created, but reading it back failed: %s\n\nPort confirmed the folder, so it is saved as tainted; the next apply replaces it. Values not yet confirmed: %v.", readErr, unsettled))
	case len(unsettled) > 0:
		resp.Diagnostics.AddError(fmt.Sprintf("Creating port_folder (%s)", identifier),
			fmt.Sprintf("The folder was created, but Port did not report the configured values of %v within %s. The resource is saved as tainted.", unsettled, portclient.FolderSettleMaxWait))
	}
}

// addCreateError explains a failed create. A POST is sent once and never replayed or adopted after an ambiguous
// failure: an existing folder gets an import hint, and a 5xx or a lost connection says the folder may
// exist.
func (r *folderResource) addCreateError(ctx context.Context, diags *diag.Diagnostics, sidebar, identifier string, body map[string]any, err error) {
	summary := fmt.Sprintf("Creating port_folder (%s)", identifier)
	existsMessage := fmt.Sprintf("A folder %q already exists in sidebar %q. Terraform did not change it. Import it instead: %s",
		identifier, sidebar, folderImportHint(sidebar, identifier))

	if errors.Is(err, portclient.ErrConflict) {
		diags.AddError(summary, existsMessage+"\n\n"+err.Error())
		return
	}
	var apiErr *portclient.FolderAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode >= http.StatusInternalServerError {
		diags.AddError(summary, err.Error()+fmt.Sprintf("\n\nPort did not confirm the request, so the folder %q may have been created in sidebar %q. Check it in Port and import it if it exists: %s",
			identifier, sidebar, folderImportHint(sidebar, identifier)))
		return
	}
	if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusUnprocessableEntity {
		// Port documents no status for a duplicate identifier: one read tells a duplicate from a rejected body.
		if _, getErr := r.client.GetFolderFresh(ctx, sidebar, identifier); getErr == nil {
			diags.AddError(summary, existsMessage+"\n\n"+err.Error())
			return
		}
	}
	folderAddWriteError(ctx, r.client, diags, "Creating", sidebar, identifier, body, err)
}

func (r *folderResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state folderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !r.requireClient(&resp.Diagnostics) {
		return
	}

	sidebar := folderSidebarValue(state.Sidebar)
	identifier := state.Identifier.ValueString()
	folder, err := r.client.GetFolder(ctx, sidebar, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Folder not found",
			fmt.Sprintf("port_folder %q in sidebar %q no longer exists in Port and was removed from Terraform state.", identifier, sidebar))
		setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_folder (%s)", identifier), err.Error())
		return
	}

	next := flattenFolder(folder, sidebar, state.After, false)
	setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *folderResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state folderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !r.requireClient(&resp.Diagnostics) {
		return
	}

	sidebar := folderSidebarValue(state.Sidebar)
	identifier := state.Identifier.ValueString()
	keepPrior := func() {
		setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}

	patch := expandFolderPatch(plan, state)
	if len(patch) == 0 {
		next := plan
		next.Sidebar = types.StringValue(sidebar)
		setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		return
	}

	written, err := r.client.UpdateFolder(ctx, sidebar, identifier, patch)
	if err != nil {
		folderAddWriteError(ctx, r.client, &resp.Diagnostics, "Updating", sidebar, identifier, patch, err)
		keepPrior()
		return
	}

	next, unsettled, readErr, err := r.folderStateAfterWrite(ctx, sidebar, plan, written)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Updating port_folder (%s)", identifier),
			fmt.Sprintf("Port accepted the update but the folder could not be read back: %s", err))
		keepPrior()
		return
	}
	setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	switch {
	case readErr != nil:
		resp.Diagnostics.AddError(fmt.Sprintf("Updating port_folder (%s)", identifier),
			fmt.Sprintf("Port accepted the update, but reading the folder back failed: %s\n\nThe state holds what Port confirmed. Values not yet confirmed: %v.", readErr, unsettled))
	case len(unsettled) > 0:
		resp.Diagnostics.AddError(fmt.Sprintf("Updating port_folder (%s)", identifier),
			fmt.Sprintf("Port accepted the update, but did not report the configured values of %v within %s. The state holds what Port reports.", unsettled, portclient.FolderSettleMaxWait))
	}
}

func (r *folderResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state folderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !r.requireClient(&resp.Diagnostics) {
		return
	}

	sidebar := folderSidebarValue(state.Sidebar)
	identifier := state.Identifier.ValueString()
	if err := r.client.DeleteFolder(ctx, sidebar, identifier); err != nil {
		summary := fmt.Sprintf("Deleting port_folder (%s)", identifier)
		var apiErr *portclient.FolderAPIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
			resp.Diagnostics.AddError(summary, fmt.Sprintf("%s This operation needs the %s scope.", err, folderScope("Deleting")))
			return
		}
		resp.Diagnostics.AddError(summary, err.Error())
	}
}

// ImportState reads the folder from the resource identity when one is given and ignores the ID then. Otherwise
// the ID is "<identifier>" (sidebar catalog) or "<sidebar>,<identifier>". Read fills the rest.
func (r *folderResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	sidebar, identifier := "", ""
	var err error
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity folderIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		sidebar, identifier = identity.Sidebar.ValueString(), identity.Identifier.ValueString()
		if sidebar == "" || !folderIdentifierPattern.MatchString(identifier) {
			err = fmt.Errorf("invalid resource identity sidebar %q and identifier %q: the sidebar must be non-empty and the identifier may use only letters, digits and the characters @, _, = and -", sidebar, identifier)
		}
	} else {
		sidebar, identifier, err = parseFolderImportID(req.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("sidebar"), sidebar)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	setFolderIdentity(ctx, resp.Identity, sidebar, identifier, &resp.Diagnostics)
}
