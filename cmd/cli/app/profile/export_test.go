// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	dir := t.TempDir()
	exportTmpFile := filepath.Join(dir, "new-export.yaml")
	profileFailureFile := filepath.Join(dir, "profile-error.yaml")
	ruleTypeFailureFile := filepath.Join(dir, "rule-type-error.yaml")
	dataSourceFailureFile := filepath.Join(dir, "data-source-error.yaml")
	overwriteFile := filepath.Join(dir, "overwrite.yaml")
	const directoryName = "directory-output"
	directoryPath := filepath.Join(dir, directoryName)

	previousExport := []byte("# previous export\n")
	for _, path := range []string{profileFailureFile, ruleTypeFailureFile, dataSourceFailureFile, overwriteFile} {
		require.NoError(t, os.WriteFile(path, previousExport, 0600))
	}
	require.NoError(t, os.Mkdir(directoryPath, 0700))

	checkPreviousExport := func(path string) func(*testing.T) {
		return func(t *testing.T) {
			t.Helper()
			actual, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, previousExport, actual)
		}
	}

	tests := []cli.CmdTestCase{
		{
			Name:           "export by name success with resources",
			Args:           []string{"profile", "export", "-n", testName, "--output", "-"},
			MockSetup:      setupExportByName,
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
			PostCheck: func(t *testing.T) {
				t.Helper()
				require.FileExists(t, exportTmpFile)
			},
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
		{
			Name: "profile lookup failure preserves existing file",
			Args: []string{"profile", "export", "-n", "missing-profile", "--output", profileFailureFile},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profile, ruleType, dataSource := setupAllMocks(t, ctrl)
				profile.EXPECT().GetProfileByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.NotFound, "profile not found"))
				return setupExportContext(profile, ruleType, dataSource)
			},
			ExpectedError:     "profile not found",
			ExpectEmptyStdout: true,
			PostCheck:         checkPreviousExport(profileFailureFile),
		},
		{
			Name: "rule type lookup failure preserves existing file",
			Args: []string{"profile", "export", "-n", testName, "--output", ruleTypeFailureFile},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profile, ruleType, dataSource := setupAllMocks(t, ctrl)
				expectExportProfileByName(t, profile)
				ruleType.EXPECT().GetRuleTypeByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.Unavailable, "rule type unavailable"))
				return setupExportContext(profile, ruleType, dataSource)
			},
			ExpectedError:     "rule type unavailable",
			ExpectEmptyStdout: true,
			PostCheck:         checkPreviousExport(ruleTypeFailureFile),
		},
		{
			Name: "data source lookup failure preserves existing file",
			Args: []string{"profile", "export", "-n", testName, "--output", dataSourceFailureFile},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				profile, ruleType, dataSource := setupAllMocks(t, ctrl)
				expectExportProfileByName(t, profile)
				expectExportRuleType(t, ruleType)
				dataSource.EXPECT().GetDataSourceByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.Unavailable, "data source unavailable"))
				return setupExportContext(profile, ruleType, dataSource)
			},
			ExpectedError:     "data source unavailable",
			ExpectEmptyStdout: true,
			PostCheck:         checkPreviousExport(dataSourceFailureFile),
		},
		{
			Name:              "successful overwrite",
			Args:              []string{"profile", "export", "-n", testName, "--output", overwriteFile},
			MockSetup:         setupExportByName,
			ExpectEmptyStdout: true,
			PostCheck: func(t *testing.T) {
				t.Helper()
				expected, err := os.ReadFile(filepath.Join("testdata", "export_by_name.yaml.golden"))
				require.NoError(t, err)
				actual, err := os.ReadFile(overwriteFile)
				require.NoError(t, err)
				require.Equal(t, expected, actual)
			},
		},
		{
			Name:              "destination is a directory",
			Args:              []string{"profile", "export", "-n", testName, "--output", directoryPath},
			MockSetup:         setupExportByName,
			ExpectedError:     directoryName,
			ExpectEmptyStdout: true,
			PostCheck: func(t *testing.T) {
				t.Helper()
				require.DirExists(t, directoryPath)
			},
		},
	}
	cli.RunCmdTests(t, tests, ProfileCmd)
}

//nolint:paralleltest // The CLI uses global Viper and command state.
func TestExportIgnoresGlobalOutputSetting(t *testing.T) {
	outputFile := filepath.Join(t.TempDir(), "configured-output")
	t.Setenv("MINDER_OUTPUT", outputFile)

	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name:           "exports to stdout without an explicit output file",
		Args:           []string{"profile", "export", "-n", "mock-profile"},
		MockSetup:      setupExportByName,
		GoldenFileName: "export_by_name.yaml",
		PostCheck: func(t *testing.T) {
			t.Helper()
			require.NoFileExists(t, outputFile)
		},
	}}, ProfileCmd)
}

func setupExportByName(t *testing.T, ctrl *gomock.Controller) context.Context {
	t.Helper()
	profile, ruleType, dataSource := setupAllMocks(t, ctrl)
	expectExportProfileByName(t, profile)
	expectExportRuleType(t, ruleType)

	mockDataSource := &minderv1.DataSource{}
	cli.LoadFixture(t, "mock_datasource_export.json", mockDataSource)
	dataSource.EXPECT().GetDataSourceByName(gomock.Any(), gomock.Any()).
		Return(&minderv1.GetDataSourceByNameResponse{DataSource: mockDataSource}, nil)

	return setupExportContext(profile, ruleType, dataSource)
}

func expectExportProfileByName(t *testing.T, client *mockv1.MockProfileServiceClient) {
	t.Helper()
	profile := &minderv1.Profile{}
	cli.LoadFixture(t, "mock_profile_export.json", profile)
	client.EXPECT().GetProfileByName(gomock.Any(), gomock.Any()).
		Return(&minderv1.GetProfileByNameResponse{Profile: profile}, nil)
}

func expectExportRuleType(t *testing.T, client *mockv1.MockRuleTypeServiceClient) {
	t.Helper()
	ruleType := &minderv1.RuleType{}
	cli.LoadFixture(t, "mock_ruletype_export.json", ruleType)
	client.EXPECT().GetRuleTypeByName(gomock.Any(), gomock.Any()).
		Return(&minderv1.GetRuleTypeByNameResponse{RuleType: ruleType}, nil)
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

type fakeExportWriteCloser struct {
	buf      bytes.Buffer
	writeErr error
	closeErr error
	closed   bool
}

func (f *fakeExportWriteCloser) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.buf.Write(p)
}

func (f *fakeExportWriteCloser) Close() error {
	f.closed = true
	return f.closeErr
}

func TestWriteAndCloseExport(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("disk full")
	closeErr := errors.New("close failed")

	tests := []struct {
		name        string
		writeErr    error
		closeErr    error
		wantErr     error
		wantContent string
	}{
		{
			name:        "writes contents and closes writer",
			wantContent: "name: mock-profile\n",
		},
		{
			name:     "returns copy error and closes writer",
			writeErr: writeErr,
			wantErr:  writeErr,
		},
		{
			name:     "returns close error after copy succeeds",
			closeErr: closeErr,
			wantErr:  closeErr,
		},
		{
			name:     "returns copy error when both copy and close fail",
			writeErr: writeErr,
			closeErr: closeErr,
			wantErr:  writeErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dst := &fakeExportWriteCloser{
				writeErr: tc.writeErr,
				closeErr: tc.closeErr,
			}
			err := writeAndCloseExport(dst, strings.NewReader("name: mock-profile\n"))
			require.True(t, dst.closed)

			if tc.wantErr == nil {
				require.NoError(t, err)
				require.Equal(t, tc.wantContent, dst.buf.String())
				return
			}

			var wrapped *cli.ErrWrappedCLIError
			require.ErrorAs(t, err, &wrapped)
			require.Equal(t, "Error writing output", wrapped.Message)
			require.ErrorIs(t, wrapped.Err, tc.wantErr)
		})
	}
}
