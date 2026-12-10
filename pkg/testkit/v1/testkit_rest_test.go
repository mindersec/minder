// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

// this function checks that NewRequest accepts different kinds
// of request bodies and sends the right content for each
func TestNewRequest_Body(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body any
		want string
	}{
		{name: "nil", body: nil, want: ""},
		{name: "bytes", body: []byte("raw"), want: "raw"},
		{name: "JSON object", body: map[string]any{"query": "x"}, want: `{"query":"x"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, err := NewTestKit().NewRequest("POST", "http://example.com", tt.body)
			require.NoError(t, err)

			got, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, tt.want, string(got))
		})
	}
}
