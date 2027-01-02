// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package roles

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/auth"
	"github.com/mindersec/minder/internal/auth/githubactions"
	"github.com/mindersec/minder/internal/auth/keycloak"
	mockauth "github.com/mindersec/minder/internal/auth/mock"
	"github.com/mindersec/minder/internal/authz"
	"github.com/mindersec/minder/internal/authz/mock"
	"github.com/mindersec/minder/internal/db"
	dbf "github.com/mindersec/minder/internal/db/fixtures"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestCreateRoleAssignment(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name                    string
		dBSetup                 dbf.DBMockBuilder
		existingRoleAssignments []*minderv1.RoleAssignment
		expectedError           string
	}{
		{
			name: "error when user doesn't exist",
			dBSetup: dbf.NewDBMock(
				withGetUser(emptyUser, sql.ErrNoRows),
			),
			expectedError: "User not found",
		},
		{
			name: "error when role assignment already exists",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			existingRoleAssignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleViewer),
				},
			},
			expectedError: "role assignment for this user already exists, use update instead",
		},
		{
			name: "role assignment created successfully",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			existingRoleAssignments: []*minderv1.RoleAssignment{},
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			var store db.Store
			if scenario.dBSetup != nil {
				store = scenario.dBSetup(ctrl)
			}

			authzClient := &mock.SimpleClient{
				Allowed: []uuid.UUID{project},
				Assignments: map[uuid.UUID][]*minderv1.RoleAssignment{
					project: scenario.existingRoleAssignments,
				},
			}

			identitySub := auth.Identity{
				UserID:   subject,
				Provider: &keycloak.KeyCloak{},
			}

			service := NewRoleService()
			_, err := service.CreateRoleAssignment(ctx, store, authzClient, project, identitySub, userRole)

			if scenario.expectedError != "" {
				require.ErrorContains(t, err, scenario.expectedError)
				return
			}
			require.NoError(t, err)

			// Verify the assignment is created
			require.Equal(t, 1, len(authzClient.Assignments[project]))
			require.Equal(t, userRole.String(), authzClient.Assignments[project][0].Role)
			require.Equal(t, subject, authzClient.Assignments[project][0].Subject)
		})
	}
}

func TestUpdateRoleAssignment(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name                 string
		dBSetup              dbf.DBMockBuilder
		assignments          []*minderv1.RoleAssignment
		targetRole           authz.Role
		replaceRoleErr       error
		expectedError        string
		expectedAssns        []*minderv1.RoleAssignment
		expectedReplaceCalls int
	}{
		{
			name: "error when user doesn't exist",
			dBSetup: dbf.NewDBMock(
				withGetUser(emptyUser, sql.ErrNoRows),
			),
			targetRole:    userRole,
			expectedError: "User not found",
		},
		{
			name: "error when role assignment doesn't exist",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments:   []*minderv1.RoleAssignment{},
			targetRole:    authz.RoleEditor,
			expectedError: "role assignment for this user does not exist",
			expectedAssns: []*minderv1.RoleAssignment{},
		},
		{
			name: "error when demoting last project admin",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
			},
			targetRole:    authz.RoleViewer,
			expectedError: "cannot remove the last admin from the project",
			expectedAssns: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
			},
		},
		{
			name: "admin demoted when another admin exists",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
				{
					Subject: "other-admin",
					Role:    string(authz.RoleAdmin),
				},
			},
			targetRole: authz.RoleViewer,
			expectedAssns: []*minderv1.RoleAssignment{
				{
					Subject: "other-admin",
					Role:    string(authz.RoleAdmin),
				},
				{
					Subject: subject,
					Role:    string(authz.RoleViewer),
				},
			},
			expectedReplaceCalls: 1,
		},
		{
			name: "sole admin updated to admin is a no-op",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
			},
			targetRole: authz.RoleAdmin,
			expectedAssns: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
			},
			expectedReplaceCalls: 0,
		},
		{
			name: "multi-role user updated to existing role prunes other roles",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
				{
					Subject: subject,
					Role:    string(authz.RoleViewer),
				},
			},
			targetRole: authz.RoleAdmin,
			expectedAssns: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleAdmin),
				},
			},
			expectedReplaceCalls: 1,
		},
		{
			name: "error when atomic replace fails preserves existing assignment",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleViewer),
				},
			},
			targetRole:     authz.RoleAdmin,
			replaceRoleErr: errors.New("openfga write failed"),
			expectedError:  "error updating role assignment",
			expectedAssns: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleViewer),
				},
			},
			expectedReplaceCalls: 1,
		},
		{
			name: "role assignment updated successfully",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			assignments: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    string(authz.RoleViewer),
				},
			},
			targetRole: userRole,
			expectedAssns: []*minderv1.RoleAssignment{
				{
					Subject: subject,
					Role:    userRole.String(),
				},
			},
			expectedReplaceCalls: 1,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			var store db.Store
			if scenario.dBSetup != nil {
				store = scenario.dBSetup(ctrl)
			}

			authzClient := &recordingAuthzClient{
				SimpleClient: &mock.SimpleClient{
					Allowed: []uuid.UUID{project},
					Assignments: map[uuid.UUID][]*minderv1.RoleAssignment{
						project: scenario.assignments,
					},
				},
				replaceRoleErr: scenario.replaceRoleErr,
			}

			idClient := mockauth.NewMockResolver(ctrl)
			idClient.EXPECT().Resolve(ctx, subject).Return(&auth.Identity{
				UserID:    subject,
				HumanName: "ada",
				Provider:  &keycloak.KeyCloak{},
			}, nil)

			service := NewRoleService()
			res, err := service.UpdateRoleAssignment(ctx, store, authzClient, idClient, project, subject, scenario.targetRole)

			require.Equal(t, 0, authzClient.writeCalls)
			require.Equal(t, 0, authzClient.deleteCalls)
			require.Equal(t, scenario.expectedReplaceCalls, authzClient.replaceRoleCalls)

			if scenario.expectedError != "" {
				require.ErrorContains(t, err, scenario.expectedError)
				if scenario.expectedAssns != nil {
					assertRoleAssignmentsEqual(t, scenario.expectedAssns, authzClient.Assignments[project])
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, scenario.targetRole.String(), res.Role)
			require.Equal(t, subject, res.Subject)
			require.Equal(t, "ada", res.GetDisplayName())
			require.Equal(t, project.String(), res.GetProject())

			assertRoleAssignmentsEqual(t, scenario.expectedAssns, authzClient.Assignments[project])
		})
	}
}

type recordingAuthzClient struct {
	*mock.SimpleClient
	writeCalls       int
	deleteCalls      int
	replaceRoleCalls int
	replaceRoleErr   error
}

func (c *recordingAuthzClient) Write(ctx context.Context, user string, role authz.Role, project uuid.UUID) error {
	c.writeCalls++
	return c.SimpleClient.Write(ctx, user, role, project)
}

func (c *recordingAuthzClient) Delete(ctx context.Context, user string, role authz.Role, project uuid.UUID) error {
	c.deleteCalls++
	return c.SimpleClient.Delete(ctx, user, role, project)
}

func (c *recordingAuthzClient) ReplaceRole(
	ctx context.Context,
	user string,
	oldRoles []authz.Role,
	newRole authz.Role,
	project uuid.UUID,
) error {
	c.replaceRoleCalls++
	if c.replaceRoleErr != nil {
		return c.replaceRoleErr
	}
	return c.SimpleClient.ReplaceRole(ctx, user, oldRoles, newRole, project)
}

func assertRoleAssignmentsEqual(t *testing.T, expected, actual []*minderv1.RoleAssignment) {
	t.Helper()
	require.Len(t, actual, len(expected))
	for i := range expected {
		require.Equal(t, expected[i].Subject, actual[i].Subject)
		require.Equal(t, expected[i].Role, actual[i].Role)
	}
}

func TestUpdateRoleAssignmentReturnsResolvableSubject(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	idClient, err := auth.NewIdentityClient(&githubactions.GitHubActions{})
	require.NoError(t, err)

	// CreateRoleAssignment returns this form, and Resolve accepts it.
	const input = "githubactions/repo:acme/widgets:ref:refs/heads/main"
	identity, err := idClient.Resolve(ctx, input)
	require.NoError(t, err)
	require.NotEqual(t, identity.String(), identity.UserID)

	// UserID drops the provider prefix. Its first '/' is inside the repo
	// path, so Resolve reads the provider as "repo+acme".
	_, err = idClient.Resolve(ctx, identity.UserID)
	require.ErrorContains(t, err, "unknown provider")

	tests := []struct {
		name        string
		currentRole authz.Role
		targetRole  authz.Role
		replaceCall int
	}{
		{
			name:        "role change",
			currentRole: authz.RoleViewer,
			targetRole:  authz.RoleEditor,
			replaceCall: 1,
		},
		{
			name:        "no-op",
			currentRole: authz.RoleEditor,
			targetRole:  authz.RoleEditor,
			replaceCall: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			projectID := uuid.New()
			authzClient := &recordingAuthzClient{
				SimpleClient: &mock.SimpleClient{
					Assignments: map[uuid.UUID][]*minderv1.RoleAssignment{
						projectID: {{
							Subject: identity.String(),
							Role:    tt.currentRole.String(),
						}},
					},
				},
			}

			res, err := NewRoleService().UpdateRoleAssignment(
				ctx, nil, authzClient, idClient, projectID, input, tt.targetRole,
			)
			require.NoError(t, err)
			require.Equal(t, identity.String(), res.GetSubject())
			require.Equal(t, identity.Human(), res.GetDisplayName())
			require.Equal(t, tt.targetRole.String(), res.GetRole())
			require.Equal(t, projectID.String(), res.GetProject())
			require.Equal(t, tt.replaceCall, authzClient.replaceRoleCalls)
			require.Equal(t, 0, authzClient.writeCalls)
			require.Equal(t, 0, authzClient.deleteCalls)

			again, err := idClient.Resolve(ctx, res.GetSubject())
			require.NoError(t, err)
			require.Equal(t, identity.String(), again.String())

			require.Len(t, authzClient.Assignments[projectID], 1)
			require.Equal(t, identity.String(), authzClient.Assignments[projectID][0].GetSubject())
			require.Equal(t, tt.targetRole.String(), authzClient.Assignments[projectID][0].GetRole())
		})
	}
}

func TestApplyInvitationRole(t *testing.T) {
	t.Parallel()

	assn := func(sub string, role authz.Role) *minderv1.RoleAssignment {
		return &minderv1.RoleAssignment{Subject: sub, Role: role.String()}
	}

	scenarios := []struct {
		name                 string
		assignments          []*minderv1.RoleAssignment
		inviteRole           authz.Role
		replaceRoleErr       error
		expectedError        string
		expectedAssns        []*minderv1.RoleAssignment
		expectedReplaceCalls int
	}{
		{
			name:                 "user new to the project gets the role",
			assignments:          []*minderv1.RoleAssignment{assn("other-admin", authz.RoleAdmin)},
			inviteRole:           authz.RoleViewer,
			expectedAssns:        []*minderv1.RoleAssignment{assn("other-admin", authz.RoleAdmin), assn(subject, authz.RoleViewer)},
			expectedReplaceCalls: 1,
		},
		{
			name:                 "existing role is replaced",
			assignments:          []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer)},
			inviteRole:           authz.RoleEditor,
			expectedAssns:        []*minderv1.RoleAssignment{assn(subject, authz.RoleEditor)},
			expectedReplaceCalls: 1,
		},
		{
			name:          "error when user already has the role",
			assignments:   []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer)},
			inviteRole:    authz.RoleViewer,
			expectedError: "user already has the same role in the project",
			expectedAssns: []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer)},
		},
		{
			name:          "multi-role user with the role keeps every role",
			assignments:   []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer), assn(subject, authz.RoleEditor)},
			inviteRole:    authz.RoleEditor,
			expectedError: "user already has the same role in the project",
			expectedAssns: []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer), assn(subject, authz.RoleEditor)},
		},
		{
			name:          "error when demoting last project admin",
			assignments:   []*minderv1.RoleAssignment{assn(subject, authz.RoleAdmin), assn("pm", authz.RolePermissionsManager)},
			inviteRole:    authz.RoleViewer,
			expectedError: "cannot remove the last admin from the project",
			expectedAssns: []*minderv1.RoleAssignment{assn(subject, authz.RoleAdmin), assn("pm", authz.RolePermissionsManager)},
		},
		{
			name:                 "admin demoted when another admin exists",
			assignments:          []*minderv1.RoleAssignment{assn(subject, authz.RoleAdmin), assn("other-admin", authz.RoleAdmin)},
			inviteRole:           authz.RoleViewer,
			expectedAssns:        []*minderv1.RoleAssignment{assn("other-admin", authz.RoleAdmin), assn(subject, authz.RoleViewer)},
			expectedReplaceCalls: 1,
		},
		{
			name:                 "error when atomic replace fails preserves existing role",
			assignments:          []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer)},
			inviteRole:           authz.RoleEditor,
			replaceRoleErr:       errors.New("openfga write failed"),
			expectedError:        "error writing role assignment",
			expectedAssns:        []*minderv1.RoleAssignment{assn(subject, authz.RoleViewer)},
			expectedReplaceCalls: 1,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			authzClient := &recordingAuthzClient{
				SimpleClient: &mock.SimpleClient{
					Assignments: map[uuid.UUID][]*minderv1.RoleAssignment{
						project: scenario.assignments,
					},
				},
				replaceRoleErr: scenario.replaceRoleErr,
			}

			err := NewRoleService().ApplyInvitationRole(
				context.Background(), authzClient, project, subject, scenario.inviteRole)

			require.Equal(t, 0, authzClient.writeCalls)
			require.Equal(t, 0, authzClient.deleteCalls)
			require.Equal(t, scenario.expectedReplaceCalls, authzClient.replaceRoleCalls)
			if scenario.expectedError != "" {
				require.ErrorContains(t, err, scenario.expectedError)
			} else {
				require.NoError(t, err)
			}
			assertRoleAssignmentsEqual(t, scenario.expectedAssns, authzClient.Assignments[project])
		})
	}
}

func TestRemoveRole(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name          string
		dBSetup       dbf.DBMockBuilder
		role          authz.Role
		expectedError string
		noAssignment  bool
	}{
		{
			name: "error when user doesn't exist",
			dBSetup: dbf.NewDBMock(
				withGetUser(emptyUser, sql.ErrNoRows),
			),
			expectedError: "User not found",
		},
		{
			name: "error when deleting last project admin",
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			role:          authz.RoleAdmin,
			expectedError: "cannot remove the last admin from the project",
		},
		{
			name: "role deleted successfully",
			role: authz.RoleViewer,
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
		},
		{
			name: "error when role assignment doesn't exist",
			role: authz.RoleEditor,
			dBSetup: dbf.NewDBMock(
				withGetUser(validUser, nil),
			),
			noAssignment:  true,
			expectedError: "role assignment for this user does not exist",
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			var store db.Store
			if scenario.dBSetup != nil {
				store = scenario.dBSetup(ctrl)
			}

			idClient := mockauth.NewMockResolver(ctrl)
			idClient.EXPECT().Resolve(ctx, subject).Return(&auth.Identity{
				UserID:   subject,
				Provider: &keycloak.KeyCloak{},
			}, nil)

			authzClient := &mock.SimpleClient{
				Assignments: map[uuid.UUID][]*minderv1.RoleAssignment{
					project: {
						{
							Subject: subject,
							Role:    scenario.role.String(),
						},
					},
				},
			}

			if scenario.noAssignment {
				authzClient.Assignments[project] = []*minderv1.RoleAssignment{}
			}

			service := NewRoleService()
			_, err := service.RemoveRoleAssignment(ctx, store, authzClient, idClient, project, subject, scenario.role)

			if scenario.expectedError != "" {
				require.ErrorContains(t, err, scenario.expectedError)
				return
			}
			require.NoError(t, err)

			// verify the only role is removed
			require.Equal(t, 0, len(authzClient.Assignments[project]))
		})
	}
}

var (
	project  = uuid.New()
	subject  = "subject"
	userRole = authz.RoleAdmin

	emptyUser = db.User{}
	validUser = db.User{
		ID: 1,
	}
)

func withGetUser(result db.User, err error) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			GetUserBySubject(gomock.Any(), gomock.Any()).
			Return(result, err)
	}
}
