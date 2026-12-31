// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const folderDefaultSidebar = portclient.DefaultFolderSidebar

// folderIdentifierPattern is the folder identifier grammar of the Port API.
var folderIdentifierPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\-]+$`)

// folderWritableAttributes are the attributes a write sends besides the identifier.
var folderWritableAttributes = []string{"title", "parent", "after", "icon"}

func folderConfigured(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func folderSidebarValue(v types.String) string {
	if v.IsNull() || v.IsUnknown() || v.ValueString() == "" {
		return folderDefaultSidebar
	}
	return v.ValueString()
}

// expandFolderCreate builds the create body: identifier, title and the optional attributes the configuration
// sets. A value that is not configured is left out, never sent as null.
func expandFolderCreate(plan folderModel) map[string]any {
	body := map[string]any{
		"identifier": plan.Identifier.ValueString(),
		"title":      plan.Title.ValueString(),
	}
	for name, v := range map[string]types.String{"parent": plan.Parent, "after": plan.After, "icon": plan.Icon} {
		if folderConfigured(v) {
			body[name] = v.ValueString()
		}
	}
	return body
}

// expandFolderPatch builds the sparse update body: only the attributes whose planned value differs from the
// state. A removed value is sent as null. The identifier is never part of it: changing it replaces the folder.
func expandFolderPatch(plan, state folderModel) map[string]any {
	body := map[string]any{}
	if !plan.Title.Equal(state.Title) {
		body["title"] = plan.Title.ValueString()
	}
	for name, pair := range map[string][2]types.String{
		"parent": {plan.Parent, state.Parent},
		"after":  {plan.After, state.After},
		"icon":   {plan.Icon, state.Icon},
	} {
		if pair[0].Equal(pair[1]) {
			continue
		}
		if folderConfigured(pair[0]) {
			body[name] = pair[0].ValueString()
		} else {
			body[name] = nil
		}
	}
	return body
}

func folderOptionalString(v *string) types.String {
	if v == nil || *v == "" {
		return types.StringNull()
	}
	return types.StringValue(*v)
}

// flattenFolder is the one conversion from a Port folder to state, used by Create, Read, Update, Import and the
// data source. An absent, null or empty parent and icon are null. The resource keeps after only when the prior
// or planned value is set, because other folders and pages change it; the data source reports it as returned.
// The sidebar comes from the caller: Port does not return it.
func flattenFolder(api *portclient.Folder, sidebar string, priorAfter types.String, dataSource bool) folderModel {
	model := folderModel{
		Identifier: types.StringValue(api.Identifier),
		Title:      types.StringValue(api.Title),
		Sidebar:    types.StringValue(sidebar),
		Parent:     folderOptionalString(api.Parent),
		Icon:       folderOptionalString(api.Icon),
		After:      types.StringNull(),
	}
	if dataSource || folderConfigured(priorAfter) {
		model.After = folderOptionalString(api.After)
	}
	return model
}

// folderSettledFunc reports whether a folder shows every value the plan configures: the title always, and parent,
// after and icon when they are set. Values that are not configured are never awaited.
func folderSettledFunc(plan folderModel) func(*portclient.Folder) bool {
	return func(f *portclient.Folder) bool {
		return len(folderUnsettledAttributes(plan, f)) == 0
	}
}

// folderUnsettledAttributes names the configured attributes that the folder does not show yet.
func folderUnsettledAttributes(plan folderModel, f *portclient.Folder) []string {
	var out []string
	if f.Title != plan.Title.ValueString() {
		out = append(out, "title")
	}
	for name, pair := range map[string]struct {
		want types.String
		got  *string
	}{"parent": {plan.Parent, f.Parent}, "after": {plan.After, f.After}, "icon": {plan.Icon, f.Icon}} {
		if folderConfigured(pair.want) && !folderOptionalString(pair.got).Equal(pair.want) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// folderImportFormats names both accepted import ID formats in every import error.
const folderImportFormats = `"<identifier>" (sidebar "catalog") or "<sidebar>,<identifier>"`

// parseFolderImportID splits an import ID: "<identifier>" for the default sidebar, or "<sidebar>,<identifier>"
// split on the first comma. A comma is outside the identifier grammar, so the split is unambiguous. Nothing is
// trimmed.
func parseFolderImportID(id string) (sidebar, identifier string, err error) {
	sidebar, identifier = folderDefaultSidebar, id
	if before, after, found := strings.Cut(id, ","); found {
		sidebar, identifier = before, after
	}
	if sidebar == "" || identifier == "" || !folderIdentifierPattern.MatchString(identifier) {
		return "", "", fmt.Errorf("invalid import ID %q: expected %s; the identifier may use only letters, digits and the characters @, _, = and -", id, folderImportFormats)
	}
	return sidebar, identifier, nil
}

func folderImportHint(sidebar, identifier string) string {
	return fmt.Sprintf("terraform import port_folder.<name> %s (or %s,%s)", identifier, sidebar, identifier)
}

// folderScope is the Port scope an operation needs.
func folderScope(summaryVerb string) string {
	switch summaryVerb {
	case "Creating":
		return "create:pages"
	case "Updating":
		return "update:pages"
	default:
		return "delete:pages"
	}
}

// folderNamedAttribute returns the one sent attribute that Port's message names as a whole word, in any letter case.
func folderNamedAttribute(message string, sent map[string]any) (string, bool) {
	var named []string
	for _, name := range folderWritableAttributes {
		if _, ok := sent[name]; !ok {
			continue
		}
		if regexp.MustCompile(`(?i)\b` + name + `\b`).MatchString(message) {
			named = append(named, name)
		}
	}
	if len(named) == 1 {
		return named[0], true
	}
	return "", false
}

func folderSentAttributes(sent map[string]any) string {
	var names []string
	for _, name := range folderWritableAttributes {
		if _, ok := sent[name]; ok {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

// folderAddWriteError maps a failed POST or PATCH to a diagnostic. verb is "Creating" or "Updating"; sent holds
// the request body. A 400, 404 or 422 that Port ties to one sent attribute becomes an attribute error; a 404
// is checked against the sidebar; everything else is a general error. A configured value is never dropped.
func folderAddWriteError(ctx context.Context, c *portclient.Client, diags *diag.Diagnostics, verb, sidebar, identifier string, sent map[string]any, err error) {
	summary := fmt.Sprintf("%s port_folder (%s)", verb, identifier)
	var apiErr *portclient.FolderAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, err.Error())
		return
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		if attr, ok := folderNamedAttribute(apiErr.Message, sent); ok {
			diags.AddAttributeError(path.Root(attr), summary, apiErr.Error())
			return
		}
		if apiErr.StatusCode == http.StatusNotFound {
			if _, readErr := c.GetFolderFresh(ctx, sidebar, identifier); portclient.IsFolderSidebarMissing(readErr) {
				diags.AddAttributeError(path.Root("sidebar"), summary, fmt.Sprintf("sidebar %q not found in Port. %s", sidebar, apiErr.Error()))
				return
			}
			_, hasParent := sent["parent"]
			_, hasAfter := sent["after"]
			if hasParent != hasAfter {
				attr := "after"
				if hasParent {
					attr = "parent"
				}
				diags.AddAttributeError(path.Root(attr), summary, fmt.Sprintf("Port did not find the folder that %q names. %s", attr, apiErr.Error()))
				return
			}
		}
		diags.AddError(summary, fmt.Sprintf("Port rejected the request. Sent attributes: %s. %s", folderSentAttributes(sent), apiErr.Error()))
	case http.StatusForbidden:
		diags.AddError(summary, fmt.Sprintf("%s This operation needs the %s scope.", apiErr.Error(), folderScope(verb)))
	default:
		diags.AddError(summary, apiErr.Error())
	}
}
