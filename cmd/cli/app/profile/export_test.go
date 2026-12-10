// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestExportCommand(t *testing.T) {
	testID := "00000000-0000-0000-0000-000000000001"
	testName := "mock-profile"
	exportTmpFile := "test-export-output.yaml"

	tests := []cli.CmdTestCase{
		{
			Name: "export by name success with resources",
			Args: []string{"profile", "export", "-n", testName, "--output", "-"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profClient, rtClient, dsClient := setupAllMocks(t, ctrl)

				mockProf := &minderv1.Profile{}
				cli.LoadFixture(t, "mock_profile_export.json", mockProf)
				profClient.EXPECT().
					GetProfileByName(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetProfileByNameResponse{Profile: mockProf}, nil)

				mockRT := &minderv1.RuleType{}
				cli.LoadFixture(t, "mock_ruletype_export.json", mockRT)
				rtClient.EXPECT().
					GetRuleTypeByName(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetRuleTypeByNameResponse{RuleType: mockRT}, nil)

				mockDS := &minderv1.DataSource{}
				cli.LoadFixture(t, "mock_datasource_export.json", mockDS)
				dsClient.EXPECT().
					GetDataSourceByName(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetDataSourceByNameResponse{DataSource: mockDS}, nil)

				return setupExportContext(profClient, rtClient, dsClient)
			},
			GoldenFileName: "export_by_name.yaml",
		},
		{
			Name: "export by id success",
			Args: []string{"profile", "export", "--id", testID},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profClient, rtClient, dsClient := setupAllMocks(t, ctrl)

				mockProf := &minderv1.Profile{}
				cli.LoadFixture(t, "mock_profile_export.json", mockProf)
				profClient.EXPECT().
					GetProfileById(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetProfileByIdResponse{Profile: mockProf}, nil)

				mockRT := &minderv1.RuleType{}
				cli.LoadFixture(t, "mock_ruletype_export.json", mockRT)
				rtClient.EXPECT().GetRuleTypeByName(gomock.Any(), gomock.Any()).Return(&minderv1.GetRuleTypeByNameResponse{RuleType: mockRT}, nil)

				mockDS := &minderv1.DataSource{}
				cli.LoadFixture(t, "mock_datasource_export.json", mockDS)
				dsClient.EXPECT().GetDataSourceByName(gomock.Any(), gomock.Any()).Return(&minderv1.GetDataSourceByNameResponse{DataSource: mockDS}, nil)

				return setupExportContext(profClient, rtClient, dsClient)
			},
			GoldenFileName: "export_by_id.yaml",
		},
		{
			Name: "export to file success",
			Args: []string{"profile", "export", "-n", testName, "-o", exportTmpFile},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profClient, rtClient, dsClient := setupAllMocks(t, ctrl)

				mockProf := &minderv1.Profile{}
				profClient.EXPECT().GetProfileByName(gomock.Any(), gomock.Any()).Return(&minderv1.GetProfileByNameResponse{Profile: mockProf}, nil)

				return setupExportContext(profClient, rtClient, dsClient)
			},
			GoldenFileName: "export_to_file.txt",
		},
		{
			Name:          "failure no id or name provided",
			Args:          []string{"profile", "export"},
			ExpectedError: "id or name required",
		},
		{
			Name: "failure profile not found",
			Args: []string{"profile", "export", "-n", "missing-profile"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profClient, rtClient, dsClient := setupAllMocks(t, ctrl)

				profClient.EXPECT().
					GetProfileByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.NotFound, "profile not found"))

				return setupExportContext(profClient, rtClient, dsClient)
			},
			ExpectedError: "profile not found",
		},
		{
			Name: "failure rule type fetch error",
			Args: []string{"profile", "export", "-n", testName},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profClient, rtClient, dsClient := setupAllMocks(t, ctrl)

				mockProf := &minderv1.Profile{}
				cli.LoadFixture(t, "mock_profile_export.json", mockProf)
				profClient.EXPECT().GetProfileByName(gomock.Any(), gomock.Any()).Return(&minderv1.GetProfileByNameResponse{Profile: mockProf}, nil)

				rtClient.EXPECT().
					GetRuleTypeByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.Internal, "database error"))

				return setupExportContext(profClient, rtClient, dsClient)
			},
			ExpectedError:     "database error",
			ExpectEmptyStdout: true,
		},
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"profile", "export", "-n", testName, "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder profile export"`,
		},
	}

	cli.RunCmdTests(t, tests, ProfileCmd)
	_ = os.Remove(exportTmpFile)
}

// TestExportFile reads back the destination after the command runs. RunCmdTests
// only checks stdout, stderr, and returned errors.
//
//nolint:paralleltest // The shared CLI test harness uses global Viper and Cobra state.
func TestExportFile(t *testing.T) {
	const previousExport = "# previous export\n"
	const directoryName = "directory-output"
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, directoryName), 0700))

	tests := []struct {
		name          string
		filename      string
		failedLookup  string
		outputIsDir   bool
		expectedError string
	}{
		{
			name:          "profile lookup failure",
			filename:      "profile-error.yaml",
			failedLookup:  "profile",
			expectedError: "profile not found",
		},
		{
			name:          "rule type lookup failure",
			filename:      "rule-type-error.yaml",
			failedLookup:  "rule type",
			expectedError: "rule type unavailable",
		},
		{
			name:          "data source lookup failure",
			filename:      "data-source-error.yaml",
			failedLookup:  "data source",
			expectedError: "data source unavailable",
		},
		{name: "successful overwrite", filename: "export.yaml"},
		{name: "destination is a directory", filename: directoryName, outputIsDir: true, expectedError: directoryName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputPath := filepath.Join(dir, tt.filename)
			if !tt.outputIsDir {
				require.NoError(t, os.WriteFile(outputPath, []byte(previousExport), 0600))
			}

			cli.RunCmdTests(t, []cli.CmdTestCase{{
				Name: "profile export",
				Args: []string{"profile", "export", "--name", "mock-profile", "--output", outputPath},
				MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
					t.Helper()
					return setupFileExportContext(t, ctrl, tt.failedLookup)
				},
				ExpectedError:     tt.expectedError,
				ExpectEmptyStdout: true,
			}}, ProfileCmd)

			if tt.outputIsDir {
				require.DirExists(t, outputPath)
				return
			}
			actual, err := os.ReadFile(outputPath)
			require.NoError(t, err)
			if tt.expectedError != "" {
				require.Equal(t, previousExport, string(actual), "failed export changed the previous file")
				return
			}
			expected, err := os.ReadFile(filepath.Join("testdata", "export_by_name.yaml.golden"))
			require.NoError(t, err)
			require.Equal(t, expected, actual)
		})
	}
}

func setupFileExportContext(t *testing.T, ctrl *gomock.Controller, failedLookup string) context.Context {
	t.Helper()
	profClient, rtClient, dsClient := setupAllMocks(t, ctrl)
	ctx := setupExportContext(profClient, rtClient, dsClient)

	profileLookup := profClient.EXPECT().GetProfileByName(gomock.Any(), gomock.Any())
	if failedLookup == "profile" {
		profileLookup.Return(nil, status.Error(codes.NotFound, "profile not found"))
		return ctx
	}
	prof := &minderv1.Profile{}
	cli.LoadFixture(t, "mock_profile_export.json", prof)
	profileLookup.Return(&minderv1.GetProfileByNameResponse{Profile: prof}, nil)

	ruleTypeLookup := rtClient.EXPECT().GetRuleTypeByName(gomock.Any(), gomock.Any())
	if failedLookup == "rule type" {
		ruleTypeLookup.Return(nil, status.Error(codes.Unavailable, "rule type unavailable"))
		return ctx
	}
	ruleType := &minderv1.RuleType{}
	cli.LoadFixture(t, "mock_ruletype_export.json", ruleType)
	ruleTypeLookup.Return(&minderv1.GetRuleTypeByNameResponse{RuleType: ruleType}, nil)

	dataSourceLookup := dsClient.EXPECT().GetDataSourceByName(gomock.Any(), gomock.Any())
	if failedLookup == "data source" {
		dataSourceLookup.Return(nil, status.Error(codes.Unavailable, "data source unavailable"))
		return ctx
	}
	dataSource := &minderv1.DataSource{}
	cli.LoadFixture(t, "mock_datasource_export.json", dataSource)
	dataSourceLookup.Return(&minderv1.GetDataSourceByNameResponse{DataSource: dataSource}, nil)
	return ctx
}

func setupAllMocks(t *testing.T, ctrl *gomock.Controller) (*mockv1.MockProfileServiceClient, *mockv1.MockRuleTypeServiceClient, *mockv1.MockDataSourceServiceClient) {
	t.Helper()
	return mockv1.NewMockProfileServiceClient(ctrl),
		mockv1.NewMockRuleTypeServiceClient(ctrl),
		mockv1.NewMockDataSourceServiceClient(ctrl)
}

func setupExportContext(p *mockv1.MockProfileServiceClient, r *mockv1.MockRuleTypeServiceClient, d *mockv1.MockDataSourceServiceClient) context.Context {
	ctx := context.Background()
	ctx = cli.WithRPCClient[minderv1.ProfileServiceClient](ctx, p)
	ctx = cli.WithRPCClient[minderv1.RuleTypeServiceClient](ctx, r)
	ctx = cli.WithRPCClient[minderv1.DataSourceServiceClient](ctx, d)
	return ctx
}
