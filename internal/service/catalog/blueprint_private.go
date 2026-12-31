// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// Private-state keys holding the keys of each shared map that this resource owns.
const (
	blueprintOwnedSchemaPropertiesKey = "owned_schema_property_keys"
	blueprintOwnedRelationsKey        = "owned_relation_keys"
	blueprintOwnedMirrorKey           = "owned_mirror_property_keys"
	blueprintOwnedCalculationKey      = "owned_calculation_property_keys"
)

// blueprintPrivateReader and blueprintPrivateWriter are the parts of the framework's private state this file uses.
type blueprintPrivateReader interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}

type blueprintPrivateWriter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

// readBlueprintOwnership returns the owned keys recorded in private state. A set that was never recorded is nil:
// that is the state after import, when ownership is unknown.
func readBlueprintOwnership(ctx context.Context, private blueprintPrivateReader) (blueprintOwnership, diag.Diagnostics) {
	var diags diag.Diagnostics
	var owned blueprintOwnership
	for key, target := range map[string]*map[string]bool{
		blueprintOwnedSchemaPropertiesKey: &owned.SchemaProperties,
		blueprintOwnedRelationsKey:        &owned.Relations,
		blueprintOwnedMirrorKey:           &owned.MirrorProperties,
		blueprintOwnedCalculationKey:      &owned.CalculationProperties,
	} {
		raw, keyDiags := private.GetKey(ctx, key)
		diags.Append(keyDiags...)
		if raw == nil {
			continue
		}
		var keys []string
		if err := json.Unmarshal(raw, &keys); err != nil {
			diags.AddError("Reading owned keys", fmt.Sprintf("private state %q is not a list of keys: %s", key, err))
			continue
		}
		set := make(map[string]bool, len(keys))
		for _, name := range keys {
			set[name] = true
		}
		*target = set
	}
	return owned, diags
}

func writeBlueprintOwnership(ctx context.Context, private blueprintPrivateWriter, owned blueprintOwnership) diag.Diagnostics {
	var diags diag.Diagnostics
	for key, set := range map[string]map[string]bool{
		blueprintOwnedSchemaPropertiesKey: owned.SchemaProperties,
		blueprintOwnedRelationsKey:        owned.Relations,
		blueprintOwnedMirrorKey:           owned.MirrorProperties,
		blueprintOwnedCalculationKey:      owned.CalculationProperties,
	} {
		keys := slices.Sorted(maps.Keys(set))
		if keys == nil {
			keys = []string{}
		}
		raw, err := json.Marshal(keys)
		if err != nil {
			diags.AddError("Writing owned keys", err.Error())
			continue
		}
		diags.Append(private.SetKey(ctx, key, raw)...)
	}
	return diags
}
