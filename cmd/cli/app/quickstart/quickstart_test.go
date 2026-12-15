// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package quickstart

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestQuickstartCommand(t *testing.T) {
	tests := []cli.CmdTestCase{
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"quickstart", "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder quickstart"`,
		},
	}

	cli.RunCmdTests(t, tests, cmd)
}

//nolint:paralleltest // This test configures global Viper settings.
func TestQuickstartListsRepositoriesAfterEnrollment(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	cli.ResetEntireTree(cmd)
	t.Cleanup(func() { cli.ResetEntireTree(cmd) })

	require.NoError(t, cmd.PreRunE(cmd, nil))
	require.Equal(t, "github", viper.GetString("class"))
	require.NoError(t, cmd.Flags().Set("provider", "gitlab"))
	require.NoError(t, viper.BindPFlags(cmd.Flags()))
	viper.Set("token", "test-token")

	const policyYAML = "version: v1\ntype: profile\nname: quickstart-profile\n"
	policyPath := filepath.Join(t.TempDir(), "profile.yaml")
	require.NoError(t, os.WriteFile(policyPath, []byte(policyYAML), 0o600))
	viper.Set("policy-url", policyPath)

	var enrolled, listed bool
	conn, err := grpc.NewClient("passthrough:///quickstart-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, _, reply any,
			_ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption,
		) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch method {
			case minderv1.UserService_GetUser_FullMethodName,
				minderv1.ProfileService_CreateProfile_FullMethodName,
				minderv1.ProvidersService_CreateProvider_FullMethodName:
			case minderv1.ProvidersService_ListProviderClasses_FullMethodName:
				response := reply.(*minderv1.ListProviderClassesResponse)
				response.ProviderClassInfos = []*minderv1.ProviderClassInfo{{
					Class:              "gitlab",
					SupportedAuthFlows: []minderv1.AuthorizationFlow{minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT},
				}}
			case minderv1.OAuthService_StoreProviderToken_FullMethodName:
				enrolled = true
			case minderv1.RepositoryService_ListRemoteRepositoriesFromProvider_FullMethodName:
				listed = enrolled
			default:
				return fmt.Errorf("unexpected RPC %s", method)
			}
			return nil
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ctx := cli.WithRPCClient[minderv1.RepositoryServiceClient](t.Context(), minderv1.NewRepositoryServiceClient(conn))
	command := &cobra.Command{}
	command.SetContext(ctx)
	command.SetErr(io.Discard)

	require.NoError(t, runQuickstart(command, conn, func(*cobra.Command, string, string, string, bool) bool {
		return true
	}))
	require.True(t, listed, "quickstart should list repositories after enrollment")
	require.Equal(t, ctx, command.Context())
}

func TestSummarizeResources(t *testing.T) {
	t.Parallel()

	rt := &minderv1.RuleType{
		Name:        "secret_scanning",
		DisplayName: "Secret Scanning",
		Description: "Prevent secret leaks in commits",
	}
	p := &minderv1.Profile{
		Name:        "security-baseline",
		DisplayName: "Security Baseline",
		Remediate:   proto.String("on"),
		Alert:       proto.String("on"),
	}
	ds := &minderv1.DataSource{
		Name: "test_datasource",
	}

	resources := []minderv1.ResourceMeta{rt, p, ds}
	summary := summarizeResources(resources)

	assert.Len(t, summary.RuleTypes, 1)
	assert.Equal(t, "secret_scanning", summary.RuleTypes[0].Name)
	assert.Equal(t, "Secret Scanning", summary.RuleTypes[0].DisplayName)
	assert.Equal(t, "Prevent secret leaks in commits", summary.RuleTypes[0].Description)

	assert.Len(t, summary.Profiles, 1)
	assert.Equal(t, "security-baseline", summary.Profiles[0].Name)
	assert.Equal(t, "Security Baseline", summary.Profiles[0].DisplayName)
	assert.Equal(t, "on", summary.Profiles[0].Remediate)
	assert.Equal(t, "on", summary.Profiles[0].Alert)
}

func TestDescribePolicy(t *testing.T) {
	t.Parallel()

	summary := PolicySummary{
		Profiles: []ProfileDetail{
			{
				Name:        "security-baseline",
				DisplayName: "Security Baseline",
				Remediate:   "on",
				Alert:       "on",
			},
		},
		RuleTypes: []RuleTypeDetail{
			{
				Name:        "secret_scanning",
				DisplayName: "Secret Scanning",
				Description: "Prevent secret leaks",
			},
		},
	}

	desc, err := describePolicy("https://github.com/mindersec/minder-rules-and-profiles?profiles/github", summary)
	require.NoError(t, err)

	assert.Contains(t, desc, "Step 1 - Review Security Baseline Policy")
	assert.Contains(t, desc, "Source: https://github.com/mindersec/minder-rules-and-profiles?profiles/github")
	assert.Contains(t, desc, "Security Baseline (Remediate: on, Alert: on)")
	assert.Contains(t, desc, "Secret Scanning: Prevent secret leaks")
	assert.NotContains(t, desc, "Data Sources:")
}

func TestSummarizeResources_Empty(t *testing.T) {
	t.Parallel()

	summary := summarizeResources([]minderv1.ResourceMeta{})
	assert.Empty(t, summary.RuleTypes)
	assert.Empty(t, summary.Profiles)
}

func TestDescribePolicy_Empty(t *testing.T) {
	t.Parallel()

	summary := PolicySummary{}
	desc, err := describePolicy("https://example.com/repo", summary)
	require.NoError(t, err)

	assert.Contains(t, desc, "Source: https://example.com/repo")
	assert.NotContains(t, desc, "Profiles:")
	assert.NotContains(t, desc, "Rule Types:")
	assert.NotContains(t, desc, "Data Sources:")
}

func TestFetchPolicyResources_InvalidURL(t *testing.T) {
	t.Parallel()

	_, _, err := fetchPolicyResources(context.Background(), nil, "invalid-url-without-scheme")
	assert.Error(t, err)
}

func TestFetchPolicyResources_NoProfiles(t *testing.T) {
	t.Parallel()

	dsPath := filepath.Join(t.TempDir(), "datasource.yaml")
	dsYAML := `version: v1
type: data-source
name: test-data
rest:
  def:
    lookup:
      endpoint: https://example.com/{id}.json
      input_schema:
        properties:
          id:
            type: string
        required:
          - id
      parse: json
`
	require.NoError(t, os.WriteFile(dsPath, []byte(dsYAML), 0o600))

	_, _, err := fetchPolicyResources(context.Background(), nil, dsPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no profiles found")
}

func TestFetchPolicyResources_HTTPURL(t *testing.T) {
	t.Parallel()

	// A raw policy file is self-contained: the profile and the rule types it
	// references are separate YAML documents in the same file.
	const policyYAML = `---
version: v1
type: rule-type
name: sample-rule
def:
  in_entity: repository
  rule_schema: {}
  ingest:
    type: builtin
  eval:
    type: vulncheck
---
version: v1
type: profile
name: remote-profile
repository:
  - type: sample-rule
    def: {}
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(policyYAML))
	}))
	defer server.Close()

	resources, summary, err := fetchPolicyResources(
		context.Background(),
		nil,
		server.URL+"/security-baseline.YAML?raw=1",
	)
	require.NoError(t, err)
	require.Len(t, resources, 2)

	profile, ok := resources[1].(*minderv1.Profile)
	require.True(t, ok)
	assert.Equal(t, "remote-profile", profile.GetName())

	require.Len(t, summary.Profiles, 1)
	assert.Equal(t, "remote-profile", summary.Profiles[0].Name)
}

func TestFetchPolicyResources_MissingRuleTypes(t *testing.T) {
	t.Parallel()

	// A profile on its own cannot be applied to a fresh project.
	const profileYAML = `type: profile
version: v1
name: remote-profile
repository:
  - type: sample-rule
    def: {}
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(profileYAML))
	}))
	defer server.Close()

	_, _, err := fetchPolicyResources(
		context.Background(),
		nil,
		server.URL+"/security-baseline.yaml",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing from the source: sample-rule")
}
