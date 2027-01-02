// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"context"
	"slices"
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
	const exceptionID = "00000000-0000-0000-0000-000000000456"
	const projectID = "00000000-0000-0000-0000-000000000123"

	args := []string{"exception", "delete", "--id", exceptionID, "--project", projectID}
	mockDelete := func(resp *minderv1.DeleteExceptionResponse, err error) func(*testing.T, *gomock.Controller) context.Context {
		return func(t *testing.T, ctrl *gomock.Controller) context.Context {
			t.Helper()
			client := mockv1.NewMockExceptionServiceClient(ctrl)
			client.EXPECT().
				DeleteException(gomock.Any(), gomock.Cond(func(req *minderv1.DeleteExceptionRequest) bool {
					return req.GetId() == exceptionID && req.GetContext().GetProject() == projectID
				})).
				Return(resp, err)

			return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
		}
	}

	cli.RunCmdTests(t, []cli.CmdTestCase{
		{
			Name:               "delete exception by ID in the specified project",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockDelete(&minderv1.DeleteExceptionResponse{}, nil),
			ExpectEmptyStdout:  true,
			ExpectedStderr:     "Successfully deleted exception with ID: " + exceptionID + "\n",
		},
		{
			Name:               "report exception not found",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockDelete(nil, status.Error(codes.NotFound, "exception not found")),
			ExpectedError:      "exception not found",
		},
		{
			Name:               "require an exception ID or entity name",
			Args:               []string{"exception", "delete", "--project", projectID},
			SkipDefaultProject: true,
			ExpectedError:      "at least one of the flags",
		},
		{
			Name:               "reject an empty exception ID before connecting",
			Args:               []string{"exception", "delete", "--id", "", "--project", projectID},
			SkipDefaultProject: true,
			ExpectedError:      "--id must not be empty",
		},
	}, ExceptionCmd)
}

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestDeleteCommandByName(t *testing.T) {
	const (
		projectID   = "00000000-0000-0000-0000-000000000123"
		entityID    = "00000000-0000-0000-0000-000000000456"
		exceptionID = "00000000-0000-0000-0000-000000000789"
		entityName  = "mindersec/minder"
		provider    = "github"
		profile     = "security"
		rule        = "dependency-vulnerability"
	)

	args := []string{
		"exception", "delete", "--project", projectID,
		"--entity-name", entityName, "--entity-type", "repository", "--provider", provider,
		"--profile", profile, "--rule", rule,
	}
	emptyRuleArgs := slices.Clone(args)
	emptyRuleArgs[len(emptyRuleArgs)-1] = ""
	entity := &minderv1.EntityInstance{Id: entityID}
	match := &minderv1.Exception{Id: exceptionID, Entity: entity, ProfileName: profile, RuleName: rule}
	otherExceptions := []*minderv1.Exception{
		{Entity: &minderv1.EntityInstance{Id: "another-entity"}, ProfileName: profile, RuleName: rule},
		{Entity: entity, ProfileName: "another-profile", RuleName: rule},
		{Entity: entity, ProfileName: profile, RuleName: "another-rule"},
	}
	mockLookup := func(
		lookupEntity *minderv1.EntityInstance,
		exceptions []*minderv1.Exception, lookupErr, listErr error, wantDelete bool,
	) func(*testing.T, *gomock.Controller) context.Context {
		return func(t *testing.T, ctrl *gomock.Controller) context.Context {
			t.Helper()
			entityClient := mockv1.NewMockEntityInstanceServiceClient(ctrl)
			exceptionClient := mockv1.NewMockExceptionServiceClient(ctrl)
			liveContext := gomock.Cond(func(ctx context.Context) bool {
				return ctx.Err() == nil
			})

			entityClient.EXPECT().
				GetEntityByName(liveContext, gomock.Cond(func(req *minderv1.GetEntityByNameRequest) bool {
					return req.GetName() == entityName && req.GetEntityType() == minderv1.Entity_ENTITY_REPOSITORIES &&
						req.GetContext().GetProjectId() == projectID && req.GetContext().GetProvider() == provider
				})).
				Return(&minderv1.GetEntityByNameResponse{Entity: lookupEntity}, lookupErr)
			if lookupErr == nil && lookupEntity.GetId() != "" {
				exceptionClient.EXPECT().
					ListExceptions(liveContext, gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
						return req.GetContext().GetProject() == projectID
					})).
					Return(&minderv1.ListExceptionsResponse{Exceptions: exceptions}, listErr)
			}
			if wantDelete {
				exceptionClient.EXPECT().
					DeleteException(liveContext, gomock.Cond(func(req *minderv1.DeleteExceptionRequest) bool {
						return req.GetId() == exceptionID && req.GetContext().GetProject() == projectID
					})).
					Return(&minderv1.DeleteExceptionResponse{}, nil)
			}

			ctx := cli.WithRPCClient[minderv1.EntityInstanceServiceClient](context.Background(), entityClient)
			return cli.WithRPCClient[minderv1.ExceptionServiceClient](ctx, exceptionClient)
		}
	}

	cli.RunCmdTests(t, []cli.CmdTestCase{
		{
			Name:               "delete only the exception matching entity profile and rule",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockLookup(entity, append(otherExceptions, match), nil, nil, true),
			ExpectEmptyStdout:  true,
			ExpectedStderr:     "Successfully deleted exception with ID: " + exceptionID + "\n",
		},
		{
			Name:               "entity lookup failed",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockLookup(nil, nil, status.Error(codes.NotFound, "entity not found"), nil, false),
			ExpectedError:      "entity not found",
		},
		{
			Name:               "entity without an ID stops before listing or deleting",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockLookup(&minderv1.EntityInstance{Name: entityName}, nil, nil, nil, false),
			ExpectedError:      `entity "mindersec/minder" has no ID`,
		},
		{
			Name:               "exception listing failed",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockLookup(entity, nil, nil, status.Error(codes.PermissionDenied, "permission denied"), false),
			ExpectedError:      "permission denied",
		},
		{
			Name:               "no matching exception",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockLookup(entity, otherExceptions, nil, nil, false),
			ExpectedError:      "no active exception found",
		},
		{
			Name:               "delete matching exception regardless of profile and rule casing",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup: mockLookup(entity, []*minderv1.Exception{
				{Entity: &minderv1.EntityInstance{Id: "another-entity"}, ProfileName: "SECURITY", RuleName: rule},
				{Id: exceptionID, Entity: entity, ProfileName: "Security", RuleName: "Dependency-vulnerability"},
			}, nil, nil, true),
			ExpectEmptyStdout: true,
			ExpectedStderr:    "Successfully deleted exception with ID: " + exceptionID + "\n",
		},
		{
			Name:               "multiple matching exceptions",
			Args:               args,
			SkipDefaultProject: true,
			MockSetup:          mockLookup(entity, []*minderv1.Exception{match, match}, nil, nil, false),
			ExpectedError:      "multiple active exceptions match",
		},
		{
			Name:               "require the full name selector",
			Args:               args[:len(args)-2],
			SkipDefaultProject: true,
			ExpectedError:      "must all be set",
		},
		{
			Name:               "reject ID and name together",
			Args:               append(args, "--id", exceptionID),
			SkipDefaultProject: true,
			ExpectedError:      "none of the others can be",
		},
		{
			Name:               "reject an empty rule before connecting",
			Args:               emptyRuleArgs,
			SkipDefaultProject: true,
			ExpectedError:      "--rule must not be empty",
		},
		{
			Name: "reject an invalid entity type before connecting",
			Args: []string{
				"exception", "delete", "--project", projectID,
				"--entity-name", entityName, "--entity-type", "unknown", "--provider", provider,
				"--profile", profile, "--rule", rule,
			},
			SkipDefaultProject: true,
			ExpectedError:      `invalid entity type "unknown"`,
		},
	}, ExceptionCmd)
}
