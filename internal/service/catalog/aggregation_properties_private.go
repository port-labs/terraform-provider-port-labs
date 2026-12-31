// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// aggregationPropertiesOwnedKey is the private-state key that records which aggregation property keys this
// resource owns. The value is {"keys": [<sorted keys>]}. Create and Update record the
// configured keys; ModifyPlan records them after an import. Nothing is owned because Read found it.
const aggregationPropertiesOwnedKey = "owned_aggregation_keys"

type aggregationPropertiesPrivateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type aggregationPropertiesPrivateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

type aggregationPropertiesOwnedRecord struct {
	Keys []string `json:"keys"`
}

// readAggregationPropertiesOwned returns the recorded owned keys and whether a record exists. No record means
// the resource was imported and has not been applied since.
func readAggregationPropertiesOwned(ctx context.Context, private aggregationPropertiesPrivateReader) ([]string, bool, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, aggregationPropertiesOwnedKey)
	if diags.HasError() || len(raw) == 0 {
		return nil, false, diags
	}
	var record aggregationPropertiesOwnedRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		diags.AddError("Reading owned aggregation property keys", fmt.Sprintf("private state %q is not valid: %s", aggregationPropertiesOwnedKey, err))
		return nil, false, diags
	}
	return record.Keys, true, diags
}

func writeAggregationPropertiesOwned(ctx context.Context, private aggregationPropertiesPrivateWriter, keys []string) diag.Diagnostics {
	sorted := append([]string{}, keys...)
	sort.Strings(sorted)
	raw, err := json.Marshal(aggregationPropertiesOwnedRecord{Keys: sorted})
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Recording owned aggregation property keys", err.Error())
		return diags
	}
	return private.SetKey(ctx, aggregationPropertiesOwnedKey, raw)
}
