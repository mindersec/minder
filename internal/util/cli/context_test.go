// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

//nolint:paralleltest // Uses process-wide environment variables and Viper settings.
func TestGetCLIClientTimeoutStartsAfterAuthentication(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Set("cli.context_timeout", 1)

	// Record when the token is issued so we can check the full RPC timeout
	// without sleeping through it.
	issued := make(chan time.Time, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		issued <- time.Now()
		_, _ = w.Write([]byte(`{"value":"test-token"}`))
	}))
	defer server.Close()
	t.Setenv(cli.MinderAuthTokenEnvVar, "")
	t.Setenv(cli.GitHubActionsTokenEnv, "test-request")
	t.Setenv(cli.GitHubActionsEndpoint, server.URL)

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	_, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewProjectsServiceClient)
	require.NoError(t, err)
	defer cleanup()

	deadline, ok := cmd.Context().Deadline()
	require.True(t, ok)
	require.Len(t, issued, 1)
	require.GreaterOrEqual(t, deadline.Sub(<-issued), time.Second)
	require.LessOrEqual(t, time.Until(deadline), time.Second)
}
