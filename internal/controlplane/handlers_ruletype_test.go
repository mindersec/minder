// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"

	mockdb "github.com/mindersec/minder/database/mock"
	df "github.com/mindersec/minder/database/mock/fixtures"
	dsf "github.com/mindersec/minder/internal/datasources/service/mock/fixtures"
	db "github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/ruletypes"
	mockrulesvc "github.com/mindersec/minder/pkg/ruletypes/mock"
	sf "github.com/mindersec/minder/pkg/ruletypes/mock/fixtures"
)

const ruleDefJSON = `
{
	"rule_schema": {},
	"ingest": {
		"type": "git",
        "git": {}
	},
	"eval": {
		"type": "jq",
		"jq": [{
			"ingested": {"def": ".abc"},
			"profile": {"def": ".xyz"}
		}]
	}
}
`

const (
	regoV0Definition = "package minder\n\ndefault allow = false\n\nallow {\n\tinput.allowed\n}\n"
	regoV1Definition = "package minder\n\nimport rego.v1\n\ndefault allow := false\n\nallow if {\n\tinput.allowed\n}\n"
)

func ruleTypeWithRego(def string) *minderv1.RuleType {
	return &minderv1.RuleType{
		Def: &minderv1.RuleType_Definition{
			Eval: &minderv1.RuleType_Definition_Eval{
				Type: "rego",
				Rego: &minderv1.RuleType_Definition_Eval_Rego{
					Type: "deny-by-default",
					Def:  def,
				},
			},
		},
	}
}

func TestCreateRuleType(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	tests := []struct {
		name                   string
		mockStoreFunc          df.MockStoreBuilder
		ruleTypeServiceFunc    sf.RuleTypeSvcMockBuilder
		dataSourcesServiceFunc dsf.DataSourcesSvcMockBuilder
		request                *minderv1.CreateRuleTypeRequest
		expectedWarnings       []string
		expectedNiceStatus     *util.NiceStatus
		error                  bool
	}{
		{
			name: "happy path",
			mockStoreFunc: df.NewMockStore(
				df.WithTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(
				sf.WithSuccessfulCreateRuleType,
			),
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: &minderv1.RuleType{},
			},
		},
		{
			name: "warns when creating a V0 rule type",
			mockStoreFunc: df.NewMockStore(
				df.WithTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(
				sf.WithSuccessfulCreateRuleType,
			),
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: ruleTypeWithRego(regoV0Definition),
			},
			expectedWarnings: []string{regoV0DeprecationWarning},
		},
		{
			name: "does not warn when creating a V1 rule type",
			mockStoreFunc: df.NewMockStore(
				df.WithTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(
				sf.WithSuccessfulCreateRuleType,
			),
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: ruleTypeWithRego(regoV1Definition),
			},
		},
		{
			name: "guidance sanitize error",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: &minderv1.RuleType{
					Guidance: "<div>foo</div>",
				},
			},
			error: true,
		},
		{
			name: "guidance not utf-8",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: &minderv1.RuleType{
					Guidance: string([]byte{0xff, 0xfe, 0xfd}),
				},
			},
			error: true,
		},
		{
			name: "guidance too long",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: &minderv1.RuleType{
					Guidance: strings.Repeat("a", 4*1<<10),
				},
			},
			error: true,
		},
		{
			name: "user-visible service error is passed through",
			mockStoreFunc: df.NewMockStore(
				df.WithRollbackTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: func(ctrl *gomock.Controller) sf.RuleTypeSvcMock {
				mock := mockrulesvc.NewMockRuleTypeService(ctrl)
				mock.EXPECT().
					CreateRuleType(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, util.UserVisibleError(codes.InvalidArgument, "invalid remediation params"))
				return mock
			},
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: &minderv1.RuleType{},
			},
			expectedNiceStatus: util.UserVisibleError(codes.InvalidArgument, "invalid remediation params"),
		},
		{
			name: "missing data source returns InvalidArgument",
			mockStoreFunc: df.NewMockStore(
				df.WithRollbackTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: func(ctrl *gomock.Controller) sf.RuleTypeSvcMock {
				mock := mockrulesvc.NewMockRuleTypeService(ctrl)
				mock.EXPECT().
					CreateRuleType(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, fmt.Errorf("failed adding references to data sources: %w",
						fmt.Errorf("%w: missing", ruletypes.ErrDataSourceNotFound)))
				return mock
			},
			request: &minderv1.CreateRuleTypeRequest{
				RuleType: &minderv1.RuleType{},
			},
			expectedNiceStatus: util.UserVisibleError(codes.InvalidArgument,
				"failed adding references to data sources: data source not found: missing"),
		},
		{
			name: "nil rule type returns InvalidArgument",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request:             &minderv1.CreateRuleTypeRequest{},
			expectedNiceStatus:  util.UserVisibleError(codes.InvalidArgument, "rule type must be specified"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			var mockStore *mockdb.MockStore
			if tt.mockStoreFunc != nil {
				mockStore = tt.mockStoreFunc(ctrl)
			} else {
				mockStore = mockdb.NewMockStore(ctrl)
			}

			var mockSvc sf.RuleTypeSvcMock
			if tt.ruleTypeServiceFunc != nil {
				mockSvc = tt.ruleTypeServiceFunc(ctrl)
			}

			var mockDsSvc dsf.DataSourcesSvcMock
			if tt.dataSourcesServiceFunc != nil {
				mockDsSvc = tt.dataSourcesServiceFunc(ctrl)
			}

			srv := newDefaultServer(t, mockStore, nil, nil, nil)
			srv.ruleTypes = mockSvc
			srv.dataSourcesService = mockDsSvc

			ctx := context.Background()
			ctx = engcontext.WithEntityContext(ctx, &engcontext.EntityContext{
				Project:  engcontext.Project{ID: projectID},
				Provider: engcontext.Provider{Name: "testing"},
			})
			resp, err := srv.CreateRuleType(ctx, tt.request)
			if tt.expectedNiceStatus != nil {
				require.Equal(t, tt.expectedNiceStatus, err)
				require.Nil(t, resp)
				return
			}
			if tt.error {
				require.Error(t, err)
				require.Nil(t, resp)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Equal(t, tt.expectedWarnings, resp.GetWarnings())
		})
	}
}

func TestUpdateRuleType(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	tests := []struct {
		name                   string
		mockStoreFunc          df.MockStoreBuilder
		ruleTypeServiceFunc    sf.RuleTypeSvcMockBuilder
		dataSourcesServiceFunc dsf.DataSourcesSvcMockBuilder
		request                *minderv1.UpdateRuleTypeRequest
		expectedWarnings       []string
		expectedNiceStatus     *util.NiceStatus
		error                  bool
	}{
		{
			name: "happy path",
			mockStoreFunc: df.NewMockStore(
				df.WithTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(
				sf.WithSuccessfulUpdateRuleType,
			),
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: &minderv1.RuleType{},
			},
		},
		{
			name: "warns when updating a V0 rule type",
			mockStoreFunc: df.NewMockStore(
				df.WithTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(
				sf.WithSuccessfulUpdateRuleType,
			),
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: ruleTypeWithRego(regoV0Definition),
			},
			expectedWarnings: []string{regoV0DeprecationWarning},
		},
		{
			name: "guidance sanitize error",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: &minderv1.RuleType{
					Guidance: "<div>foo</div>",
				},
			},
			error: true,
		},
		{
			name: "guidance not utf-8",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: &minderv1.RuleType{
					Guidance: string([]byte{0xff, 0xfe, 0xfd}),
				},
			},
			error: true,
		},
		{
			name: "guidance too long",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: &minderv1.RuleType{
					Guidance: strings.Repeat("a", 4*1<<10),
				},
			},
			error: true,
		},
		{
			name: "user-visible service error is passed through",
			mockStoreFunc: df.NewMockStore(
				df.WithRollbackTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: func(ctrl *gomock.Controller) sf.RuleTypeSvcMock {
				mock := mockrulesvc.NewMockRuleTypeService(ctrl)
				mock.EXPECT().
					UpdateRuleType(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, util.UserVisibleError(codes.InvalidArgument, "invalid remediation params"))
				return mock
			},
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: &minderv1.RuleType{},
			},
			expectedNiceStatus: util.UserVisibleError(codes.InvalidArgument, "invalid remediation params"),
		},
		{
			name: "missing data source returns InvalidArgument",
			mockStoreFunc: df.NewMockStore(
				df.WithRollbackTransaction(),
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: func(ctrl *gomock.Controller) sf.RuleTypeSvcMock {
				mock := mockrulesvc.NewMockRuleTypeService(ctrl)
				mock.EXPECT().
					UpdateRuleType(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, fmt.Errorf("failed updating references to data sources: %w",
						fmt.Errorf("%w: missing", ruletypes.ErrDataSourceNotFound)))
				return mock
			},
			request: &minderv1.UpdateRuleTypeRequest{
				RuleType: &minderv1.RuleType{},
			},
			expectedNiceStatus: util.UserVisibleError(codes.InvalidArgument,
				"failed updating references to data sources: data source not found: missing"),
		},
		{
			name: "nil rule type returns InvalidArgument",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
			),
			ruleTypeServiceFunc: sf.NewRuleTypeServiceMock(),
			request:             &minderv1.UpdateRuleTypeRequest{},
			expectedNiceStatus:  util.UserVisibleError(codes.InvalidArgument, "rule type must be specified"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			var mockStore *mockdb.MockStore
			if tt.mockStoreFunc != nil {
				mockStore = tt.mockStoreFunc(ctrl)
			} else {
				mockStore = mockdb.NewMockStore(ctrl)
			}

			var mockSvc sf.RuleTypeSvcMock
			if tt.ruleTypeServiceFunc != nil {
				mockSvc = tt.ruleTypeServiceFunc(ctrl)
			}

			var mockDsSvc dsf.DataSourcesSvcMock
			if tt.dataSourcesServiceFunc != nil {
				mockDsSvc = tt.dataSourcesServiceFunc(ctrl)
			}

			srv := newDefaultServer(t, mockStore, nil, nil, nil)
			srv.ruleTypes = mockSvc
			srv.dataSourcesService = mockDsSvc

			ctx := context.Background()
			ctx = engcontext.WithEntityContext(ctx, &engcontext.EntityContext{
				Project:  engcontext.Project{ID: projectID},
				Provider: engcontext.Provider{Name: "testing"},
			})
			resp, err := srv.UpdateRuleType(ctx, tt.request)
			if tt.expectedNiceStatus != nil {
				require.Equal(t, tt.expectedNiceStatus, err)
				require.Nil(t, resp)
				return
			}
			if tt.error {
				require.Error(t, err)
				require.Nil(t, resp)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Equal(t, tt.expectedWarnings, resp.GetWarnings())
		})
	}
}

func TestDeleteRuleType(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	ruleTypeId := uuid.New()
	ruleTypeName := "testing"
	tests := []struct {
		name          string
		mockStoreFunc df.MockStoreBuilder
		request       *minderv1.DeleteRuleTypeRequest
		error         bool
	}{
		{
			name: "delete by id",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				df.WithTransaction(),
				func(mockStore *mockdb.MockStore) {
					mockStore.EXPECT().
						GetRuleTypeByID(gomock.Any(), db.GetRuleTypeByIDParams{
							ID:       ruleTypeId,
							Projects: []uuid.UUID{projectID},
						}).
						Return(db.RuleType{ID: ruleTypeId, ProjectID: projectID}, nil)
					mockStore.EXPECT().
						ListProfilesInstantiatingRuleType(gomock.Any(), ruleTypeId).
						Return([]string{}, nil)
					mockStore.EXPECT().
						DeleteRuleType(gomock.Any(), ruleTypeId).
						Return(nil)
				},
			),
			request: &minderv1.DeleteRuleTypeRequest{
				Id: ruleTypeId.String(),
			},
		},
		{
			name: "delete by name",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				df.WithTransaction(),
				func(mockStore *mockdb.MockStore) {
					mockStore.EXPECT().
						GetRuleTypeByName(gomock.Any(), db.GetRuleTypeByNameParams{
							Projects: []uuid.UUID{projectID},
							Name:     ruleTypeName,
						}).
						Return(db.RuleType{ID: ruleTypeId, ProjectID: projectID}, nil)
					mockStore.EXPECT().
						ListProfilesInstantiatingRuleType(gomock.Any(), ruleTypeId).
						Return([]string{}, nil)
					mockStore.EXPECT().
						DeleteRuleType(gomock.Any(), ruleTypeId).
						Return(nil)
				},
			),
			request: &minderv1.DeleteRuleTypeRequest{
				Id: ruleTypeName,
			},
		},
		{
			name: "no delete subscription",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				df.WithRollbackTransaction(),
				func(mockStore *mockdb.MockStore) {
					mockStore.EXPECT().GetRuleTypeByID(gomock.Any(), db.GetRuleTypeByIDParams{
						ID:       ruleTypeId,
						Projects: []uuid.UUID{projectID},
					}).
						Return(db.RuleType{
							ID:             ruleTypeId,
							SubscriptionID: uuid.NullUUID{Valid: true},
							ProjectID:      projectID,
						}, nil)
				},
			),
			request: &minderv1.DeleteRuleTypeRequest{
				Id: ruleTypeId.String(),
			},
			error: true,
		},
		{
			name: "used by profile",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				df.WithRollbackTransaction(),
				func(mockStore *mockdb.MockStore) {
					mockStore.EXPECT().GetRuleTypeByID(gomock.Any(), db.GetRuleTypeByIDParams{
						ID:       ruleTypeId,
						Projects: []uuid.UUID{projectID},
					}).
						Return(db.RuleType{ID: ruleTypeId, ProjectID: projectID}, nil)
					mockStore.EXPECT().ListProfilesInstantiatingRuleType(gomock.Any(), ruleTypeId).
						Return([]string{uuid.NewString()}, nil)
				},
			),
			request: &minderv1.DeleteRuleTypeRequest{
				Id: ruleTypeId.String(),
			},
			error: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			var mockStore *mockdb.MockStore
			if tt.mockStoreFunc != nil {
				mockStore = tt.mockStoreFunc(ctrl)
			} else {
				mockStore = mockdb.NewMockStore(ctrl)
			}

			srv := newDefaultServer(t, mockStore, nil, nil, nil)

			ctx := context.Background()
			ctx = engcontext.WithEntityContext(ctx, &engcontext.EntityContext{
				Project:  engcontext.Project{ID: projectID},
				Provider: engcontext.Provider{Name: "testing"},
			})
			resp, err := srv.DeleteRuleType(ctx, tt.request)
			if tt.error {
				require.Error(t, err)
				require.Nil(t, resp)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, resp)
		})
	}
}

func TestListRuleTypes(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	ruleTypeList := []db.RuleType{
		{ID: uuid.New(), Name: "rule1", ProjectID: projectID, Definition: []byte(ruleDefJSON)},
		{ID: uuid.New(), Name: "rule2", ProjectID: projectID, Definition: []byte(ruleDefJSON)},
	}
	tests := []struct {
		name          string
		mockStoreFunc df.MockStoreBuilder
		ruleTypes     []db.RuleType
		error         bool
	}{
		{
			name: "success with rule types",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				WithSuccessfulListRuleTypesByProject(projectID, ruleTypeList),
			),
			ruleTypes: ruleTypeList,
		},
		{
			name: "success with no rule types",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				WithSuccessfulListRuleTypesByProject(projectID, []db.RuleType{}),
			),
			ruleTypes: []db.RuleType{},
		},
		{
			name: "error in entity context",
			mockStoreFunc: df.NewMockStore(
				WithFailedGetProjectByID(),
			),
			error: true,
		},
		{
			name: "failed to get rule types",
			mockStoreFunc: df.NewMockStore(
				WithSuccessfulGetProjectByID(projectID),
				WithFailedListRuleTypesByProject(projectID),
			),
			error: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			var mockStore *mockdb.MockStore
			if tt.mockStoreFunc != nil {
				mockStore = tt.mockStoreFunc(ctrl)
			} else {
				mockStore = mockdb.NewMockStore(ctrl)
			}

			srv := newDefaultServer(t, mockStore, nil, nil, nil)

			ctx := context.Background()
			ctx = engcontext.WithEntityContext(ctx, &engcontext.EntityContext{
				Project:  engcontext.Project{ID: projectID},
				Provider: engcontext.Provider{Name: "testing"},
			})

			resp, err := srv.ListRuleTypes(ctx, &minderv1.ListRuleTypesRequest{})
			if tt.error {
				require.Error(t, err)
				require.Nil(t, resp)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Len(t, resp.RuleTypes, len(tt.ruleTypes))
		})
	}
}

func WithSuccessfulListRuleTypesByProject(projectID uuid.UUID, ruleTypes []db.RuleType) func(*mockdb.MockStore) {
	return func(mockStore *mockdb.MockStore) {
		mockStore.EXPECT().
			ListRuleTypesByProject(gomock.Any(), projectID).
			Return(ruleTypes, nil)
	}
}

func WithFailedListRuleTypesByProject(projectID uuid.UUID) func(*mockdb.MockStore) {
	return func(mockStore *mockdb.MockStore) {
		mockStore.EXPECT().
			ListRuleTypesByProject(gomock.Any(), projectID).
			Return(nil, errors.New("failed to list rule types"))
	}
}

func WithFailedGetProjectByID() func(*mockdb.MockStore) {
	return func(mockStore *mockdb.MockStore) {
		mockStore.EXPECT().
			GetProjectByID(gomock.Any(), gomock.Any()).
			Return(db.Project{}, errors.New("failed to get project by ID"))
	}
}

func WithSuccessfulGetProjectByID(projectID uuid.UUID) func(*mockdb.MockStore) {
	return func(mockStore *mockdb.MockStore) {
		mockStore.EXPECT().
			GetProjectByID(gomock.Any(), gomock.Any()).
			Return(db.Project{ID: projectID}, nil)
	}
}
