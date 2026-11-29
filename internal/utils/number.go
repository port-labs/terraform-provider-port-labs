package utils

import (
	"encoding/json"
	"fmt"
)

// AsFloat64 coerces JSON API number values (which may decode as float64, int, or json.Number)
// into a float64. Workflow number input defaults accept decimals as well as whole numbers.
func AsFloat64(value any) (float64, error) {
	switch v := value.(type) {
	case float64:
		return v, nil
	case float32:
		return float64(v), nil
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case json.Number:
		return v.Float64()
	default:
		return 0, fmt.Errorf("expected a number, got %T", value)
	}
}