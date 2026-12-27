// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletype

import (
	"context"
	"testing"

	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestDeleteCommand(t *testing.T) {
	const (
		ruleID1 = "00000000-0000-0000-0000-000000000001"
		ruleID2 = "00000000-0000-0000-0000-000000000002"
	)

	tests := []cli.CmdTestCase{
		{
			Name: "delete single rule type by id",
			Args: []string{"ruletype", "delete", "--id", ruleID1},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)
				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				// command calls GetRuleTypeById to verify it exists and get the name
				client.EXPECT().
					GetRuleTypeById(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetRuleTypeByIdResponse{
						RuleType: mockResp.RuleTypes[0], // secret_push_protection
					}, nil)

				// command then calls DeleteRuleType
				client.EXPECT().
					DeleteRuleType(gomock.Any(), gomock.Any()).
					Return(&minderv1.DeleteRuleTypeResponse{}, nil)

				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			ExpectEmptyStdout: true,
			ExpectedStderr:    "\nThe following rule type(s) were successfully deleted:\nsecret_push_protection\n",
		},
		{
			Name: "delete all rule types",
			Args: []string{"ruletype", "delete", "--all", "--yes"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)

				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				// command calls ListRuleTypes to find everything to delete
				client.EXPECT().
					ListRuleTypes(gomock.Any(), gomock.Any()).
					Return(mockResp, nil)

				// command loops through and deletes each one
				// since fixture has 3 rules, we expect 3 calls
				client.EXPECT().
					DeleteRuleType(gomock.Any(), gomock.Any()).
					Return(&minderv1.DeleteRuleTypeResponse{}, nil).
					Times(len(mockResp.RuleTypes))

				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			ExpectEmptyStdout: true,
			ExpectedStderr:    "\nThe following rule type(s) were successfully deleted:\nsecret_push_protection\nsecret_scanning\ntest_base_file_rule\n",
		},
		{
			Name: "partial failure - profile reference",
			Args: []string{"ruletype", "delete", "--id", ruleID2},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)

				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				client.EXPECT().
					GetRuleTypeById(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetRuleTypeByIdResponse{
						RuleType: mockResp.RuleTypes[1],
					}, nil)

				client.EXPECT().
					DeleteRuleType(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.FailedPrecondition, "cannot delete: used by profiles my-security-profile"))

				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			ExpectEmptyStdout: true,
			ExpectedStderr:    "\nThe following rule type(s) are referenced by existing profiles and were not deleted:\nsecret_scanning\n\nThey are referenced by profiles:\nmy-security-profile\n",
			ExpectedError:     "1 of 1 rule type(s) were not deleted",
		},
		{
			Name: "bundle rule type is not reported as referenced by profiles",
			Args: []string{"ruletype", "delete", "--id", ruleID2},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)

				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				client.EXPECT().
					GetRuleTypeById(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetRuleTypeByIdResponse{
						RuleType: mockResp.RuleTypes[1],
					}, nil)

				client.EXPECT().
					DeleteRuleType(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.InvalidArgument, "cannot delete rule type from bundle"))

				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			ExpectEmptyStdout: true,
			ExpectedStderr:    "\nThe following rule type(s) could not be deleted:\nsecret_scanning: cannot delete rule type from bundle\n",
			ExpectedError:     "1 of 1 rule type(s) were not deleted",
		},
		{
			Name: "delete all reports each kind of failure separately",
			Args: []string{"ruletype", "delete", "--all", "--yes"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)

				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				client.EXPECT().
					ListRuleTypes(gomock.Any(), gomock.Any()).
					Return(mockResp, nil)

				gomock.InOrder(
					client.EXPECT().
						DeleteRuleType(gomock.Any(), gomock.Any()).
						Return(&minderv1.DeleteRuleTypeResponse{}, nil),
					client.EXPECT().
						DeleteRuleType(gomock.Any(), gomock.Any()).
						Return(nil, status.Error(codes.FailedPrecondition, "cannot delete: rule type x is used by profiles my-security-profile")),
					client.EXPECT().
						DeleteRuleType(gomock.Any(), gomock.Any()).
						Return(nil, status.Error(codes.PermissionDenied, "user is not authorized")),
				)

				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			ExpectEmptyStdout: true,
			ExpectedStderr: "\nThe following rule type(s) were successfully deleted:\nsecret_push_protection\n" +
				"\nThe following rule type(s) are referenced by existing profiles and were not deleted:\nsecret_scanning\n" +
				"\nThey are referenced by profiles:\nmy-security-profile\n" +
				"\nThe following rule type(s) could not be deleted:\ntest_base_file_rule: user is not authorized\n",
			ExpectedError: "2 of 3 rule type(s) were not deleted",
		},
		{
			Name:          "missing required flags",
			Args:          []string{"ruletype", "delete"},
			ExpectedError: "at least one of the flags in the group [id name all] is required",
		},
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"ruletype", "delete", "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder ruletype delete"`,
		},
	}

	cli.RunCmdTests(t, tests, ruleTypeCmd)
}

//nolint:paralleltest // Viper and command state are shared
func TestDeleteCommandRejectsConfiguredIDWithNameFlag(t *testing.T) {
	t.Setenv("MINDER_ID", "00000000-0000-0000-0000-000000000001")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "configured ID and explicit name",
		Args: []string{"ruletype", "delete", "--name", "other-rule"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.RuleTypeServiceClient](
				context.Background(), mockv1.NewMockRuleTypeServiceClient(ctrl))
		},
		ExpectedError: "please provide either the --id or --name flag, but not both",
	}}, ruleTypeCmd)
}

//nolint:paralleltest // Viper and command state are shared
func TestDeleteCommandRejectsConfiguredAllWithNameFlag(t *testing.T) {
	t.Setenv("MINDER_ALL", "true")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "configured all and explicit name",
		Args: []string{"ruletype", "delete", "--name", "other-rule"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.RuleTypeServiceClient](
				context.Background(), mockv1.NewMockRuleTypeServiceClient(ctrl))
		},
		ExpectedError: "please provide --all or --id/--name, but not both",
	}}, ruleTypeCmd)
}
