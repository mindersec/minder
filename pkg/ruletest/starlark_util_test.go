// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

func TestStarlarkValueToGo(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		input    starlark.Value
		expected any
		err      bool
	}{
		{
			name:     "none",
			input:    starlark.None,
			expected: nil,
		},
		{
			name:     "bool true",
			input:    starlark.True,
			expected: true,
		},
		{
			name:     "bool false",
			input:    starlark.False,
			expected: false,
		},
		{
			name:     "int",
			input:    starlark.MakeInt(42),
			expected: int64(42),
		},
		{
			name:     "float",
			input:    starlark.Float(3.14),
			expected: float64(3.14),
		},
		{
			name:     "string",
			input:    starlark.String("hello"),
			expected: "hello",
		},
		{
			name: "list",
			input: starlark.NewList([]starlark.Value{
				starlark.String("a"),
				starlark.MakeInt(1),
			}),
			expected: []any{"a", int64(1)},
		},
		{
			name: "dict",
			input: func() starlark.Value {
				d := starlark.NewDict(2)
				_ = d.SetKey(starlark.String("key1"), starlark.String("val1"))
				_ = d.SetKey(starlark.String("key2"), starlark.MakeInt(2))
				return d
			}(),
			expected: map[string]any{
				"key1": "val1",
				"key2": int64(2),
			},
		},
		{
			name: "nested dict",
			input: func() starlark.Value {
				inner := starlark.NewDict(1)
				_ = inner.SetKey(starlark.String("innerKey"), starlark.String("innerVal"))

				outer := starlark.NewDict(1)
				_ = outer.SetKey(starlark.String("outerKey"), inner)
				return outer
			}(),
			expected: map[string]any{
				"outerKey": map[string]any{
					"innerKey": "innerVal",
				},
			},
		},
		{
			name: "dict with non-string key",
			input: func() starlark.Value {
				d := starlark.NewDict(1)
				_ = d.SetKey(starlark.MakeInt(1), starlark.String("val"))
				return d
			}(),
			expected: nil,
			err:      true,
		},
		{
			name:     "bytes unsupported",
			input:    starlark.Bytes("unsupported"),
			expected: nil,
			err:      true,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := starlarkValueToGo(tc.input)
			if tc.err {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.expected, res)
			}
		})
	}
}

func TestGoToStarlarkValue(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		input    any
		expected any // round-tripped back via starlarkValueToGo for comparison
		wantErr  bool
	}{
		{name: "nil", input: nil, expected: nil},
		{name: "string", input: "hello", expected: "hello"},
		{name: "bool true", input: true, expected: true},
		{name: "bool false", input: false, expected: false},
		// int comes back as int64 after the Starlark round-trip
		{name: "int", input: int(42), expected: int64(42)},
		{name: "int64", input: int64(99), expected: int64(99)},
		{name: "float64", input: float64(3.14), expected: float64(3.14)},
		{name: "json.Number integer", input: json.Number("42"), expected: int64(42)},
		{name: "json.Number negative integer", input: json.Number("-7"), expected: int64(-7)},
		{name: "json.Number float", input: json.Number("3.14"), expected: float64(3.14)},
		{name: "json.Number scientific", input: json.Number("1e5"), expected: float64(1e5)},
		{name: "json.Number invalid", input: json.Number("not-a-number"), wantErr: true},
		{name: "json.Number out of float64 range", input: json.Number("1e400"), wantErr: true},
		{
			name:     "map with json.Number",
			input:    map[string]any{"count": json.Number("2"), "ratio": json.Number("0.5")},
			expected: map[string]any{"count": int64(2), "ratio": float64(0.5)},
		},
		{
			name:     "slice with json.Number",
			input:    []any{json.Number("1"), json.Number("2.5")},
			expected: []any{int64(1), float64(2.5)},
		},
		{
			name:     "map",
			input:    map[string]any{"key": "val", "num": int64(1)},
			expected: map[string]any{"key": "val", "num": int64(1)},
		},
		{
			name:     "slice",
			input:    []any{"a", int64(2)},
			expected: []any{"a", int64(2)},
		},
		{
			name:  "unknown type falls back to string",
			input: struct{ X int }{X: 7},
			// default case: fmt.Sprintf("%v", ...) → "{7}"
			expected: "{7}",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			slVal, err := goToStarlarkValue(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			got, err := starlarkValueToGo(slVal)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, got)
		})
	}
}

// Integers beyond the int64 range must keep their exact value rather than
// being rounded through float64.
func TestGoToStarlarkValueBigInteger(t *testing.T) {
	t.Parallel()

	for _, literal := range []string{"9223372036854775809", "-9223372036854775809", "123456789012345678901234567890"} {
		slVal, err := goToStarlarkValue(json.Number(literal))
		require.NoError(t, err)

		i, ok := slVal.(starlark.Int)
		require.True(t, ok, "expected starlark.Int, got %T", slVal)
		assert.Equal(t, literal, i.String())
	}
}
