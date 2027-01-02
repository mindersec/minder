// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
)

type cancelOnMessage struct {
	cancel context.CancelFunc
}

func (w cancelOnMessage) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "Waiting for token") {
		w.cancel()
	}
	return len(p), nil
}

func TestBrowserLoginStopsWhenContextIsCanceled(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("browser stub uses xdg-open")
	}

	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "xdg-open"), []byte("#!/bin/sh\nexit 0\n"), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                issuer.URL,
			"authorization_endpoint":                issuer.URL + "/authorize",
			"token_endpoint":                        issuer.URL + "/token",
			"jwks_uri":                              issuer.URL + "/keys",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	defer issuer.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := &cobra.Command{}
	cmd.SetErr(cancelOnMessage{cancel: cancel})
	cmd.SetOut(io.Discard)

	type result struct {
		token *oauth2.Token
		err   error
	}
	done := make(chan result, 1)
	go func() {
		token, err := loginWithBrowserFlow(ctx, cmd, nil, issuer.URL, "minder", []string{"openid"}, make(chan loginError))
		done <- result{token: token, err: err}
	}()
	select {
	case got := <-done:
		require.Nil(t, got.token)
		require.ErrorIs(t, got.err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("browser login kept waiting after its context was canceled")
	}
}

func TestTimeoutInterceptorCancelsAfterRPC(t *testing.T) {
	t.Parallel()

	parent, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var call context.Context
	invoke := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		call = ctx
		return ctx.Err()
	}
	err := timeoutInterceptor(time.Hour)(parent, "/test", nil, nil, nil, invoke)
	require.NoError(t, err)
	want, _ := parent.Deadline()
	got, ok := call.Deadline()
	require.True(t, ok)
	require.Equal(t, want, got)
	require.ErrorIs(t, call.Err(), context.Canceled)
	require.NoError(t, parent.Err())
}
