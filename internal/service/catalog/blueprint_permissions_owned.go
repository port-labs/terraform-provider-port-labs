// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

const blueprintPermissionsOwnedPrivateKey = "owned_map_keys"

// blueprintPermissionsOwnedKeys are the `update_properties` and `update_relations` keys this resource wrote. They
// live in private state, never in the schema: a key set by another tool, or adopted by import, is not owned and is
// never named in a request.
type blueprintPermissionsOwnedKeys struct {
	UpdateProperties []string `json:"update_properties,omitempty"`
	UpdateRelations  []string `json:"update_relations,omitempty"`
}

// blueprintPermissionsPrivateStore is the part of the framework's private state this resource uses.
type blueprintPermissionsPrivateStore interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func loadBlueprintPermissionsOwnedKeys(ctx context.Context, store blueprintPermissionsPrivateStore) (blueprintPermissionsOwnedKeys, diag.Diagnostics) {
	var owned blueprintPermissionsOwnedKeys
	if store == nil {
		return owned, nil
	}
	raw, diags := store.GetKey(ctx, blueprintPermissionsOwnedPrivateKey)
	if diags.HasError() || len(raw) == 0 {
		return owned, diags
	}
	if err := json.Unmarshal(raw, &owned); err != nil {
		diags.AddError("Invalid private state", "The recorded blueprint permission keys cannot be read: "+err.Error())
		return blueprintPermissionsOwnedKeys{}, diags
	}
	return owned, diags
}

func saveBlueprintPermissionsOwnedKeys(ctx context.Context, store blueprintPermissionsPrivateStore, owned blueprintPermissionsOwnedKeys) diag.Diagnostics {
	if store == nil {
		return nil
	}
	raw, err := json.Marshal(owned)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Invalid private state", "The blueprint permission keys cannot be recorded: "+err.Error())
		return diags
	}
	return store.SetKey(ctx, blueprintPermissionsOwnedPrivateKey, raw)
}

// blueprintPermissionsOwnedKeysOf lists the map keys the plan declares: after a write these are the keys this
// resource owns.
func blueprintPermissionsOwnedKeysOf(entities *blueprintPermissionsEntitiesModel) blueprintPermissionsOwnedKeys {
	var owned blueprintPermissionsOwnedKeys
	if entities == nil {
		return owned
	}
	for key := range entities.UpdateProperties {
		owned.UpdateProperties = append(owned.UpdateProperties, key)
	}
	for key := range entities.UpdateRelations {
		owned.UpdateRelations = append(owned.UpdateRelations, key)
	}
	sort.Strings(owned.UpdateProperties)
	sort.Strings(owned.UpdateRelations)
	return owned
}
