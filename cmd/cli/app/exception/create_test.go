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
	createEntityName = "example/repository"
	createEntityType = "repository"
	createProvider   = "github"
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

func createNameLookupArgs() []string {
	return []string{
		"exception", "create",
		"--entity-type", createEntityType,
		"--provider", createProvider,
		"--entity-name", createEntityName,
		"--expires-at", createExpiryText,
		"--profile", createProfile,
		"--rule", createRule,
		"-j", createProjectID,
		"--reason", createReason,
	}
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
func TestCreateCommandEntityLookup(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	reason := createReason
	tests := []cli.CmdTestCase{
		{
			Name:               "create exception by entity name",
			Args:               createNameLookupArgs(),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				entityClient := mockv1.NewMockEntityInstanceServiceClient(ctrl)
				entityClient.EXPECT().
					GetEntityByName(gomock.Any(), gomock.Cond(func(req *minderv1.GetEntityByNameRequest) bool {
						return req.GetContext().GetProjectId() == createProjectID &&
							req.GetContext().GetProvider() == createProvider &&
							req.GetName() == createEntityName &&
							req.GetEntityType() == minderv1.Entity_ENTITY_REPOSITORIES
					})).
					Return(&minderv1.GetEntityByNameResponse{
						Entity: &minderv1.EntityInstance{
							Id:   createEntityID,
							Name: createEntityName,
							Type: minderv1.Entity_ENTITY_REPOSITORIES,
						},
					}, nil).
					Times(1)

				ctx := createMockSetup(t, ctrl, &reason)
				return cli.WithRPCClient[minderv1.EntityInstanceServiceClient](ctx, entityClient)
			},
			GoldenFileName: "create_populated.table",
			ExpectedStderr: "Successfully created or updated exception\n",
		},
		{
			Name:               "lookup failure stops before creating exception",
			Args:               createNameLookupArgs(),
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				entityClient := mockv1.NewMockEntityInstanceServiceClient(ctrl)
				entityClient.EXPECT().
					GetEntityByName(gomock.Any(), gomock.Any()).
					Return(nil, status.Error(codes.NotFound, "entity not found")).
					Times(1)

				exceptionClient := mockv1.NewMockExceptionServiceClient(ctrl)
				exceptionClient.EXPECT().
					CreateException(gomock.Any(), gomock.Any()).
					Times(0)

				ctx := cli.WithRPCClient[minderv1.EntityInstanceServiceClient](context.Background(), entityClient)
				return cli.WithRPCClient[minderv1.ExceptionServiceClient](ctx, exceptionClient)
			},
			ExpectedError: "entity not found",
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
			Name:               "invalid output format",
			Args:               append(createBaseArgs(), "-o", "invalid_format"),
			SkipDefaultProject: true,
			ExpectedError:      "invalid argument",
		},
		{
			Name: "missing entity identifier flags",
			Args: []string{
				"exception", "create",
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "at least one of the flags in the group [entity-id entity-name] is required",
		},
		{
			Name: "missing lookup flags",
			Args: []string{
				"exception", "create",
				"--entity-name", createEntityName,
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "if any flags in the group [entity-type provider entity-name] are set they must all be set",
		},
		{
			Name: "mixing entity-id and all lookup flags",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--entity-type", createEntityType,
				"--provider", createProvider,
				"--entity-name", createEntityName,
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "none of the others can be",
		},
		{
			Name: "mixing entity-id and provider",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--provider", createProvider,
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "if any flags in the group [entity-type provider entity-name] are set they must all be set",
		},
		{
			Name: "mixing entity-id and entity-type",
			Args: []string{
				"exception", "create",
				"--entity-id", createEntityID,
				"--entity-type", createEntityType,
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "if any flags in the group [entity-type provider entity-name] are set they must all be set",
		},
		{
			Name: "invalid entity type",
			Args: []string{
				"exception", "create",
				"--entity-type", "invalid_type",
				"--provider", createProvider,
				"--entity-name", createEntityName,
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "invalid or unspecified entity type",
		},
		{
			Name: "empty entity-id",
			Args: []string{
				"exception", "create",
				"--entity-id", "",
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "--entity-id must be non-empty",
		},
		{
			Name: "empty provider",
			Args: []string{
				"exception", "create",
				"--entity-type", createEntityType,
				"--provider", "",
				"--entity-name", createEntityName,
				"--expires-at", createExpiryText,
				"--profile", createProfile,
				"--rule", createRule,
				"-j", createProjectID,
			},
			SkipDefaultProject: true,
			ExpectedError:      "--provider and --entity-name must be non-empty",
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}
