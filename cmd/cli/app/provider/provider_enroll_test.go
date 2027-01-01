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

func TestCallBackServerPollsUntilCreated(t *testing.T) {
	t.Parallel()

	client := mockv1.NewMockOAuthServiceClient(gomock.NewController(t))
	poll := client.EXPECT().VerifyProviderCredential(gomock.Any(), gomock.Any()).
		Return(&minderv1.VerifyProviderCredentialResponse{}, nil)
	client.EXPECT().VerifyProviderCredential(gomock.Any(), gomock.Any()).
		After(poll).Return(&minderv1.VerifyProviderCredentialResponse{Created: true}, nil)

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
			Name: "oauth credential check failure returns an error",
			Args: []string{"provider", "enroll", "--class", "github-app", "--skip-browser"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				provClient := mockv1.NewMockProvidersServiceClient(ctrl)
				oauthClient := mockv1.NewMockOAuthServiceClient(ctrl)
				provClient.EXPECT().ListProviderClasses(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProviderClassesResponse{ProviderClassInfos: []*minderv1.ProviderClassInfo{{
						Class: "github-app",
						SupportedAuthFlows: []minderv1.AuthorizationFlow{
							minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
						},
					}}}, nil)
				provClient.EXPECT().ListProviders(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListProvidersResponse{}, nil)
				oauthClient.EXPECT().GetAuthorizationURL(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetAuthorizationURLResponse{Url: "https://example.invalid/auth", State: "state"}, nil)
				oauthClient.EXPECT().VerifyProviderCredential(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.Internal, "credential check failed"))

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				return cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
			},
			ExpectedError:  "provider enrollment failed",
			ExpectedStderr: "Failed to enroll provider",
		},
		{
			// The browser wait must not be capped by cli.context_timeout (#7494).
			Name: "oauth flow waits past cli.context_timeout",
			Args: []string{
				"provider", "enroll",
				"--class", "github-app",
				"--skip-browser",
			},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				// Shorter than the 5s per-poll timeout, so a later deadline on the poll
				// can only come from MAX_WAIT.
				viper.Set("cli.context_timeout", 1)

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
					Return(&minderv1.ListProvidersResponse{}, nil)

				var authURLDeadline time.Time
				oauthClient.EXPECT().
					GetAuthorizationURL(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						ctx context.Context, _ *minderv1.GetAuthorizationURLRequest, _ ...grpc.CallOption,
					) (*minderv1.GetAuthorizationURLResponse, error) {
						authURLDeadline, _ = ctx.Deadline()
						return &minderv1.GetAuthorizationURLResponse{Url: "https://example.invalid/auth", State: "state"}, nil
					})
				oauthClient.EXPECT().
					VerifyProviderCredential(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						ctx context.Context, _ *minderv1.VerifyProviderCredentialRequest, _ ...grpc.CallOption,
					) (*minderv1.VerifyProviderCredentialResponse, error) {
						deadline, _ := ctx.Deadline()
						assert.True(t, deadline.After(authURLDeadline), "the wait shares the quick RPCs' deadline")
						return &minderv1.VerifyProviderCredentialResponse{Created: true}, nil
					})

				ctx := context.Background()
				ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, provClient)
				ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, oauthClient)
				return ctx
			},
			ExpectedStderr: "Provider enrolled successfully\n",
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
