// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/db"
	dbf "github.com/mindersec/minder/internal/db/fixtures"
	entmodels "github.com/mindersec/minder/internal/entities/models"
	"github.com/mindersec/minder/internal/entities/properties/service"
	propsSvcMock "github.com/mindersec/minder/internal/entities/properties/service/mock"
	pmMock "github.com/mindersec/minder/internal/providers/manager/mock"
)

func TestStoreEvaluationStatus(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name          string
		EntityType    db.Entities
		DBSetup       dbf.DBMockBuilder
		ExpectedError string
	}{
		{
			Name:          "StoreEvaluationStatus rejects invalid entity type",
			EntityType:    "I'm a little teapot",
			DBSetup:       dbf.NewDBMock(withGetLatestEval(emptyLatestResult, errTest)),
			ExpectedError: "error while querying DB",
		},
		{
			Name:          "StoreEvaluationStatus returns error when unable to query previous status",
			EntityType:    db.EntitiesArtifact,
			DBSetup:       dbf.NewDBMock(withGetLatestEval(emptyLatestResult, errTest)),
			ExpectedError: "error while querying DB",
		},
		{
			Name:       "StoreEvaluationStatus returns error when unable to create new rule/entity",
			EntityType: db.EntitiesPullRequest,
			DBSetup: dbf.NewDBMock(
				withGetLatestEval(emptyLatestResult, sql.ErrNoRows),
				withInsertEvaluationRuleEntity(uuid.Nil, errTest),
			),
			ExpectedError: "error while creating new rule/entity in database",
		},
		{
			Name:       "StoreEvaluationStatus returns error when unable to create new evaluation status",
			EntityType: db.EntitiesRepository,
			DBSetup: dbf.NewDBMock(
				withGetLatestEval(emptyLatestResult, sql.ErrNoRows),
				withInsertEvaluationRuleEntity(ruleEntityID, nil),
				withInsertEvaluationStatus(uuid.Nil, errTest),
			),
			ExpectedError: "error while creating new evaluation status for rule/entity",
		},
		{
			Name:       "StoreEvaluationStatus returns error when unable to set latest status",
			EntityType: db.EntitiesRepository,
			DBSetup: dbf.NewDBMock(
				withGetLatestEval(emptyLatestResult, sql.ErrNoRows),
				withInsertEvaluationRuleEntity(ruleEntityID, nil),
				withInsertEvaluationStatus(evaluationID, nil),
				withUpsertLatestEvaluationStatus(errTest),
			),
			ExpectedError: "error while creating new evaluation status for rule/entity",
		},
		{
			Name:       "StoreEvaluationStatus creates new status for new rule/entity",
			EntityType: db.EntitiesRepository,
			DBSetup: dbf.NewDBMock(
				withGetLatestEval(emptyLatestResult, sql.ErrNoRows),
				withInsertEvaluationRuleEntity(ruleEntityID, nil),
				withInsertEvaluationStatus(evaluationID, nil),
				withUpsertLatestEvaluationStatus(nil),
			),
		},
		{
			Name:       "StoreEvaluationStatus creates new status for state change",
			EntityType: db.EntitiesRepository,
			DBSetup: dbf.NewDBMock(
				withGetLatestEval(existingState, nil),
				withInsertEvaluationStatus(evaluationID, nil),
				withUpsertLatestEvaluationStatus(nil),
			),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			var store db.Store
			if scenario.DBSetup != nil {
				store = scenario.DBSetup(ctrl)
			}

			// provider manager is not used by this function
			service := NewEvaluationHistoryService(nil)
			id, err := service.StoreEvaluationStatus(
				ctx, store, ruleID, profileID, scenario.EntityType, entityID, errTest, []byte("{}"), nil)
			if scenario.ExpectedError == "" {
				require.Equal(t, evaluationID, id)
				require.NoError(t, err)
			} else {
				require.Equal(t, uuid.Nil, id)
				require.ErrorContains(t, err, scenario.ExpectedError)
			}
		})
	}
}

func TestListEvaluationHistory(t *testing.T) {
	t.Parallel()

	uuid1 := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	uuid2 := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	uuid3 := uuid.MustParse("00000000-0000-0000-0000-000000000003")

	epoch := time.UnixMicro(0).UTC()
	evaluatedAt1 := time.Now()
	evaluatedAt2 := evaluatedAt1.Add(-1 * time.Second)
	evaluatedAt3 := evaluatedAt1.Add(-2 * time.Second)
	entityType := db.EntitiesRepository

	remediation := db.NullRemediationStatusTypes{
		RemediationStatusTypes: db.RemediationStatusTypesSuccess,
		Valid:                  true,
	}
	alert := db.NullAlertStatusTypes{
		AlertStatusTypes: db.AlertStatusTypesOn,
		Valid:            true,
	}

	tests := []struct {
		name                     string
		dbSetup                  dbf.DBMockBuilder
		cursor                   *ListEvaluationCursor
		size                     uint32
		filter                   ListEvaluationFilter
		checkf                   func(*testing.T, *ListEvaluationHistoryResult)
		err                      bool
		efp                      []*entmodels.EntityWithProperties
		entityForPropertiesError error
		retrieveAllPropsErr      error
	}{
		{
			name: "records",
			efp: []*entmodels.EntityWithProperties{
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid1,
				}, nil),
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid2,
				}, nil),
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid3,
				}, nil),
			},
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(nil, nil,
					makeHistoryRow(
						uuid1,
						evaluatedAt1,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid2,
						evaluatedAt2,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid3,
						evaluatedAt3,
						entityType,
						remediation,
						alert,
					),
				),
			),
			checkf: func(t *testing.T, rows *ListEvaluationHistoryResult) {
				t.Helper()

				require.NotNil(t, rows)
				require.Len(t, rows.Data, 3)

				// database order is maintained
				item1 := rows.Data[0]
				require.Equal(t, uuid1, item1.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt1, item1.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid1, item1.Entity.ID)

				item2 := rows.Data[1]
				require.Equal(t, uuid2, item2.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt2, item2.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid2, item2.Entity.ID)

				item3 := rows.Data[2]
				require.Equal(t, uuid3, item3.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt3, item3.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid3, item3.Entity.ID)
			},
		},

		// cursor flips on direction
		{
			name: "next does not flip",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(nil, nil,
					makeHistoryRow(
						uuid1,
						evaluatedAt1,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid2,
						evaluatedAt2,
						entityType,
						remediation,
						alert,
					),
				),
			),
			efp: []*entmodels.EntityWithProperties{
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid1,
				}, nil),
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid2,
				}, nil),
			},
			cursor: &ListEvaluationCursor{
				Direction: Next,
			},
			checkf: func(t *testing.T, rows *ListEvaluationHistoryResult) {
				t.Helper()

				require.NotNil(t, rows)
				require.Len(t, rows.Data, 2)

				// database order is maintained
				item1 := rows.Data[0]
				require.Equal(t, uuid1, item1.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt1, item1.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid1, item1.Entity.ID)

				item2 := rows.Data[1]
				require.Equal(t, uuid2, item2.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt2, item2.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid2, item2.Entity.ID)

				// cursors carry the evaluation id as well as the timestamp
				require.Equal(t,
					fmt.Sprintf("+%d,%s", evaluatedAt2.UnixMicro(), uuid2),
					string(rows.Next))
				require.Equal(t,
					fmt.Sprintf("-%d,%s", evaluatedAt1.UnixMicro(), uuid1),
					string(rows.Prev))
			},
		},
		{
			name: "prev does flip",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(nil, nil,
					makeHistoryRow(
						uuid2,
						evaluatedAt2,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid1,
						evaluatedAt1,
						entityType,
						remediation,
						alert,
					),
				),
			),
			efp: []*entmodels.EntityWithProperties{
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid1,
				}, nil),
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid2,
				}, nil),
			},
			cursor: &ListEvaluationCursor{
				Direction: Prev,
			},
			checkf: func(t *testing.T, rows *ListEvaluationHistoryResult) {
				t.Helper()

				require.NotNil(t, rows)
				require.Len(t, rows.Data, 2)

				// database order is maintained
				item1 := rows.Data[0]
				require.Equal(t, uuid1, item1.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt1, item1.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid1, item1.Entity.ID)

				item2 := rows.Data[1]
				require.Equal(t, uuid2, item2.EvalHistoryRow.EvaluationID)
				require.Equal(t, evaluatedAt2, item2.EvalHistoryRow.EvaluatedAt)
				require.Equal(t, uuid2, item2.Entity.ID)
			},
		},

		// cursor
		{
			name: "cursor next",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Next: sql.NullTime{
							Time:  epoch.Add(1 * time.Hour),
							Valid: true,
						},
					},
					nil,
				),
			),
			cursor: &ListEvaluationCursor{
				Time:      epoch.Add(1 * time.Hour),
				Direction: Next,
			},
		},
		{
			name: "cursor prev",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Prev: sql.NullTime{
							Time:  epoch.Add(1 * time.Hour),
							Valid: true,
						},
					},
					nil,
				),
			),
			cursor: &ListEvaluationCursor{
				Time:      epoch.Add(1 * time.Hour),
				Direction: Prev,
			},
		},
		{
			name: "cursor next with id",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Next: sql.NullTime{
							Time:  epoch.Add(1 * time.Hour),
							Valid: true,
						},
						NextID: uuid.NullUUID{
							UUID:  uuid1,
							Valid: true,
						},
					},
					nil,
				),
			),
			cursor: &ListEvaluationCursor{
				Time:      epoch.Add(1 * time.Hour),
				ID:        uuid1,
				Direction: Next,
			},
		},
		{
			name: "cursor prev with id",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Prev: sql.NullTime{
							Time:  epoch.Add(1 * time.Hour),
							Valid: true,
						},
						PrevID: uuid.NullUUID{
							UUID:  uuid1,
							Valid: true,
						},
					},
					nil,
				),
			),
			cursor: &ListEvaluationCursor{
				Time:      epoch.Add(1 * time.Hour),
				ID:        uuid1,
				Direction: Prev,
			},
		},
		{
			name: "cursor size",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 50,
					},
					nil,
				),
			),
			size: 50,
		},

		// filter entity types
		{
			name: "included entity types",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Entitytypes: []db.Entities{
							db.EntitiesRepository,
							db.EntitiesBuildEnvironment,
							db.EntitiesArtifact,
							db.EntitiesPullRequest,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				includedEntityTypes: []string{
					"repository",
					"build_environment",
					"artifact",
					"pull_request",
				},
			},
		},
		{
			name: "included entity types bad string",
			filter: &listEvaluationFilter{
				includedEntityTypes: []string{"foo"},
			},
			err: true,
		},
		{
			name: "excluded entity types",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Notentitytypes: []db.Entities{
							db.EntitiesRepository,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				excludedEntityTypes: []string{"repository"},
			},
		},
		{
			name: "excluded entity types bad string",
			filter: &listEvaluationFilter{
				excludedEntityTypes: []string{"foo"},
			},
			err: true,
		},

		// filter entity names
		{
			name: "included entity names",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size:        0,
						Entitynames: []string{"foo"},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				includedEntityNames: []string{"foo"},
			},
		},
		{
			name: "excluded entity names",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size:           0,
						Notentitynames: []string{"foo"},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				excludedEntityNames: []string{"foo"},
			},
		},

		// filter profile names
		{
			name: "included profile names",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size:         0,
						Profilenames: []string{"foo"},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				includedProfileNames: []string{"foo"},
			},
		},
		{
			name: "excluded profile names",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size:            0,
						Notprofilenames: []string{"foo"},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				excludedProfileNames: []string{"foo"},
			},
		},

		// filter remediations
		{
			name: "included remediations",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Remediations: []db.RemediationStatusTypes{
							db.RemediationStatusTypesSuccess,
							db.RemediationStatusTypesFailure,
							db.RemediationStatusTypesError,
							db.RemediationStatusTypesSkipped,
							db.RemediationStatusTypesNotAvailable,
							db.RemediationStatusTypesPending,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				includedRemediations: []string{
					"success",
					"failure",
					"error",
					"skipped",
					"not_available",
					"pending",
				},
			},
		},
		{
			name: "included remediations bad string",
			filter: &listEvaluationFilter{
				includedRemediations: []string{"foo"},
			},
			err: true,
		},
		{
			name: "excluded remediations",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Notremediations: []db.RemediationStatusTypes{
							db.RemediationStatusTypesSuccess,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				excludedRemediations: []string{"success"},
			},
		},
		{
			name: "excluded remediations bad string",
			filter: &listEvaluationFilter{
				excludedRemediations: []string{"foo"},
			},
			err: true,
		},

		// filter alerts
		{
			name: "included alerts",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Alerts: []db.AlertStatusTypes{
							db.AlertStatusTypesOn,
							db.AlertStatusTypesOff,
							db.AlertStatusTypesError,
							db.AlertStatusTypesSkipped,
							db.AlertStatusTypesNotAvailable,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				includedAlerts: []string{
					"on",
					"off",
					"error",
					"skipped",
					"not_available",
				},
			},
		},
		{
			name: "included alerts bad string",
			filter: &listEvaluationFilter{
				includedAlerts: []string{"foo"},
			},
			err: true,
		},
		{
			name: "excluded alerts",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Notalerts: []db.AlertStatusTypes{
							db.AlertStatusTypesOn,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				excludedAlerts: []string{"on"},
			},
		},
		{
			name: "excluded alerts bad string",
			filter: &listEvaluationFilter{
				excludedAlerts: []string{"foo"},
			},
			err: true,
		},

		// filter statuses
		{
			name: "included statuses",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Statuses: []db.EvalStatusTypes{
							db.EvalStatusTypesSuccess,
							db.EvalStatusTypesFailure,
							db.EvalStatusTypesError,
							db.EvalStatusTypesSkipped,
							db.EvalStatusTypesPending,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				includedStatuses: []string{
					"success",
					"failure",
					"error",
					"skipped",
					"pending",
				},
			},
		},
		{
			name: "included statuses bad string",
			filter: &listEvaluationFilter{
				includedStatuses: []string{"foo"},
			},
			err: true,
		},
		{
			name: "excluded statuses",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Notstatuses: []db.EvalStatusTypes{
							db.EvalStatusTypesSuccess,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				excludedStatuses: []string{"success"},
			},
		},
		{
			name: "excluded statuses bad string",
			filter: &listEvaluationFilter{
				excludedStatuses: []string{"foo"},
			},
			err: true,
		},

		// filter on time range
		{
			name: "time range from to",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Fromts: sql.NullTime{
							Time:  epoch,
							Valid: true,
						},
						Tots: sql.NullTime{
							Time:  epoch,
							Valid: true,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				from: &epoch,
				to:   &epoch,
			},
		},
		{
			name: "time range from",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Fromts: sql.NullTime{
							Time:  epoch,
							Valid: true,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				from: &epoch,
			},
		},
		{
			name: "time range from",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(
					&db.ListEvaluationHistoryParams{
						Size: 0,
						Tots: sql.NullTime{
							Time:  epoch,
							Valid: true,
						},
					},
					nil,
				),
			),
			filter: &listEvaluationFilter{
				to: &epoch,
			},
		},

		// errors
		{
			name: "db failure",
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(nil, errors.New("whoops")),
			),
			err: true,
		},
		{
			name:                     "error getting entity",
			err:                      true,
			entityForPropertiesError: errors.New("whoops"),
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(nil, nil,
					makeHistoryRow(
						uuid1,
						evaluatedAt1,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid2,
						evaluatedAt2,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid3,
						evaluatedAt3,
						entityType,
						remediation,
						alert,
					),
				),
			),
		},
		{
			name:                "error getting properties",
			err:                 true,
			retrieveAllPropsErr: errors.New("whoops"),
			efp: []*entmodels.EntityWithProperties{
				// Only called once
				entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
					ID: uuid1,
				}, nil),
			},
			dbSetup: dbf.NewDBMock(
				withListEvaluationHistory(nil, nil,
					makeHistoryRow(
						uuid1,
						evaluatedAt1,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid2,
						evaluatedAt2,
						entityType,
						remediation,
						alert,
					),
					makeHistoryRow(
						uuid3,
						evaluatedAt3,
						entityType,
						remediation,
						alert,
					),
				),
			),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			var store db.Store
			if tt.dbSetup != nil {
				store = tt.dbSetup(ctrl)
			}

			pm := pmMock.NewMockProviderManager(ctrl)
			propsSvc := propsSvcMock.NewMockPropertiesService(ctrl)
			for _, efp := range tt.efp {
				propsSvc.EXPECT().EntityWithPropertiesByID(ctx, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(efp, tt.entityForPropertiesError)
			}

			if tt.entityForPropertiesError != nil && len(tt.efp) == 0 {
				propsSvc.EXPECT().EntityWithPropertiesByID(ctx, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, tt.entityForPropertiesError).AnyTimes()
			}
			propsSvc.EXPECT().RetrieveAllPropertiesForEntity(ctx, gomock.Any(), gomock.Any(), gomock.Any()).
				Return(tt.retrieveAllPropsErr).AnyTimes()

			service := NewEvaluationHistoryService(pm, withPropertiesServiceBuilder(func(_ db.ExtendQuerier) service.PropertiesService {
				return propsSvc
			}))
			res, err := service.ListEvaluationHistory(ctx, store, tt.cursor, tt.size, tt.filter, false)
			if tt.err {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			if tt.checkf != nil {
				tt.checkf(t, res)
			}
		})
	}
}

//nolint:unparam
func makeHistoryRow(
	id uuid.UUID,
	evaluatedAt time.Time,
	entityType db.Entities,
	status db.NullRemediationStatusTypes,
	alert db.NullAlertStatusTypes,
) db.ListEvaluationHistoryRow {
	return db.ListEvaluationHistoryRow{
		EvaluationID: id,
		EvaluatedAt:  evaluatedAt,
		EntityType:   entityType,
		EntityID:     id,
		// EntityName:        "repo1",
		RuleType:          "rule_type",
		RuleName:          "rule_name",
		ProfileName:       "profile_name",
		EvaluationStatus:  db.EvalStatusTypesSuccess,
		EvaluationDetails: "",
		RemediationStatus: status,
		RemediationDetails: sql.NullString{
			String: "",
			Valid:  true,
		},
		AlertStatus: alert,
		AlertDetails: sql.NullString{
			String: "",
			Valid:  true,
		},
	}
}

var (
	ruleID       = uuid.New()
	profileID    = uuid.New()
	entityID     = uuid.New()
	ruleEntityID = uuid.New()
	evaluationID = uuid.New()

	emptyLatestResult = db.EvaluationStatus{}
	existingState     = db.EvaluationStatus{
		ID:           evaluationID,
		RuleEntityID: ruleEntityID,
		Status:       db.EvalStatusTypesError,
		Details:      errTest.Error(),
	}
	errTest = errors.New("oh no")
)

func withGetLatestEval(result db.EvaluationStatus, err error) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			GetLatestEvalStateForRuleEntity(gomock.Any(), gomock.Any()).
			Return(result, err)
	}
}

func withInsertEvaluationRuleEntity(id uuid.UUID, err error) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			InsertEvaluationRuleEntity(gomock.Any(), gomock.Any()).
			Return(id, err)
	}
}

func withInsertEvaluationStatus(id uuid.UUID, err error) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			InsertEvaluationStatus(gomock.Any(), gomock.Any()).
			Return(id, err)
	}
}

func withUpsertLatestEvaluationStatus(err error) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			UpsertLatestEvaluationStatus(gomock.Any(), gomock.Any()).
			Return(err)
	}
}

func withListEvaluationHistory(
	params *db.ListEvaluationHistoryParams,
	err error,
	records ...db.ListEvaluationHistoryRow,
) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		if params != nil {
			mock.EXPECT().
				ListEvaluationHistory(gomock.Any(), *params).
				Return(records, err)
			return
		}
		mock.EXPECT().
			ListEvaluationHistory(gomock.Any(), gomock.Any()).
			Return(records, err)

	}
}
