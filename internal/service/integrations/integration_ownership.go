// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// integrationOwnedKey is the private-state key that records what the configuration owned at the last write.
const integrationOwnedKey = "integration_owned"

// integrationOwnership is the ownership record. It is written only by a Create or Update whose write succeeded,
// from the configuration: never by import, read or plan. Spec present means spec is configured and owned whole,
// Config present means config is configured and owned whole (also as {}); only the presence is read. Both are
// written with empty lists, and a record with key lists, written by an earlier build, reads with the same meaning.
// Attrs lists the configured title, version, pinned_version and changelog_destination.
type integrationOwnership struct {
	V      int                  `json:"v"`
	Attrs  []string             `json:"attrs"`
	Spec   *map[string][]string `json:"spec,omitempty"`
	Config *[]string            `json:"config,omitempty"`
}

type integrationPrivateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type integrationPrivateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func (o *integrationOwnership) ownsAttr(name string) bool {
	if o == nil {
		return false
	}
	for _, attr := range o.Attrs {
		if attr == name {
			return true
		}
	}
	return false
}

// integrationReadRecord returns the record in private state, or nil when there is none (after an import, or when
// it was lost): the resource is then in import mode. An unreadable record is an error.
func integrationReadRecord(ctx context.Context, private integrationPrivateReader) (*integrationOwnership, diag.Diagnostics) {
	var diags diag.Diagnostics
	raw, d := private.GetKey(ctx, integrationOwnedKey)
	diags.Append(d...)
	if diags.HasError() || raw == nil {
		return nil, diags
	}
	var record integrationOwnership
	if err := json.Unmarshal(raw, &record); err != nil || record.V != 1 {
		detail := "The record of the attributes this resource owns in private state cannot be read"
		if err != nil {
			detail += ": " + err.Error()
		} else {
			detail += fmt.Sprintf(": unsupported version %d", record.V)
		}
		diags.AddError("Unreadable ownership record", detail+". Remove the resource from state with terraform state rm and import it again.")
		return nil, diags
	}
	return &record, diags
}

// integrationWriteRecord stores the record in private state.
func integrationWriteRecord(ctx context.Context, private integrationPrivateWriter, record *integrationOwnership) diag.Diagnostics {
	if record == nil {
		return nil
	}
	raw, err := json.Marshal(record)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Cannot record the owned attributes", err.Error())
		return diags
	}
	return private.SetKey(ctx, integrationOwnedKey, raw)
}

func integrationConfigured(isNull, isUnknown bool) bool { return !isNull && !isUnknown }

// integrationRecordFromConfig builds the record from the configuration of an apply: spec and config are owned
// when they are configured, also as {}.
func integrationRecordFromConfig(cfg integrationResourceModel) *integrationOwnership {
	record := &integrationOwnership{V: 1, Attrs: []string{}}
	for _, item := range []struct {
		name       string
		configured bool
	}{
		{"changelog_destination", integrationConfigured(cfg.ChangelogDestination.IsNull(), cfg.ChangelogDestination.IsUnknown())},
		{"pinned_version", integrationConfigured(cfg.PinnedVersion.IsNull(), cfg.PinnedVersion.IsUnknown())},
		{"title", integrationConfigured(cfg.Title.IsNull(), cfg.Title.IsUnknown())},
		{"version", integrationConfigured(cfg.Version.IsNull(), cfg.Version.IsUnknown())},
	} {
		if item.configured {
			record.Attrs = append(record.Attrs, item.name)
		}
	}
	sort.Strings(record.Attrs)
	if integrationConfigured(cfg.Spec.IsNull(), cfg.Spec.IsUnknown()) {
		record.Spec = &map[string][]string{}
	}
	if integrationConfigured(cfg.Config.IsNull(), cfg.Config.IsUnknown()) {
		record.Config = &[]string{}
	}
	return record
}

// integrationRemovals lists the owned attributes that the configuration no longer sets and that cannot be removed:
// spec and config as whole documents (Port replaces them as a whole and documents no way to clear them)
// and changelog_destination. It judges only known configuration. title, pinned_version and version are not listed
// here (they plan as unknown, see integrationRemovedAttrs). A key removed inside a configured document is not a
// removal: the document is sent whole without it.
func integrationRemovals(record *integrationOwnership, cfg integrationResourceModel) []string {
	var out []string
	if record == nil {
		return out
	}
	if record.Spec != nil && cfg.Spec.IsNull() {
		out = append(out, "spec")
	}
	if record.Config != nil && cfg.Config.IsNull() {
		out = append(out, "config")
	}
	if record.ownsAttr("changelog_destination") && cfg.ChangelogDestination.IsNull() {
		out = append(out, "changelog_destination")
	}
	return out
}

// integrationRemovedAttrs lists the owned title, pinned_version and version that the configuration no longer sets.
func integrationRemovedAttrs(record *integrationOwnership, cfg integrationResourceModel) []string {
	var out []string
	if record == nil {
		return out
	}
	if record.ownsAttr("title") && cfg.Title.IsNull() {
		out = append(out, "title")
	}
	if record.ownsAttr("pinned_version") && cfg.PinnedVersion.IsNull() {
		out = append(out, "pinned_version")
	}
	if record.ownsAttr("version") && cfg.Version.IsNull() {
		out = append(out, "version")
	}
	return out
}
