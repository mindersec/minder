// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestGetCommand(t *testing.T) {
	testID := "00000000-0000-0000-0000-000000000001"
	testName := "test-profile"

	tests := []cli.CmdTestCase{
		{
			Name: "get by name table success",
			Args: []string{"profile", "get", "-n", testName},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockProfileServiceClient(ctrl)
				mockProf := &minderv1.Profile{}
				cli.LoadFixture(t, "mock_profile_get.json", mockProf)

				client.EXPECT().
					GetProfileByName(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetProfileByNameResponse{Profile: mockProf}, nil)

				return cli.WithRPCClient[minderv1.ProfileServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_by_name_table.txt",
		},
		{
			Name: "get by id json success",
			Args: []string{"profile", "get", "--id", testID, "-o", "json"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockProfileServiceClient(ctrl)
				mockProf := &minderv1.Profile{}
				cli.LoadFixture(t, "mock_profile_get.json", mockProf)

				client.EXPECT().
					GetProfileById(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetProfileByIdResponse{Profile: mockProf}, nil)

				return cli.WithRPCClient[minderv1.ProfileServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_by_id.json",
		},
		{
			Name:          "failure missing id and name",
			Args:          []string{"profile", "get"},
			ExpectedError: "id or name required",
		},
		{
			Name:          "failure invalid format",
			Args:          []string{"profile", "get", "-n", testName, "-o", "invalid"},
			ExpectedError: "invalid argument",
		},
		{
			Name: "failure profile not found",
			Args: []string{"profile", "get", "-n", "non-existent"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockProfileServiceClient(ctrl)

				client.EXPECT().
					GetProfileByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.NotFound, "profile not found"))

				return cli.WithRPCClient[minderv1.ProfileServiceClient](context.Background(), client)
			},
			ExpectedError: "profile not found",
		},
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"profile", "get", "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder profile get"`,
		},
	}

	cli.RunCmdTests(t, tests, ProfileCmd)
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestGetCommandYAMLRoundTrip(t *testing.T) {
	const zeroUUID = "00000000-0000-0000-0000-000000000000"
	const testName = "roundtrip-profile"

	viper.Reset()
	rootCmd := ProfileCmd.Root()
	cli.ResetEntireTree(rootCmd)

	ctrl := gomock.NewController(t)
	client := mockv1.NewMockProfileServiceClient(ctrl)

	// DB-fetched profiles omit Type and Version; get -o yaml must still emit an applyable resource.
	serverProfile := &minderv1.Profile{
		Id:          proto.String("11111111-1111-1111-1111-111111111111"),
		Name:        testName,
		DisplayName: "Roundtrip Profile",
		Context:     &minderv1.Context{Project: proto.String(zeroUUID), Provider: proto.String("github")},
		Alert:       proto.String("off"),
		Remediate:   proto.String("off"),
		Repository:  []*minderv1.Profile_Rule{{Type: "repo_rule"}},
		PullRequest: []*minderv1.Profile_Rule{{Type: "pr_rule"}},
	}

	client.EXPECT().
		GetProfileByName(gomock.Any(), gomock.Any()).
		Return(&minderv1.GetProfileByNameResponse{Profile: serverProfile}, nil)

	ctx := cli.WithRPCClient[minderv1.ProfileServiceClient](context.Background(), client)
	stdoutBuf := new(bytes.Buffer)
	stderrBuf := new(bytes.Buffer)
	rootCmd.SetOut(stdoutBuf)
	rootCmd.SetErr(stderrBuf)
	rootCmd.SetContext(ctx)
	rootCmd.SetArgs([]string{"profile", "get", "-n", testName, "-o", "yaml"})
	_ = viper.BindPFlags(ProfileCmd.Flags())
	viper.Set("project", zeroUUID)

	_, err := ProfileCmd.ExecuteContextC(ctx)
	require.NoError(t, err)

	yamlOut := stdoutBuf.String()
	assert.Contains(t, yamlOut, "type: profile")
	assert.Contains(t, yamlOut, "version: v1")
	assert.Contains(t, yamlOut, "display_name: Roundtrip Profile")
	assert.Contains(t, yamlOut, "pull_request:")

	editedYAML := strings.Replace(yamlOut, `alert: "off"`, `alert: "on"`, 1)
	require.NotEqual(t, yamlOut, editedYAML)
	reapplied, err := parseProfile(strings.NewReader(editedYAML), zeroUUID)
	require.NoError(t, err)
	assert.Equal(t, "Roundtrip Profile", reapplied.GetDisplayName())
	assert.Equal(t, "on", reapplied.GetAlert())
	require.Len(t, reapplied.GetRepository(), 1)
	assert.Equal(t, "repo_rule", reapplied.GetRepository()[0].GetType())
	require.Len(t, reapplied.GetPullRequest(), 1)
	assert.Equal(t, "pr_rule", reapplied.GetPullRequest()[0].GetType())
}
