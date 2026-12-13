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

const (
	createProjectID  = "00000000-0000-0000-0000-000000000123"
	createEntityID   = "entity-123"
	createProfile    = "security"
	createRule       = "dependency-vulnerability"
	createReason     = "Remediation planned for the next release"
	createExpiryText = "2027-01-16T00:00:00Z"
)

func createExpiry(t *testing.T) time.Time {
	t.Helper()

	expiresAt, err := time.Parse(time.RFC3339, createExpiryText)
	if err != nil {
		t.Fatal(err)
	}

	return expiresAt
}

func createBaseArgs() []string {
	return []string{
		"exception", "create",
		"--entity-id", createEntityID,
		"--expires-at", createExpiryText,
		"--profile", createProfile,
		"--rule", createRule,
		"-j", createProjectID,
	}
}

func createArgsWithReason() []string {
	return append(createBaseArgs(), "--reason", createReason)
}

func createResponse(expiresAt time.Time, includeReason bool) *minderv1.CreateExceptionResponse {
	exception := &minderv1.Exception{
		Id: "exception-123",
		Entity: &minderv1.EntityInstance{
			Id:   createEntityID,
			Name: "example/repository",
		},
		ExpiresAt:   timestamppb.New(expiresAt),
		ProfileName: createProfile,
		RuleName:    createRule,
	}

	if includeReason {
		exception.Reason = createReason
	}

	return &minderv1.CreateExceptionResponse{Exception: exception}
}

func createMockSetup(t *testing.T, ctrl *gomock.Controller, expectedReason *string) context.Context {
	t.Helper()

	expiresAt := createExpiry(t)
	client := mockv1.NewMockExceptionServiceClient(ctrl)

	client.EXPECT().
		CreateException(gomock.Any(), gomock.Cond(func(req *minderv1.CreateExceptionRequest) bool {
			if req.GetContext().GetProject() != createProjectID ||
				req.GetEntityId() != createEntityID ||
				req.GetExpiresAt() == nil ||
				!req.GetExpiresAt().AsTime().Equal(expiresAt) ||
				req.GetProfileName() != createProfile ||
				req.GetRuleName() != createRule {
				return false
			}

			if expectedReason == nil {
				return req.Reason == nil
			}

			return req.Reason != nil && *req.Reason == *expectedReason
		})).
		Return(createResponse(expiresAt, expectedReason != nil && *expectedReason != ""), nil).
		Times(1)

	return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
}

func createMockSetupFunc(expectedReason *string) func(*testing.T, *gomock.Controller) context.Context {
	return func(t *testing.T, ctrl *gomock.Controller) context.Context {
		t.Helper()
		return createMockSetup(t, ctrl, expectedReason)
	}
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state and terminal width
func TestCreateCommandOutputFormats(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	reason := createReason
	args := createArgsWithReason()

	tests := []cli.CmdTestCase{
		{
			Name:               "create exception - table output",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          createMockSetupFunc(&reason),
			GoldenFileName:     "create_populated.table",
			ExpectedStderr:     "Successfully created or updated exception\n",
		},
		{
			Name:               "create exception - json output",
			Args:               append(createArgsWithReason(), "-o", app.JSON),
			SkipDefaultProject: true,
			MockSetup:          createMockSetupFunc(&reason),
			GoldenFileName:     "create_populated.json",
		},
		{
			Name:               "create exception - yaml output",
			Args:               append(createArgsWithReason(), "-o", app.YAML),
			SkipDefaultProject: true,
			MockSetup:          createMockSetupFunc(&reason),
			GoldenFileName:     "create_populated.yaml",
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state and terminal width
func TestCreateCommandReasonHandling(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	emptyReason := ""
	tests := []cli.CmdTestCase{
		{
			Name:               "create exception without a reason",
			Args:               createBaseArgs(),
			SkipDefaultProject: true,
			MockSetup:          createMockSetupFunc(nil),
			GoldenFileName:     "create_without_reason.table",
			ExpectedStderr:     "Successfully created or updated exception\n",
		},
		{
			Name:               "create exception with an explicitly empty reason",
			Args:               append(createBaseArgs(), "--reason", ""),
			SkipDefaultProject: true,
			MockSetup:          createMockSetupFunc(&emptyReason),
			GoldenFileName:     "create_without_reason.table",
			ExpectedStderr:     "Successfully created or updated exception\n",
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state and terminal width
func TestCreateCommandExpiresIn(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	tests := []cli.CmdTestCase{
		{
			Name: "create exception with a relative expiry",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "72h",
				"--profile", createProfile,
				"--rule", createRule,
				"--reason", createReason,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				earliest := time.Now().Add(72 * time.Hour)
				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					CreateException(gomock.Any(), gomock.Cond(func(req *minderv1.CreateExceptionRequest) bool {
						expiresAt := req.GetExpiresAt().AsTime()
						return !expiresAt.Before(earliest) && !expiresAt.After(time.Now().Add(72*time.Hour))
					})).
					Return(createResponse(createExpiry(t), true), nil).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			GoldenFileName: "create_populated.table",
			ExpectedStderr: "Successfully created or updated exception\n",
		},
		{
			Name: "create exception with a day suffix expiry",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "3d",
				"--profile", createProfile,
				"--rule", createRule,
				"--reason", createReason,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				earliest := time.Now().Add(72 * time.Hour)
				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					CreateException(gomock.Any(), gomock.Cond(func(req *minderv1.CreateExceptionRequest) bool {
						expiresAt := req.GetExpiresAt().AsTime()
						return !expiresAt.Before(earliest) && !expiresAt.After(time.Now().Add(72*time.Hour))
					})).
					Return(createResponse(createExpiry(t), true), nil).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			GoldenFileName: "create_populated.table",
			ExpectedStderr: "Successfully created or updated exception\n",
		},
		{
			Name: "create exception with combined day and hour expiry",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "1d12h",
				"--profile", createProfile,
				"--rule", createRule,
				"--reason", createReason,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				earliest := time.Now().Add(36 * time.Hour)
				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					CreateException(gomock.Any(), gomock.Cond(func(req *minderv1.CreateExceptionRequest) bool {
						expiresAt := req.GetExpiresAt().AsTime()
						return !expiresAt.Before(earliest) && !expiresAt.After(time.Now().Add(36*time.Hour))
					})).
					Return(createResponse(createExpiry(t), true), nil).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			GoldenFileName: "create_populated.table",
			ExpectedStderr: "Successfully created or updated exception\n",
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state and terminal width
func TestCreateCommandErrors(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	tests := []cli.CmdTestCase{
		{
			Name:               "server error handling",
			Args:               createArgsWithReason(),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					CreateException(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.Internal, "server error")).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			ExpectedError: "server error",
		},
		{
			Name: "invalid expiry timestamp",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-at", "not-a-timestamp",
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "cannot parse",
		},
		{
			Name:               "both expiry flags",
			Args:               append(createBaseArgs(), "--expires-in", "72h"),
			SkipDefaultProject: true,
			ExpectedError:      "none of the others can be",
		},
		{
			Name: "no expiry flag",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "at least one of the flags in the group [expires-at expires-in] is required",
		},
		{
			Name: "invalid expiry duration",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "soon",
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "invalid duration",
		},
		{
			Name: "zero expiry duration",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "0s",
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "--expires-in must be a positive duration",
		},
		{
			Name: "negative expiry duration",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "-1h",
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "--expires-in must be a positive duration",
		},
		{
			Name: "negative day expiry duration",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "-3d",
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "--expires-in must be a positive duration",
		},
		{
			Name: "invalid day suffix duration",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--expires-in", "1d-2h",
				"--profile", createProfile,
				"--rule", createRule,
			},
			SkipDefaultProject: true,
			ExpectedError:      "invalid duration",
		},
		{
			Name:               "invalid output format",
			Args:               append(createBaseArgs(), "-o", "invalid_format"),
			SkipDefaultProject: true,
			ExpectedError:      "invalid argument",
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}
