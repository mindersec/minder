// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestGetCommand(t *testing.T) {
	const evalID = "00000000-0000-0000-0000-000000000001"

	tests := []cli.CmdTestCase{
		{
			Name: "table output with eval output",
			Args: []string{"history", "get", "-i", evalID},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.GetEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_get_response.json", mockResponse)
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						_ context.Context, req *minderv1.GetEvaluationHistoryRequest, _ ...grpc.CallOption,
					) (*minderv1.GetEvaluationHistoryResponse, error) {
						require.Equal(t, evalID, req.GetId())
						require.True(t, req.GetIncludeOutputs())
						return mockResponse, nil
					})
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_populated.table",
		},
		{
			Name: "table output without emoji",
			Args: []string{"history", "get", "--id", evalID, "--emoji=false"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.GetEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_get_response.json", mockResponse)
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(mockResponse, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_populated_no_emoji.table",
		},
		{
			Name: "table output without eval output omits output section",
			Args: []string{"history", "get", "--id", evalID},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.GetEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_get_response.json", mockResponse)
				withoutOutput := proto.Clone(mockResponse).(*minderv1.GetEvaluationHistoryResponse)
				withoutOutput.Evaluation.Status.Output = nil
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(withoutOutput, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_without_output.table",
		},
		{
			Name: "json output",
			Args: []string{"history", "get", "--id", evalID, "-o", app.JSON},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.GetEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_get_response.json", mockResponse)
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(mockResponse, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_populated.json",
		},
		{
			Name: "yaml output",
			Args: []string{"history", "get", "--id", evalID, "-o", app.YAML},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.GetEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_get_response.json", mockResponse)
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(mockResponse, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "get_populated.yaml",
		},
		{
			Name:          "missing required id flag",
			Args:          []string{"history", "get"},
			ExpectedError: `required flag(s) "id" not set`,
		},
		{
			Name:          "invalid output format",
			Args:          []string{"history", "get", "--id", evalID, "-o", "csv"},
			ExpectedError: "invalid argument",
		},
		{
			Name:          "rejects positional arguments",
			Args:          []string{"history", "get", "--id", evalID, "extra-arg"},
			ExpectedError: `unknown command "extra-arg" for "minder history get"`,
		},
		{
			Name: "grpc error handling",
			Args: []string{"history", "get", "--id", evalID},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.NotFound, "evaluation not found"))
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "evaluation not found",
		},
		{
			Name: "nil evaluation in response returns error",
			Args: []string{"history", "get", "--id", evalID},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				client.EXPECT().
					GetEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(&minderv1.GetEvaluationHistoryResponse{}, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "evaluation not found",
		},
	}

	cli.RunCmdTests(t, tests, historyCmd)
}

func TestHasEvalOutput(t *testing.T) {
	t.Parallel()

	strVal := structpb.NewStringValue("ok")
	nullVal := structpb.NewNullValue()

	require.False(t, hasEvalOutput(nil))
	require.False(t, hasEvalOutput(&structpb.Value{}))
	require.False(t, hasEvalOutput(nullVal))
	require.True(t, hasEvalOutput(strVal))
}

func TestFormatSeverity(t *testing.T) {
	t.Parallel()

	require.Empty(t, formatSeverity(nil))
	require.Empty(t, formatSeverity(&minderv1.Severity{Value: minderv1.Severity_VALUE_UNSPECIFIED}))
	require.Equal(t, "high", formatSeverity(&minderv1.Severity{Value: minderv1.Severity_VALUE_HIGH}))
	require.Equal(t, "critical", formatSeverity(&minderv1.Severity{Value: minderv1.Severity_VALUE_CRITICAL}))
}

func TestPrintHistoryDetailTablePreservesHTMLChars(t *testing.T) {
	t.Parallel()

	outVal, err := structpb.NewValue(map[string]any{
		"range": ">=1.2 <2 & <=3",
	})
	require.NoError(t, err)

	eval := &minderv1.EvaluationHistory{
		Id:     "00000000-0000-0000-0000-000000000001",
		Status: &minderv1.EvaluationHistoryStatus{Status: "success", Output: outVal},
	}

	var buf bytes.Buffer
	require.NoError(t, printHistoryDetailTable(&buf, eval, false))
	rendered := buf.String()
	require.Contains(t, rendered, `>=1.2 <2 & <=3`)
	require.NotContains(t, rendered, `\u003c`)
	require.NotContains(t, rendered, `\u003e`)
	require.NotContains(t, rendered, `\u0026`)
}
