// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

//nolint:paralleltest // Uses process-wide environment variables and Viper settings.
func TestGetCLIClientTimeoutPerRPC(t *testing.T) {
	t.Cleanup(viper.Reset)
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"value":"test-token"}`))
	}))
	t.Cleanup(auth.Close)
	t.Setenv(cli.MinderAuthTokenEnvVar, "")
	t.Setenv(cli.GitHubActionsTokenEnv, "test-request")
	t.Setenv(cli.GitHubActionsEndpoint, auth.URL)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	minderv1.RegisterUserServiceServer(server, &timeoutUserService{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	viper.Set("grpc_server.host", "127.0.0.1")
	viper.Set("grpc_server.port", listener.Addr().(*net.TCPAddr).Port)
	viper.Set("cli.context_timeout", 1)
	viper.Set("verbose", true)
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&stderr)
	cmd.SetContext(t.Context())

	client, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewUserServiceClient)
	require.NoError(t, err)
	defer cleanup()
	require.Same(t, t.Context(), cmd.Context())

	// The first call uses its entire timeout. The second must still reach the server.
	slow := metadata.AppendToOutgoingContext(cmd.Context(), "slow", "true")
	_, err = client.GetUser(slow, &minderv1.GetUserRequest{})
	require.Equal(t, codes.DeadlineExceeded, status.Code(err))
	_, err = client.GetUser(cmd.Context(), &minderv1.GetUserRequest{})
	require.NoError(t, err)
	require.Contains(t, stderr.String(), "Request ID: second-call")

	ctx, cancel := context.WithCancel(cmd.Context())
	cancel()
	_, err = client.GetUser(ctx, &minderv1.GetUserRequest{})
	require.Equal(t, codes.Canceled, status.Code(err))
}

type timeoutUserService struct {
	minderv1.UnimplementedUserServiceServer
}

func (*timeoutUserService) GetUser(ctx context.Context, _ *minderv1.GetUserRequest) (*minderv1.GetUserResponse, error) {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 2*time.Second {
		return nil, status.Error(codes.Internal, "missing configured RPC timeout")
	}
	if len(metadata.ValueFromIncomingContext(ctx, "slow")) > 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &minderv1.GetUserResponse{}, grpc.SetHeader(ctx, metadata.Pairs("request-id", "second-call"))
}
