// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

func TestProviderConfigFromArg(t *testing.T) {
	t.Parallel()

	t.Run("returns nil for empty config source", func(t *testing.T) {
		t.Parallel()

		cfg, err := providerConfigFromArg(context.Background(), "", nil)
		require.NoError(t, err)
		assert.Nil(t, cfg)
	})

	t.Run("parses valid JSON from stdin (-)", func(t *testing.T) {
		t.Parallel()

		jsonInput := `{"endpoint": "https://gitlab.example.com/api/v4", "name": "my-gitlab"}`
		reader := strings.NewReader(jsonInput)

		cfg, err := providerConfigFromArg(context.Background(), "-", reader)
		require.NoError(t, err)
		require.NotNil(t, cfg)

		fields := cfg.GetFields()
		assert.Equal(t, "https://gitlab.example.com/api/v4", fields["endpoint"].GetStringValue())
		assert.Equal(t, "my-gitlab", fields["name"].GetStringValue())
	})

	t.Run("fails on malformed JSON from stdin", func(t *testing.T) {
		t.Parallel()

		malformedJSON := `{"endpoint": "incomplete`
		reader := strings.NewReader(malformedJSON)

		_, err := providerConfigFromArg(context.Background(), "-", reader)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "error parsing provider configuration")
	})

	t.Run("fails when file does not exist", func(t *testing.T) {
		t.Parallel()

		_, err := providerConfigFromArg(context.Background(), "non_existent_provider_config.json", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "error opening file arg")
	})
}

func TestCallBackServerCancelsPerCallContexts(t *testing.T) {
	t.Parallel()

	client := mockv1.NewMockOAuthServiceClient(gomock.NewController(t))
	var prev context.Context
	calls := 0

	client.EXPECT().
		VerifyProviderCredential(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ *minderv1.VerifyProviderCredentialRequest, _ ...grpc.CallOption) (*minderv1.VerifyProviderCredentialResponse, error) {
			if prev != nil {
				assert.ErrorIs(t, prev.Err(), context.Canceled, "previous context must be cancelled before next poll")
			}
			prev = ctx
			calls++
			return &minderv1.VerifyProviderCredentialResponse{Created: calls >= 3}, nil
		}).
		Times(3)

	cmd := &cobra.Command{}
	cmd.SetErr(io.Discard)

	done := make(chan bool, 1)

	go callBackServer(t.Context(), cmd, "test-project", 0, done, client, time.Now(), "test-state")

	select {
	case ok := <-done:
		require.True(t, ok)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the callBackServer to finish")
	}

	require.ErrorIs(t, prev.Err(), context.Canceled, "final poll context must be cancelled")
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestEnrollProviderCmd(t *testing.T) {
	const zeroUUID = "00000000-0000-0000-0000-000000000000"

	tests := []cli.CmdTestCase{
		{
			Name: "enroll using token - successful creation and token storage",
			Args: []string{
				"provider", "enroll",
				"--class", "gitlab",
				"--token", "glpat-testtoken123",
				"--owner", "my-org",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "gitlab",
								SupportedAuthFlows: []minderv1.AuthorizationFlow{
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
								},
							},
						},
					}, nil)

				provClient.EXPECT().
					CreateProvider(gomock.Any(), gomock.Any()).
					Return(&minderv1.CreateProviderResponse{}, nil)

				oauthClient.EXPECT().
					StoreProviderToken(gomock.Any(), gomock.Any()).
					Return(&minderv1.StoreProviderTokenResponse{}, nil)

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedStderr: "Provider enrolled successfully\n",
		},
		{
			Name: "enroll using token - provider already exists updates token",
			Args: []string{
				"provider", "enroll",
				"--class", "gitlab",
				"--token", "glpat-testtoken123",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "gitlab",
								SupportedAuthFlows: []minderv1.AuthorizationFlow{
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
								},
							},
						},
					}, nil)

				provClient.EXPECT().
					CreateProvider(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.AlreadyExists, "provider already exists"))

				oauthClient.EXPECT().
					StoreProviderToken(gomock.Any(), gomock.Any()).
					Return(&minderv1.StoreProviderTokenResponse{}, nil)

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedStderr: "Provider enrolled successfully\n",
		},
		{
			Name: "enroll using token - create provider fails with internal error",
			Args: []string{
				"provider", "enroll",
				"--class", "gitlab",
				"--token", "glpat-testtoken123",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "gitlab",
								SupportedAuthFlows: []minderv1.AuthorizationFlow{
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
								},
							},
						},
					}, nil)

				provClient.EXPECT().
					CreateProvider(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.Internal, "internal server error"))

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedError: "internal server error",
		},
		{
			Name: "enroll using token - store token fails",
			Args: []string{
				"provider", "enroll",
				"--class", "gitlab",
				"--token", "glpat-testtoken123",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "gitlab",
								SupportedAuthFlows: []minderv1.AuthorizationFlow{
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
								},
							},
						},
					}, nil)

				provClient.EXPECT().
					CreateProvider(gomock.Any(), gomock.Any()).
					Return(&minderv1.CreateProviderResponse{}, nil)

				oauthClient.EXPECT().
					StoreProviderToken(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.InvalidArgument, "invalid token"))

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedError: "invalid token",
		},
		{
			Name: "enroll with unknown provider class",
			Args: []string{
				"provider", "enroll",
				"--class", "unknown-class",
				"--token", "token123",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "github",
							},
						},
					}, nil)

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedError: "provider class unknown-class not supported",
		},
		{
			Name: "enroll with missing config file",
			Args: []string{
				"provider", "enroll",
				"--class", "gitlab",
				"--provider-config", filepath.Join("testdata", "non_existent.json"),
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedError: "error opening file arg",
		},
		{
			Name: "enroll fails when legacy github provider already enrolled",
			Args: []string{
				"provider", "enroll",
				"--class", "github-app",
				"--name", "my-new-app",
				"--skip-browser",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "github-app",
								SupportedAuthFlows: []minderv1.AuthorizationFlow{
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
								},
							},
						},
					}, nil)

				provClient.EXPECT().
					ListProviders(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProvidersResponse{
						Providers: []*minderv1.Provider{
							{
								Name:             "github",
								Class:            legacyGitHubProvider.ToString(),
								CredentialsState: minderv1.CredentialsState_CREDENTIALS_STATE_SET.ToString(),
							},
						},
					}, nil)

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedError: "it seems you are using the legacy github provider",
		},
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"provider", "enroll", "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder provider enroll"`,
		},
	}

	_ = zeroUUID
	cli.RunCmdTests(t, tests, enrollCmd)
}

// TestEnrollProviderCmdOAuthFlowOutlivesContextTimeout checks that the browser wait isn't cut short by
// cli.context_timeout (#7494).
//
//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestEnrollProviderCmdOAuthFlowOutlivesContextTimeout(t *testing.T) {
	// The first poll comes after 1s, so a 1s timeout has expired by then.
	const shortTimeoutSeconds = 1
	// Delay so the first poll lands clearly after the deadline instead of racing it.
	const authURLDelay = 250 * time.Millisecond

	tests := []cli.CmdTestCase{
		{
			Name: "enrollment wait is not bounded by cli.context_timeout",
			Args: []string{
				"provider", "enroll",
				"--class", "github-app",
				"--skip-browser",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				// RunCmdTests resets viper before MockSetup, so this sticks.
				viper.Set("cli.context_timeout", shortTimeoutSeconds)

				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)

				provClient.EXPECT().
					ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{
						ProviderClassInfos: []*minderv1.ProviderClassInfo{
							{
								Class: "github-app",
								SupportedAuthFlows: []minderv1.AuthorizationFlow{
									minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
								},
							},
						},
					}, nil)

				provClient.EXPECT().
					ListProviders(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						ctx context.Context, _ *minderv1.ListProvidersRequest, _ ...grpc.CallOption,
					) (*minderv1.ListProvidersResponse, error) {
						// Quick RPCs keep the CLI timeout.
						_, hasDeadline := ctx.Deadline()
						assert.True(t, hasDeadline, "quick RPCs should keep the cli.context_timeout deadline")
						return &minderv1.ListProvidersResponse{}, nil
					})

				oauthClient.EXPECT().
					GetAuthorizationURL(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						ctx context.Context, _ *minderv1.GetAuthorizationURLRequest, _ ...grpc.CallOption,
					) (*minderv1.GetAuthorizationURLResponse, error) {
						deadline, hasDeadline := ctx.Deadline()
						assert.True(t, hasDeadline, "quick RPCs should keep the cli.context_timeout deadline")
						assert.LessOrEqual(t, time.Until(deadline), shortTimeoutSeconds*time.Second)
						time.Sleep(authURLDelay)
						return &minderv1.GetAuthorizationURLResponse{Url: "https://example.invalid/auth", State: "state"}, nil
					})

				oauthClient.EXPECT().
					VerifyProviderCredential(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						ctx context.Context, _ *minderv1.VerifyProviderCredentialRequest, _ ...grpc.CallOption,
					) (*minderv1.VerifyProviderCredentialResponse, error) {
						// Like a real gRPC client, fail on an expired context.
						if err := ctx.Err(); err != nil {
							return nil, status.FromContextError(err).Err()
						}
						// Bounded by MAX_WAIT, not by the short timeout.
						_, hasDeadline := ctx.Deadline()
						assert.True(t, hasDeadline)
						return &minderv1.VerifyProviderCredentialResponse{Created: true}, nil
					})

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedStderr: "Provider enrolled successfully\n",
		},
	}

	cli.RunCmdTests(t, tests, enrollCmd)
}
