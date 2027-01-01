// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletype

import (
	"context"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestGetCommand(t *testing.T) {
	const (
		ruleID   = "00000000-0000-0000-0000-000000000001"
		ruleName = "secret_push_protection"
	)

	tests := []cli.CmdTestCase{
		{
			Name: "get by id - table output",
			Args: []string{"ruletype", "get", "--id", ruleID, "-o", app.Table},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)
				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				client.EXPECT().
					GetRuleTypeById(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetRuleTypeByIdResponse{RuleType: mockResp.RuleTypes[0]}, nil)
				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_by_id.table",
		},
		{
			Name: "get by name - yaml output",
			Args: []string{"ruletype", "get", "--name", ruleName, "-o", app.YAML},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockRuleTypeServiceClient(ctrl)
				mockResp := &minderv1.ListRuleTypesResponse{}
				cli.LoadFixture(t, "mock_ruletypes_response.json", mockResp)

				client.EXPECT().
					GetRuleTypeByName(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetRuleTypeByNameResponse{RuleType: mockResp.RuleTypes[0]}, nil)
				return cli.WithRPCClient[minderv1.RuleTypeServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_by_name.yaml",
		},
		{
			Name:          "missing both id and name",
			Args:          []string{"ruletype", "get", "-o", app.Table},
			ExpectedError: "at least one of the flags in the group [id name] is required",
		},
		{
			Name:          "giving both id and name",
			Args:          []string{"ruletype", "get", "-n", ruleName, "-i", ruleID, app.Table},
			ExpectedError: `unknown command "table" for "minder ruletype get"`,
		},
		{
			Name:          "giving both id and name with flag",
			Args:          []string{"ruletype", "get", "-n", ruleName, "-i", ruleID, "-o", app.Table},
			ExpectedError: "please provide either the --id or --name flag, but not both",
		},
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"ruletype", "get", "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder ruletype get"`,
		},
	}

	cli.RunCmdTests(t, tests, ruleTypeCmd)
}

//nolint:paralleltest // Viper and command state are shared
func TestGetCommandRejectsConfiguredOutput(t *testing.T) {
	t.Setenv("MINDER_OUTPUT", "csv")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "invalid configured output",
		Args: []string{"ruletype", "get", "--name", "test-rule"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.RuleTypeServiceClient](
				context.Background(), mockv1.NewMockRuleTypeServiceClient(ctrl))
		},
		ExpectedError: "invalid argument",
	}}, ruleTypeCmd)
}
