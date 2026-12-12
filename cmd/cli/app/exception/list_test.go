// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"context"
	"testing"
	"time"

	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state and terminal width
func TestListCommand(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	expiresAt := timestamppb.New(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC))
	setupSuccess := func(t *testing.T, ctrl *gomock.Controller) context.Context {
		t.Helper()

		client := mockv1.NewMockExceptionServiceClient(ctrl)
		response := &minderv1.ListExceptionsResponse{
			Exceptions: []*minderv1.Exception{
				{
					Id: "exception-123",
					Entity: &minderv1.EntityInstance{
						Id:   "entity-123",
						Name: "example/repository",
					},
					ExpiresAt:   expiresAt,
					ProfileName: "security",
					RuleName:    "dependency-vulnerability",
					Reason:      "Remediation planned for the next release",
				},
			},
		}

		client.EXPECT().
			ListExceptions(gomock.Any(), gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
				return req.GetContext().GetProject() == "project-123"
			})).
			Return(response, nil).
			Times(1)

		return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
	}

	setupWithoutReason := func(t *testing.T, ctrl *gomock.Controller) context.Context {
		t.Helper()

		client := mockv1.NewMockExceptionServiceClient(ctrl)
		response := &minderv1.ListExceptionsResponse{
			Exceptions: []*minderv1.Exception{
				{
					Id: "exception-123",
					Entity: &minderv1.EntityInstance{
						Id:   "entity-123",
						Name: "example/repository",
					},
					ExpiresAt:   expiresAt,
					ProfileName: "security",
					RuleName:    "dependency-vulnerability",
					Reason:      "",
				},
			},
		}

		client.EXPECT().
			ListExceptions(
				gomock.Any(),
				gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
					return req.GetContext().GetProject() == "project-123"
				}),
			).
			Return(response, nil).
			Times(1)

		return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
	}

	tests := []cli.CmdTestCase{
		{
			Name:               "table output with data",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table},
			SkipDefaultProject: true,
			MockSetup:          setupSuccess,
			GoldenFileName:     "list_populated.table",
		},
		{
			Name:               "table output without a reason",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table},
			SkipDefaultProject: true,
			MockSetup:          setupWithoutReason,
			GoldenFileName:     "list_without_reason.table",
		},
		{
			Name:               "table output empty",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					ListExceptions(
						gomock.Any(),
						gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
							return req.GetContext().GetProject() == "project-123"
						}),
					).
					Return(&minderv1.ListExceptionsResponse{}, nil).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			GoldenFileName: "list_empty.table",
		},
		{
			Name:               "json output",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.JSON},
			SkipDefaultProject: true,
			MockSetup:          setupSuccess,
			GoldenFileName:     "list_populated.json",
		},
		{
			Name:               "yaml output",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.YAML},
			SkipDefaultProject: true,
			MockSetup:          setupSuccess,
			GoldenFileName:     "list_populated.yaml",
		},
		{
			Name:               "grpc error handling",
			Args:               []string{"exception", "list", "-j", "project-123"},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					ListExceptions(
						gomock.Any(),
						gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
							return req.GetContext().GetProject() == "project-123"
						}),
					).
					Return(nil, status.Error(codes.Internal, "server error")).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			ExpectedError: "server error",
		},
		{
			Name:               "invalid output format",
			Args:               []string{"exception", "list", "-o", "invalid_format"},
			SkipDefaultProject: true,
			ExpectedError:      "invalid argument",
		},
		{
			Name:               "rejects unexpected positional arguments",
			Args:               []string{"exception", "list", "unexpected-arg"},
			SkipDefaultProject: true,
			ExpectedError:      `unknown command "unexpected-arg" for "minder exception list"`,
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}
