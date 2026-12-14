// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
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

	t.Run("parses YAML from stdin", func(t *testing.T) {
		t.Parallel()

		cfg, err := providerConfigFromArg(context.Background(), "-", strings.NewReader("account:\n  name: my-gitlab\n"))
		require.NoError(t, err)
		assert.Equal(t, "my-gitlab", cfg.GetFields()["account"].GetStructValue().GetFields()["name"].GetStringValue())
	})

	t.Run("reports both parse errors for malformed stdin", func(t *testing.T) {
		t.Parallel()

		malformedJSON := `{"endpoint": "incomplete`
		reader := strings.NewReader(malformedJSON)

		_, err := providerConfigFromArg(context.Background(), "-", reader)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "error parsing provider configuration")
		assert.Contains(t, err.Error(), "JSON:")
		assert.Contains(t, err.Error(), "YAML:")
	})

	for _, tc := range []struct {
		filename string
		content  string
		wantErr  string
	}{
		{filename: "config.json", content: `{"name":"my-gitlab"}`},
		{filename: "config.yaml", content: "name: my-gitlab"},
		{filename: "config.yml", content: "name: my-gitlab"},
		{filename: "yaml-content.json", content: "name: my-gitlab", wantErr: "error parsing provider configuration"},
		{filename: "config.txt", content: `{"name":"my-gitlab"}`},
		{filename: "config", content: `{"name":"my-gitlab"}`},
		{filename: "extensionless-yaml", content: "name: my-gitlab"},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), tc.filename)
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o600))

			cfg, err := providerConfigFromArg(context.Background(), path, nil)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "my-gitlab", cfg.GetFields()["name"].GetStringValue())
		})
	}

	t.Run("uses the URL path extension despite the query", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("name: my-gitlab"))
		}))
		t.Cleanup(server.Close)

		cfg, err := providerConfigFromArg(context.Background(), server.URL+"/config.yaml?rev=1", nil)
		require.NoError(t, err)
		assert.Equal(t, "my-gitlab", cfg.GetFields()["name"].GetStringValue())
	})

	t.Run("fails when file does not exist", func(t *testing.T) {
		t.Parallel()

		_, err := providerConfigFromArg(context.Background(), "non_existent_provider_config.json", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "error opening file arg")
	})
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
