// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewRequestBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		body            any
		wantBody        string
		wantContentType string
	}{
		{
			name: "nil body",
			body: nil,
		},
		{
			name:     "io.Reader is passed through",
			body:     strings.NewReader("raw"),
			wantBody: "raw",
		},
		{
			name:            "map is JSON encoded",
			body:            map[string]any{"query": "{ viewer { login } }"},
			wantBody:        `{"query":"{ viewer { login } }"}` + "\n",
			wantContentType: "application/json",
		},
		{
			name:            "empty map is JSON encoded",
			body:            map[string]any{},
			wantBody:        "{}\n",
			wantContentType: "application/json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, err := (&TestKit{}).NewRequest("POST", "/graphql", tt.body)
			require.NoError(t, err)
			require.Equal(t, tt.wantContentType, req.Header.Get("Content-Type"))

			got, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, tt.wantBody, string(got))
		})
	}
}
