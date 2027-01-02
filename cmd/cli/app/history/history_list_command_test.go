// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest
func TestListCommand(t *testing.T) {
	tests := []cli.CmdTestCase{
		{
			Name: "table output with data",
			Args: []string{"history", "list", "-o", app.Table},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.ListEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_response.json", mockResponse)
				client.EXPECT().
					ListEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(mockResponse, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "list_populated.table",
		},
		{
			Name: "table output empty",
			Args: []string{"history", "list", "-o", app.Table},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				client.EXPECT().
					ListEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(&minderv1.ListEvaluationHistoryResponse{
						Data: []*minderv1.EvaluationHistory{},
					}, nil)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "list_empty.table",
		},
		{
			Name: "grpc error handling",
			Args: []string{"history", "list", "-o", app.Table},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				client.EXPECT().
					ListEvaluationHistory(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.DeadlineExceeded, "request timed out"))
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "request timed out",
		},
		{
			Name:          "invalid output format",
			Args:          []string{"history", "list", "-o", "csv"},
			ExpectedError: "invalid argument",
		},
		{
			Name: "invalid from time is rejected before the RPC",
			Args: []string{"history", "list", "--from", "not-a-time"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "invalid --from time",
		},
		{
			Name: "from time without a year is rejected before the RPC",
			Args: []string{"history", "list", "--from", "10:00AM"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "include a full date",
		},
		{
			Name: "to time without a year is rejected before the RPC",
			Args: []string{"history", "list", "--to", "Dec 17 10:00:00"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "include a full date",
		},
		{
			Name: "invalid to time is rejected before the RPC",
			Args: []string{"history", "list", "--to", "not-a-time"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			ExpectedError: "invalid --to time",
		},
		{
			Name: "valid from and to times reach the RPC",
			Args: []string{"history", "list", "--from", "2026-12-17T10:00:00Z", "--to", "2026-12-18T10:00:00Z"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				client.EXPECT().ListEvaluationHistory(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						_ context.Context, req *minderv1.ListEvaluationHistoryRequest, _ ...grpc.CallOption,
					) (*minderv1.ListEvaluationHistoryResponse, error) {
						require.False(t, req.GetIncludeOutputs())
						require.Equal(t, time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC), req.GetFrom().AsTime())
						require.Equal(t, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), req.GetTo().AsTime())
						return &minderv1.ListEvaluationHistoryResponse{}, nil
					})
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
		},
		{
			Name: "json output with include-outputs",
			Args: []string{"history", "list", "-o", app.JSON, "--include-outputs"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.ListEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_response.json", mockResponse)
				outVal, err := structpb.NewValue(map[string]any{"enabled": true})
				require.NoError(t, err)
				mockResponse.Data[0].Status.Output = outVal
				client.EXPECT().ListEvaluationHistory(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						_ context.Context, req *minderv1.ListEvaluationHistoryRequest, _ ...grpc.CallOption,
					) (*minderv1.ListEvaluationHistoryResponse, error) {
						require.True(t, req.GetIncludeOutputs())
						return mockResponse, nil
					})
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "list_include_outputs.json",
		},
		{
			Name: "yaml output with include-outputs",
			Args: []string{"history", "list", "-o", app.YAML, "--include-outputs"},
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				client := mockv1.NewMockEvalResultsServiceClient(ctrl)
				mockResponse := &minderv1.ListEvaluationHistoryResponse{}
				cli.LoadFixture(t, "mock_history_response.json", mockResponse)
				outVal, err := structpb.NewValue(map[string]any{"enabled": true})
				require.NoError(t, err)
				mockResponse.Data[0].Status.Output = outVal
				client.EXPECT().ListEvaluationHistory(gomock.Any(), gomock.Any()).
					DoAndReturn(func(
						_ context.Context, req *minderv1.ListEvaluationHistoryRequest, _ ...grpc.CallOption,
					) (*minderv1.ListEvaluationHistoryResponse, error) {
						require.True(t, req.GetIncludeOutputs())
						return mockResponse, nil
					})
				return cli.WithRPCClient[minderv1.EvalResultsServiceClient](context.Background(), client)
			},
			GoldenFileName: "list_include_outputs.yaml",
		},
		{
			Name:          "rejects unexpected positional arguments",
			Args:          []string{"history", "list", "unexpected-arg"},
			ExpectedError: `unknown command "unexpected-arg" for "minder history list"`,
		},
	}

	cli.RunCmdTests(t, tests, historyCmd)
}
