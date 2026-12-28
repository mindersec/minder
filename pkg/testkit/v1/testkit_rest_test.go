// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rest ingester and rest remediation pass decoded JSON (a map, a slice,
// a scalar or nil) as the body. TestKit must encode it the way the GitHub and
// GitLab providers do, instead of expecting []byte.
func TestTestKitNewRequestBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		body        any
		wantBody    any
		wantNoBody  bool
		contentType string
	}{
		{
			name:        "map from a body template",
			body:        map[string]any{"query": "{ repository { name } }", "first": float64(10)},
			wantBody:    map[string]any{"query": "{ repository { name } }", "first": float64(10)},
			contentType: "application/json",
		},
		{
			name:        "list",
			body:        []any{"a", "b"},
			wantBody:    []any{"a", "b"},
			contentType: "application/json",
		},
		{
			name:        "characters HTML-escaping would change",
			body:        map[string]any{"filter": "a<b && c>d"},
			wantBody:    map[string]any{"filter": "a<b && c>d"},
			contentType: "application/json",
		},
		{
			name:       "no body",
			body:       nil,
			wantNoBody: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotBody []byte
			var gotContentType string
			tk := NewTestKit(WithHandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotContentType = r.Header.Get("Content-Type")
				var err error
				gotBody, err = io.ReadAll(r.Body)
				assert.NoError(t, err)
				w.WriteHeader(http.StatusOK)
			}))

			req, err := tk.NewRequest(http.MethodPost, "https://api.example.com/graphql", tt.body)
			require.NoError(t, err)
			resp, err := tk.Do(context.Background(), req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			assert.Equal(t, tt.contentType, gotContentType)
			if tt.wantNoBody {
				assert.Empty(t, gotBody)
				return
			}
			assert.NotContains(t, string(gotBody), `\u003c`, "body should not be HTML-escaped")
			var decoded any
			require.NoError(t, json.Unmarshal(gotBody, &decoded))
			assert.Equal(t, tt.wantBody, decoded)
		})
	}
}

func TestTestKitNewRequestUnencodableBody(t *testing.T) {
	t.Parallel()

	_, err := NewTestKit().NewRequest(http.MethodPost, "https://api.example.com", map[string]any{"ch": make(chan int)})
	require.ErrorContains(t, err, "request body")
}
