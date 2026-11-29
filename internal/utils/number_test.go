package utils

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAsFloat64(t *testing.T) {
	t.Run("float64", func(t *testing.T) {
		v, err := AsFloat64(1.5)
		require.NoError(t, err)
		assert.InDelta(t, 1.5, v, 0)
	})

	t.Run("int", func(t *testing.T) {
		v, err := AsFloat64(2)
		require.NoError(t, err)
		assert.InDelta(t, 2, v, 0)
	})

	t.Run("json.Number", func(t *testing.T) {
		v, err := AsFloat64(json.Number("2.25"))
		require.NoError(t, err)
		assert.InDelta(t, 2.25, v, 0)
	})

	t.Run("unsupported type", func(t *testing.T) {
		_, err := AsFloat64("not-a-number")
		require.Error(t, err)
	})
}