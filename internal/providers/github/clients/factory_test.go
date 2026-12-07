// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package clients

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/providers/credentials"
	provtelemetry "github.com/mindersec/minder/internal/providers/telemetry"
)

func TestBuildClientAuthorizationHeader(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		token      string
		wantHeader []string
	}{
		{name: "with token", token: "fake-token", wantHeader: []string{"Bearer fake-token"}},
		{name: "without token", token: "", wantHeader: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotHeader []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHeader = r.Header.Values("Authorization")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()

			factory := &githubClientFactory{metrics: provtelemetry.NewNoopMetrics()}
			client, err := factory.buildClient(srv.URL+"/", credentials.NewGitHubTokenCredential(tt.token))
			require.NoError(t, err)

			_, _, err = client.Repositories.Get(context.Background(), "owner", "repo")
			require.NoError(t, err)

			assert.Equal(t, tt.wantHeader, gotHeader)
		})
	}
}
