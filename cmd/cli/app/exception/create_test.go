// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"context"
	"testing"
	"time"

	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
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

const (
	createEntityType = "repository"
	createProvider   = "github"
	createEntityName = "example/repository"
)

func createLookupArgs(lookupFlags ...string) []string {
	return append([]string{
		"exception", "create",
		"--expires-at", createExpiryText,
		"--profile", createProfile,
		"--rule", createRule,
		"-j", createProjectID,
	}, lookupFlags...)
}

func allLookupFlags() []string {
	return []string{
		"--entity-type", createEntityType,
		"--provider", createProvider,
		"--entity-name", createEntityName,
	}
}

func lookupEntityExpectation(client *mockv1.MockEntityInstanceServiceClient) *gomock.Call {
	return client.EXPECT().
		GetEntityByName(gomock.Any(), gomock.Cond(func(req *minderv1.GetEntityByNameRequest) bool {
			return req.GetContext().GetProjectId() == createProjectID &&
				req.GetContext().GetProvider() == createProvider &&
				req.GetName() == createEntityName &&
				req.GetEntityType() == minderv1.Entity_ENTITY_REPOSITORIES
		}))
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
		{
			Name:               "create exception by entity name",
			Args:               createLookupArgs(allLookupFlags()...),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				exceptions := mockv1.NewMockExceptionServiceClient(ctrl)
				exceptions.EXPECT().
					CreateException(gomock.Any(), gomock.Cond(func(req *minderv1.CreateExceptionRequest) bool {
						return req.GetEntityId() == createEntityID
					})).
					DoAndReturn(func(
						ctx context.Context, _ *minderv1.CreateExceptionRequest, _ ...grpc.CallOption,
					) (*minderv1.CreateExceptionResponse, error) {
						// A real gRPC call fails on a cancelled context, so the
						// lookup must not leave one behind for CreateException.
						if err := ctx.Err(); err != nil {
							return nil, err
						}
						return createResponse(createExpiry(t), false), nil
					}).
					Times(1)
				ctx := cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), exceptions)

				entities := mockv1.NewMockEntityInstanceServiceClient(ctrl)
				lookupEntityExpectation(entities).
					Return(&minderv1.GetEntityByNameResponse{
						Entity: &minderv1.EntityInstance{Id: createEntityID, Name: createEntityName},
					}, nil).
					Times(1)

				return cli.WithRPCClient[minderv1.EntityInstanceServiceClient](ctx, entities)
			},
			GoldenFileName: "create_without_reason.table",
			ExpectedStderr: "Successfully created or updated exception\n",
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
		{
			Name: "create exception by entity name with a relative expiry",
			Args: append([]string{
				"exception", "create",
				"--expires-in", "72h",
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			}, allLookupFlags()...),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				earliest := time.Now().Add(72 * time.Hour)
				exceptions := mockv1.NewMockExceptionServiceClient(ctrl)
				exceptions.EXPECT().
					CreateException(gomock.Any(), gomock.Cond(func(req *minderv1.CreateExceptionRequest) bool {
						expiresAt := req.GetExpiresAt().AsTime()
						return req.GetEntityId() == createEntityID &&
							!expiresAt.Before(earliest) && !expiresAt.After(time.Now().Add(72*time.Hour))
					})).
					Return(createResponse(createExpiry(t), false), nil).
					Times(1)
				ctx := cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), exceptions)

				entities := mockv1.NewMockEntityInstanceServiceClient(ctrl)
				lookupEntityExpectation(entities).
					Return(&minderv1.GetEntityByNameResponse{
						Entity: &minderv1.EntityInstance{Id: createEntityID, Name: createEntityName},
					}, nil).
					Times(1)

				return cli.WithRPCClient[minderv1.EntityInstanceServiceClient](ctx, entities)
			},
			GoldenFileName: "create_without_reason.table",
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
		{
			Name:               "failed lookup stops before create",
			Args:               createLookupArgs(allLookupFlags()...),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				// No CreateException expectation: any call to it fails the test.
				exceptions := mockv1.NewMockExceptionServiceClient(ctrl)
				entities := mockv1.NewMockEntityInstanceServiceClient(ctrl)
				lookupEntityExpectation(entities).
					Return(nil, status.Error(codes.NotFound, "entity not found")).
					Times(1)

				ctx := cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), exceptions)
				return cli.WithRPCClient[minderv1.EntityInstanceServiceClient](ctx, entities)
			},
			ExpectedError: "entity not found",
		},
		{
			Name:               "entity without an ID stops before create",
			Args:               createLookupArgs(allLookupFlags()...),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				// No CreateException expectation: any call to it fails the test.
				exceptions := mockv1.NewMockExceptionServiceClient(ctrl)
				entities := mockv1.NewMockEntityInstanceServiceClient(ctrl)
				lookupEntityExpectation(entities).
					Return(&minderv1.GetEntityByNameResponse{
						Entity: &minderv1.EntityInstance{Name: createEntityName},
					}, nil).
					Times(1)

				ctx := cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), exceptions)
				return cli.WithRPCClient[minderv1.EntityInstanceServiceClient](ctx, entities)
			},
			ExpectedError: `entity "example/repository" has no ID`,
		},
		{
			Name:               "invalid entity type",
			Args:               createLookupArgs("--entity-type", "nonsense", "--provider", createProvider, "--entity-name", createEntityName),
			SkipDefaultProject: true,
			ExpectedError:      `invalid entity type "nonsense"`,
		},
		{
			Name:               "empty entity ID",
			Args:               createLookupArgs("--entity-id", ""),
			SkipDefaultProject: true,
			ExpectedError:      "--entity-id must not be empty",
		},
		{
			Name:               "empty entity name",
			Args:               createLookupArgs("--entity-type", createEntityType, "--provider", createProvider, "--entity-name", ""),
			SkipDefaultProject: true,
			ExpectedError:      "--entity-name must not be empty",
		},
		{
			Name:               "empty entity provider",
			Args:               createLookupArgs("--entity-type", createEntityType, "--provider", "", "--entity-name", createEntityName),
			SkipDefaultProject: true,
			ExpectedError:      "--provider must not be empty",
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}
