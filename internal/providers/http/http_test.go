// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/telemetry"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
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
		{
			name:            "HTML characters are not escaped",
			body:            map[string]any{"q": "a<b&c"},
			wantBody:        `{"q":"a<b&c"}` + "\n",
			wantContentType: "application/json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rest, err := NewREST(
				&minderv1.RESTProviderConfig{BaseUrl: proto.String("https://api.example.com/")},
				telemetry.NewNoopMetrics(),
				credentials.NewGitHubTokenCredential("token"),
			)
			require.NoError(t, err)

			req, err := rest.NewRequest("POST", "graphql", tt.body)
			require.NoError(t, err)
			require.Equal(t, "https://api.example.com/graphql", req.URL.String())
			require.Equal(t, tt.wantContentType, req.Header.Get("Content-Type"))

			if tt.body == nil {
				require.Nil(t, req.Body)
				return
			}
			got, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, tt.wantBody, string(got))
		})
	}
}
