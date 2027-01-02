// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	"github.com/mindersec/minder/internal/engine/engcontext"
	entmodels "github.com/mindersec/minder/internal/entities/models"
	propSvc "github.com/mindersec/minder/internal/entities/properties/service"
	mockpropssvc "github.com/mindersec/minder/internal/entities/properties/service/mock"
	"github.com/mindersec/minder/internal/history"
	mockhistory "github.com/mindersec/minder/internal/history/mock"
	ghprop "github.com/mindersec/minder/internal/providers/github/properties"
	mockpm "github.com/mindersec/minder/internal/providers/manager/mock"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
)

func TestBuildEvalResultAlertFromLRERow(t *testing.T) {
	t.Parallel()
	d := time.Now()
	for _, tc := range []struct {
		name   string
		sut    *db.ListRuleEvaluationsByProfileIdRow
		efp    *entmodels.EntityWithProperties
		expect *minderv1.EvalResultAlert
	}{
		{
			name: "normal",
			sut: &db.ListRuleEvaluationsByProfileIdRow{
				AlertStatus:      db.AlertStatusTypesOn,
				AlertLastUpdated: d,
				AlertDetails:     "details go here",
				AlertMetadata:    []byte(`{"ghsa_id": "GHAS-advisory_ID_here"}`),
			},
			efp: entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
				ID:   uuid.New(),
				Type: minderv1.Entity_ENTITY_REPOSITORIES,
				Name: "example/test",
			}, nil),
			expect: &minderv1.EvalResultAlert{
				Status:      string(db.AlertStatusTypesOn),
				LastUpdated: timestamppb.New(d),
				Details:     "details go here",
				Url:         "https://github.com/example/test/security/advisories/GHAS-advisory_ID_here",
			},
		},
		{
			name: "no-advisory",
			sut: &db.ListRuleEvaluationsByProfileIdRow{
				AlertStatus:      db.AlertStatusTypesOn,
				AlertLastUpdated: d,
				AlertDetails:     "details go here",
			},
			efp: entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
				ID:   uuid.New(),
				Type: minderv1.Entity_ENTITY_REPOSITORIES,
				Name: "example/test",
			}, nil),
			expect: &minderv1.EvalResultAlert{
				Status:      string(db.AlertStatusTypesOn),
				LastUpdated: timestamppb.New(d),
				Details:     "details go here",
				Url:         "",
			},
		},
		{
			name: "no-repo-owner",
			sut: &db.ListRuleEvaluationsByProfileIdRow{
				AlertStatus:      db.AlertStatusTypesOn,
				AlertLastUpdated: d,
				AlertDetails:     "details go here",
				AlertMetadata:    []byte(`{"ghsa_id": "GHAS-advisory_ID_here"}`),
			},
			efp: entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
				ID:   uuid.New(),
				Type: minderv1.Entity_ENTITY_REPOSITORIES,
				Name: "test",
			}, nil),
			expect: &minderv1.EvalResultAlert{
				Status:      string(db.AlertStatusTypesOn),
				LastUpdated: timestamppb.New(d),
				Details:     "details go here",
				Url:         "",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := buildEvalResultAlertFromLRERow(context.Background(), tc.sut, tc.efp)

			require.Equal(t, tc.expect.Details, res.Details)
			require.Equal(t, tc.expect.LastUpdated, res.LastUpdated)
			require.Equal(t, tc.expect.Status, res.Status)
			require.Equal(t, tc.expect.Url, res.Url)
		})
	}
}

func TestEvalResultAlertURLByEntityType(t *testing.T) {
	t.Parallel()

	const ghsa = "GHSA-abcd-efgh-ijkl"
	row := &db.ListRuleEvaluationsByProfileIdRow{
		AlertStatus:   db.AlertStatusTypesOn,
		AlertMetadata: []byte(`{"ghsa_id": "` + ghsa + `"}`),
	}
	entity := func(typ minderv1.Entity, name string, props map[string]any) *entmodels.EntityWithProperties {
		return entmodels.NewEntityWithPropertiesFromInstance(entmodels.EntityInstance{
			ID: uuid.New(), Type: typ, Name: name,
		}, properties.NewProperties(props))
	}

	for _, tc := range []struct {
		name string
		efp  *entmodels.EntityWithProperties
		want string
	}{
		{
			name: "repository",
			efp: entity(minderv1.Entity_ENTITY_REPOSITORIES, "acme/app", map[string]any{
				ghprop.RepoPropertyOwner: "acme", ghprop.RepoPropertyName: "app",
			}),
			want: "https://github.com/acme/app/security/advisories/" + ghsa,
		},
		{
			name: "artifact uses the repository it was built from, not its package name",
			efp: entity(minderv1.Entity_ENTITY_ARTIFACTS, "acme/app-server", map[string]any{
				ghprop.ArtifactPropertyOwner: "acme", ghprop.ArtifactPropertyName: "app-server",
				ghprop.ArtifactPropertyRepoOwner: "acme", ghprop.ArtifactPropertyRepoName: "app",
			}),
			want: "https://github.com/acme/app/security/advisories/" + ghsa,
		},
		{
			name: "artifact without a repository has no URL",
			efp: entity(minderv1.Entity_ENTITY_ARTIFACTS, "acme/app-server", map[string]any{
				ghprop.ArtifactPropertyOwner: "acme", ghprop.ArtifactPropertyName: "app-server",
			}),
		},
		{
			name: "pull request uses its repository",
			efp: entity(minderv1.Entity_ENTITY_PULL_REQUESTS, "acme/app/42", map[string]any{
				ghprop.PullPropertyRepoOwner: "acme", ghprop.PullPropertyRepoName: "app",
			}),
			want: "https://github.com/acme/app/security/advisories/" + ghsa,
		},
		{
			name: "unsupported entity type has no URL",
			efp:  entity(minderv1.Entity_ENTITY_RELEASE, "acme/app", nil),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildEvalResultAlertFromLRERow(context.Background(), row, tc.efp)
			require.Equal(t, tc.want, got.GetUrl())
			require.Equal(t, tc.want, profileStatusAlertURL(t, row, tc.efp), "GetProfileStatus must give the same URL")
		})
	}
}

// profileStatusAlertURL returns the alert URL that getRuleEvalStatus, which
// backs GetProfileStatus, builds for row and efp.
func profileStatusAlertURL(t *testing.T, row *db.ListRuleEvaluationsByProfileIdRow, efp *entmodels.EntityWithProperties) string {
	t.Helper()
	ctrl := gomock.NewController(t)
	mockProps := mockpropssvc.NewMockPropertiesService(ctrl)
	mockProps.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(efp, nil)
	mockProps.EXPECT().RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

	statusRow := *row
	statusRow.EntityType = entityTypeToDB(t, efp.Entity.Type)
	statusRow.EntityID = efp.Entity.ID
	statusRow.EvalStatus = db.EvalStatusTypesSuccess
	statusRow.RuleTypeReleasePhase = db.ReleaseStatusAlpha
	server := Server{props: mockProps}
	st, err := server.getRuleEvalStatus(context.Background(), uuid.New(), uuid.New().String(), statusRow)
	require.NoError(t, err)
	return st.GetAlert().GetUrl()
}

func entityTypeToDB(t *testing.T, typ minderv1.Entity) db.Entities {
	t.Helper()
	switch typ {
	case minderv1.Entity_ENTITY_REPOSITORIES:
		return db.EntitiesRepository
	case minderv1.Entity_ENTITY_ARTIFACTS:
		return db.EntitiesArtifact
	case minderv1.Entity_ENTITY_PULL_REQUESTS:
		return db.EntitiesPullRequest
	case minderv1.Entity_ENTITY_RELEASE:
		return db.EntitiesRelease
	case minderv1.Entity_ENTITY_UNSPECIFIED, minderv1.Entity_ENTITY_BUILD_ENVIRONMENTS,
		minderv1.Entity_ENTITY_PIPELINE_RUN, minderv1.Entity_ENTITY_TASK_RUN, minderv1.Entity_ENTITY_BUILD:
	}
	t.Fatalf("no db entity type for %v", typ)
	return ""
}

func TestDBEntityToEntity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  db.Entities
		output minderv1.Entity
	}{
		{
			name:   "pull request",
			input:  db.EntitiesPullRequest,
			output: minderv1.Entity_ENTITY_PULL_REQUESTS,
		},
		{
			name:   "artifact",
			input:  db.EntitiesArtifact,
			output: minderv1.Entity_ENTITY_ARTIFACTS,
		},
		{
			name:   "repository",
			input:  db.EntitiesRepository,
			output: minderv1.Entity_ENTITY_REPOSITORIES,
		},
		{
			name:   "build environments",
			input:  db.EntitiesBuildEnvironment,
			output: minderv1.Entity_ENTITY_BUILD_ENVIRONMENTS,
		},
		{
			name:   "release",
			input:  db.EntitiesRelease,
			output: minderv1.Entity_ENTITY_RELEASE,
		},
		{
			name:   "pipeline run",
			input:  db.EntitiesPipelineRun,
			output: minderv1.Entity_ENTITY_PIPELINE_RUN,
		},
		{
			name:   "task run",
			input:  db.EntitiesTaskRun,
			output: minderv1.Entity_ENTITY_TASK_RUN,
		},
		{
			name:   "build",
			input:  db.EntitiesBuild,
			output: minderv1.Entity_ENTITY_BUILD,
		},
		{
			name:   "default",
			input:  db.Entities("whatever"),
			output: minderv1.Entity_ENTITY_UNSPECIFIED,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := dbEntityToEntity(tt.input)
			require.Equal(t, tt.output, res)
		})
	}
}

func TestFromEvaluationHistoryRows(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	uuid1 := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	entityid1 := uuid.MustParse("00000000-0000-0000-0000-000000000011")
	uuid2 := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	entityid2 := uuid.MustParse("00000000-0000-0000-0000-000000000022")

	tests := []struct {
		name   string
		rows   []*history.OneEvalHistoryAndEntity
		checkf func(*testing.T, db.ListEvaluationHistoryRow, *minderv1.EvaluationHistory)
		err    bool
	}{
		{
			name: "empty",
			rows: []*history.OneEvalHistoryAndEntity{},
		},
		{
			name: "happy path",
			rows: []*history.OneEvalHistoryAndEntity{
				{
					EntityWithProperties: entmodels.NewEntityWithPropertiesFromInstance(
						entmodels.EntityInstance{
							ID:   entityid1,
							Type: minderv1.Entity_ENTITY_REPOSITORIES,
							Name: "mindersec/minder",
						}, nil),
					EvalHistoryRow: db.ListEvaluationHistoryRow{
						EvaluationID: uuid1,
						EvaluatedAt:  now,
						EntityType:   db.EntitiesRepository,
						EntityID:     entityid1,
						ProjectID:    uuid.New(),
						RuleType:     "rule_type",
						RuleName:     "rule_name",
						RuleSeverity: "unknown",
						ProfileName:  "profile_name",
					},
				},
			},
		},
		{
			name: "order preserved",
			rows: []*history.OneEvalHistoryAndEntity{
				{
					EntityWithProperties: entmodels.NewEntityWithPropertiesFromInstance(
						entmodels.EntityInstance{
							ID:   entityid1,
							Type: minderv1.Entity_ENTITY_REPOSITORIES,
							Name: "mindersec/minder",
						}, nil),
					EvalHistoryRow: db.ListEvaluationHistoryRow{
						EvaluationID: uuid1,
						EvaluatedAt:  now,
						EntityType:   db.EntitiesRepository,
						EntityID:     entityid1,
						ProjectID:    uuid.New(),
						RuleType:     "rule_type",
						RuleName:     "rule_name",
						RuleSeverity: "unknown",
						ProfileName:  "profile_name",
					},
				},
				{
					EntityWithProperties: entmodels.NewEntityWithPropertiesFromInstance(
						entmodels.EntityInstance{
							ID:   entityid2,
							Type: minderv1.Entity_ENTITY_REPOSITORIES,
							Name: "stacklok/frizbee",
						}, nil),
					EvalHistoryRow: db.ListEvaluationHistoryRow{
						EvaluationID: uuid2,
						EvaluatedAt:  now,
						EntityType:   db.EntitiesRepository,
						EntityID:     entityid2,
						ProjectID:    uuid.New(),
						RuleType:     "rule_type",
						RuleName:     "rule_name",
						RuleSeverity: "unknown",
						ProfileName:  "profile_name",
					},
				},
			},
		},
		{
			name: "optional alert",
			rows: []*history.OneEvalHistoryAndEntity{
				{
					EntityWithProperties: entmodels.NewEntityWithPropertiesFromInstance(
						entmodels.EntityInstance{
							ID:   entityid1,
							Type: minderv1.Entity_ENTITY_REPOSITORIES,
							Name: "mindersec/minder",
						}, nil),
					EvalHistoryRow: db.ListEvaluationHistoryRow{
						EvaluationID: uuid1,
						EvaluatedAt:  now,
						EntityType:   db.EntitiesRepository,
						EntityID:     entityid1,
						ProjectID:    uuid.New(),
						RuleType:     "rule_type",
						RuleName:     "rule_name",
						RuleSeverity: "unknown",
						ProfileName:  "profile_name",
						AlertStatus:  nullAlertStatusOK(),
						AlertDetails: nullStr("alert details"),
					},
				},
			},
		},
		{
			name: "optional remediation",
			rows: []*history.OneEvalHistoryAndEntity{
				{
					EntityWithProperties: entmodels.NewEntityWithPropertiesFromInstance(
						entmodels.EntityInstance{
							ID:   entityid1,
							Type: minderv1.Entity_ENTITY_REPOSITORIES,
							Name: "mindersec/minder",
						}, nil),
					EvalHistoryRow: db.ListEvaluationHistoryRow{
						EvaluationID:       uuid1,
						EvaluatedAt:        now,
						EntityType:         db.EntitiesRepository,
						EntityID:           entityid1,
						ProjectID:          uuid.New(),
						RuleType:           "rule_type",
						RuleName:           "rule_name",
						RuleSeverity:       "unknown",
						ProfileName:        "profile_name",
						RemediationStatus:  nullRemediationStatusTypesSuccess(),
						RemediationDetails: nullStr("remediation details"),
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, err := fromEvaluationHistoryRows(context.Background(), tt.rows)

			if tt.err {
				require.Error(t, err)
				require.Equal(t, nil, res)
				return
			}

			require.NoError(t, err)
			require.Equal(t, len(tt.rows), len(res))
			for i := 0; i < len(tt.rows); i++ {
				row := tt.rows[i]
				item := res[i]
				require.Equal(t, row.EvalHistoryRow.EvaluationID.String(), item.Id)
				require.Equal(t, row.EvalHistoryRow.EvaluatedAt, item.EvaluatedAt.AsTime())
				require.Equal(t, row.Entity.ID.String(), item.Entity.Id)
				require.Equal(t, row.Entity.Type, item.Entity.Type)
				require.Equal(t, row.EvalHistoryRow.RuleType, item.Rule.RuleType)
				require.Equal(t, row.EvalHistoryRow.RuleName, item.Rule.Name)
				sev, err := dbSeverityToSeverity(row.EvalHistoryRow.RuleSeverity)
				require.NoError(t, err)
				require.Equal(t, sev, item.Rule.Severity)
				require.Equal(t, row.EvalHistoryRow.ProfileName, item.Rule.Profile)

				require.Equal(t, row.EvalHistoryRow.AlertStatus.Valid, item.Alert != nil)
				if row.EvalHistoryRow.AlertStatus.Valid {
					require.Equal(t,
						string(row.EvalHistoryRow.AlertStatus.AlertStatusTypes),
						item.Alert.Status,
					)
					require.Equal(t,
						row.EvalHistoryRow.AlertDetails.String,
						item.Alert.Details,
					)
				}

				require.Equal(t, row.EvalHistoryRow.RemediationStatus.Valid, item.Remediation != nil)
				if row.EvalHistoryRow.RemediationStatus.Valid {
					require.Equal(t,
						string(row.EvalHistoryRow.RemediationStatus.RemediationStatusTypes),
						item.Remediation.Status,
					)
					require.Equal(t,
						string(row.EvalHistoryRow.RemediationDetails.String),
						item.Remediation.Details,
					)
				}

				// Verify that existing history rows do not set output
				require.Nil(t, item.Status.Output)
			}
		})
	}
}

func nullStr(s string) sql.NullString {
	return sql.NullString{
		String: s,
		Valid:  true,
	}
}

func nullAlertStatusOK() db.NullAlertStatusTypes {
	return db.NullAlertStatusTypes{
		AlertStatusTypes: db.AlertStatusTypesOn,
		Valid:            true,
	}
}

func nullRemediationStatusTypesSuccess() db.NullRemediationStatusTypes {
	return db.NullRemediationStatusTypes{
		RemediationStatusTypes: db.RemediationStatusTypesSuccess,
		Valid:                  true,
	}
}

func TestGetEvaluationHistoryIncludeOutputs(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	evalID := uuid.New()
	entityID := uuid.New()

	baseRow := db.GetEvaluationHistoryRow{
		EvaluationID:     evalID,
		EvaluatedAt:      time.Now().UTC(),
		EntityType:       db.EntitiesRepository,
		EntityID:         entityID,
		EntityName:       "mindersec/minder",
		ProjectID:        projectID,
		RuleType:         "rule_type",
		RuleName:         "rule_name",
		RuleSeverity:     db.SeverityUnknown,
		ProfileName:      "profile_name",
		EvaluationStatus: db.EvalStatusTypesSuccess,
	}

	tests := []struct {
		name         string
		outputErr    error
		outputRow    db.EvaluationOutput
		expectOutput *structpb.Value
	}{
		{
			name:         "include_outputs with sql.ErrNoRows",
			outputErr:    sql.ErrNoRows,
			expectOutput: nil,
		},
		{
			name:         "include_outputs with DB error returns evaluation without output",
			outputErr:    errors.New("db error"),
			expectOutput: nil,
		},
		{
			name:      "include_outputs with unreadable 401-digit number omits output",
			outputErr: nil,
			outputRow: db.EvaluationOutput{
				ID: evalID,
				Output: pqtype.NullRawMessage{
					RawMessage: json.RawMessage("1" + strings.Repeat("0", 400)),
					Valid:      true,
				},
			},
			expectOutput: nil,
		},
		{
			name:      "include_outputs with array output",
			outputErr: nil,
			outputRow: db.EvaluationOutput{
				ID: evalID,
				Output: pqtype.NullRawMessage{
					RawMessage: json.RawMessage(`[1,2,3]`),
					Valid:      true,
				},
			},
			expectOutput: func() *structpb.Value {
				v := &structpb.Value{}
				err := protojson.Unmarshal([]byte(`[1,2,3]`), v)
				require.NoError(t, err)
				return v
			}(),
		},
		{
			name:      "include_outputs with object output",
			outputErr: nil,
			outputRow: db.EvaluationOutput{
				ID: evalID,
				Output: pqtype.NullRawMessage{
					RawMessage: json.RawMessage(`{"a":{"b":"c"}}`),
					Valid:      true,
				},
			},
			expectOutput: func() *structpb.Value {
				v := &structpb.Value{}
				err := protojson.Unmarshal([]byte(`{"a":{"b":"c"}}`), v)
				require.NoError(t, err)
				return v
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)
			mockStore.EXPECT().
				GetEvaluationHistory(gomock.Any(), db.GetEvaluationHistoryParams{
					EvaluationID: evalID,
					ProjectID:    projectID,
				}).
				Return(baseRow, nil)
			mockStore.EXPECT().
				GetEvaluationOutput(gomock.Any(), evalID).
				Return(tt.outputRow, tt.outputErr)

			server := Server{store: mockStore}

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})

			resp, err := server.GetEvaluationHistory(ctx, &minderv1.GetEvaluationHistoryRequest{
				Id:             evalID.String(),
				IncludeOutputs: true,
			})

			require.NoError(t, err)
			require.NotNil(t, resp)
			require.NotNil(t, resp.Evaluation)
			require.NotNil(t, resp.Evaluation.Status)

			if tt.expectOutput == nil {
				require.Nil(t, resp.Evaluation.Status.Output)
			} else {
				require.NotNil(t, resp.Evaluation.Status.Output)
				require.True(t, protojson.Format(tt.expectOutput) == protojson.Format(resp.Evaluation.Status.Output),
					"expected output %s, got %s",
					protojson.Format(tt.expectOutput),
					protojson.Format(resp.Evaluation.Status.Output),
				)
			}

			_, err = protojson.Marshal(resp)
			require.NoError(t, err)
		})
	}
}

func TestFromEvaluationHistoryRowsWithOutput(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	evalID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	entityID := uuid.MustParse("00000000-0000-0000-0000-000000000011")

	outputJSON := json.RawMessage(`{"finding":"something_wrong","severity":"high"}`)
	expectedOutput := &structpb.Value{}
	require.NoError(t, protojson.Unmarshal(outputJSON, expectedOutput))

	unreadableNumberJSON := json.RawMessage("1" + strings.Repeat("0", 400))
	nestedUnreadableJSON := json.RawMessage(`{"finding":"ok","huge":1` + strings.Repeat("0", 400) + `}`)

	makeRow := func(id uuid.UUID, evalOutput pqtype.NullRawMessage) *history.OneEvalHistoryAndEntity {
		return &history.OneEvalHistoryAndEntity{
			EntityWithProperties: entmodels.NewEntityWithPropertiesFromInstance(
				entmodels.EntityInstance{
					ID:   entityID,
					Type: minderv1.Entity_ENTITY_REPOSITORIES,
					Name: "mindersec/minder",
				}, nil),
			EvalHistoryRow: db.ListEvaluationHistoryRow{
				EvaluationID: id,
				EvaluatedAt:  now,
				EntityType:   db.EntitiesRepository,
				EntityID:     entityID,
				ProjectID:    uuid.New(),
				RuleType:     "rule_type",
				RuleName:     "rule_name",
				RuleSeverity: "unknown",
				ProfileName:  "profile_name",
				EvalOutput:   evalOutput,
			},
		}
	}

	tests := []struct {
		name   string
		rows   []*history.OneEvalHistoryAndEntity
		expect []*structpb.Value
	}{
		{
			name: "output included",
			rows: []*history.OneEvalHistoryAndEntity{
				makeRow(evalID, pqtype.NullRawMessage{
					RawMessage: outputJSON,
					Valid:      true,
				}),
			},
			expect: []*structpb.Value{expectedOutput},
		},
		{
			name: "output null when not requested",
			rows: []*history.OneEvalHistoryAndEntity{
				makeRow(evalID, pqtype.NullRawMessage{
					Valid: false,
				}),
			},
			expect: []*structpb.Value{nil},
		},
		{
			name: "unreadable 401-digit number sets output to nil without breaking page encoding",
			rows: []*history.OneEvalHistoryAndEntity{
				makeRow(evalID, pqtype.NullRawMessage{
					RawMessage: unreadableNumberJSON,
					Valid:      true,
				}),
				makeRow(uuid.MustParse("00000000-0000-0000-0000-000000000002"), pqtype.NullRawMessage{
					RawMessage: outputJSON,
					Valid:      true,
				}),
			},
			expect: []*structpb.Value{nil, expectedOutput},
		},
		{
			name: "nested unreadable 401-digit number sets output to nil",
			rows: []*history.OneEvalHistoryAndEntity{
				makeRow(evalID, pqtype.NullRawMessage{
					RawMessage: nestedUnreadableJSON,
					Valid:      true,
				}),
			},
			expect: []*structpb.Value{nil},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, err := fromEvaluationHistoryRows(context.Background(), tt.rows)
			require.NoError(t, err)
			require.Len(t, res, len(tt.expect))

			for i, want := range tt.expect {
				if want == nil {
					require.Nil(t, res[i].Status.Output)
				} else {
					require.NotNil(t, res[i].Status.Output)
					require.True(t,
						protojson.Format(want) == protojson.Format(res[i].Status.Output),
						"expected output %s, got %s",
						protojson.Format(want),
						protojson.Format(res[i].Status.Output),
					)
				}
			}

			_, err = protojson.Marshal(&minderv1.ListEvaluationHistoryResponse{Data: res})
			require.NoError(t, err)
		})
	}
}

func TestListEvaluationResultsIncludeOutputs(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	profileID := uuid.New()
	entityID := uuid.New()
	ruleTypeID := uuid.New()

	outputJSON := json.RawMessage(`{"finding":"something_wrong"}`)
	expectedOutput := &structpb.Value{}
	require.NoError(t, protojson.Unmarshal(outputJSON, expectedOutput))

	tests := []struct {
		name           string
		includeOutputs bool
		evalOutput     pqtype.NullRawMessage
		expectOutput   bool
	}{
		{
			name:           "include_outputs=true returns output",
			includeOutputs: true,
			evalOutput:     pqtype.NullRawMessage{RawMessage: outputJSON, Valid: true},
			expectOutput:   true,
		},
		{
			name:           "include_outputs=false omits output",
			includeOutputs: false,
			evalOutput:     pqtype.NullRawMessage{Valid: false},
			expectOutput:   false,
		},
		{
			name:           "include_outputs=true with unreadable 401-digit number omits output",
			includeOutputs: true,
			evalOutput: pqtype.NullRawMessage{
				RawMessage: json.RawMessage("1" + strings.Repeat("0", 400)),
				Valid:      true,
			},
			expectOutput: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)
			mockProps := mockpropssvc.NewMockPropertiesService(ctrl)

			efp := entmodels.NewEntityWithPropertiesFromInstance(
				entmodels.EntityInstance{
					ID:   entityID,
					Type: minderv1.Entity_ENTITY_REPOSITORIES,
					Name: "mindersec/minder",
				}, nil)

			mockProps.EXPECT().
				EntityWithPropertiesByID(gomock.Any(), entityID, projectID, gomock.Any()).
				Return(efp, nil)
			mockProps.EXPECT().
				RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil)
			mockStore.EXPECT().
				GetProfileStatusByProject(gomock.Any(), projectID).
				Return([]db.GetProfileStatusByProjectRow{
					{ID: profileID, ProfileStatus: db.EvalStatusTypesSuccess},
				}, nil)
			mockStore.EXPECT().
				ListProfilesByProjectIDAndLabel(gomock.Any(), gomock.Any()).
				Return([]db.ListProfilesByProjectIDAndLabelRow{
					{Profile: db.Profile{ID: profileID, Name: "test-profile", UpdatedAt: time.Now()}},
				}, nil)
			mockStore.EXPECT().
				ListRuleEvaluationsByProfileId(gomock.Any(), db.ListRuleEvaluationsByProfileIdParams{
					ProfileID:      profileID,
					IncludeOutputs: tt.includeOutputs,
				}).
				Return([]db.ListRuleEvaluationsByProfileIdRow{
					{
						RuleEvaluationID:      uuid.New(),
						EntityType:            db.EntitiesRepository,
						EntityID:              entityID,
						EntityName:            "mindersec/minder",
						ProjectID:             projectID,
						RuleTypeID:            ruleTypeID,
						RuleName:              "my_rule",
						RuleTypeName:          "rule_type_a",
						RuleTypeReleasePhase:  db.ReleaseStatusAlpha,
						EvalStatus:            db.EvalStatusTypesFailure,
						EvalLastUpdated:       time.Now(),
						RemStatus:             db.RemediationStatusTypesSkipped,
						RemLastUpdated:        time.Now(),
						AlertStatus:           db.AlertStatusTypesOff,
						AlertLastUpdated:      time.Now(),
						RuleTypeSeverityValue: db.SeverityMedium,
						EvalOutput:            tt.evalOutput,
					},
				}, nil)

			server := Server{store: mockStore, props: mockProps}
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})

			resp, err := server.ListEvaluationResults(ctx, &minderv1.ListEvaluationResultsRequest{
				IncludeOutputs: tt.includeOutputs,
			})

			require.NoError(t, err)
			require.NotNil(t, resp)

			var gotOutput *structpb.Value
			for _, ent := range resp.Entities {
				for _, prof := range ent.Profiles {
					for _, res := range prof.Results {
						if res.Output != nil {
							gotOutput = res.Output
						}
					}
				}
			}

			if tt.expectOutput {
				require.NotNil(t, gotOutput)
				require.True(t,
					protojson.Format(expectedOutput) == protojson.Format(gotOutput),
					"expected output %s, got %s",
					protojson.Format(expectedOutput),
					protojson.Format(gotOutput),
				)
			} else {
				require.Nil(t, gotOutput)
			}

			_, err = protojson.Marshal(resp)
			require.NoError(t, err)
		})
	}
}

func TestListEvaluationHistoryIncludeOutputs(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	evalID := uuid.New()
	entityID := uuid.New()

	outputJSON := json.RawMessage(`{"finding":"detected_issue"}`)
	expectedOutput := &structpb.Value{}
	require.NoError(t, protojson.Unmarshal(outputJSON, expectedOutput))
	unreadableNumberJSON := json.RawMessage("1" + strings.Repeat("0", 400))

	now := time.Now().UTC()

	tests := []struct {
		name           string
		includeOutputs bool
		evalOutputs    []pqtype.NullRawMessage
		expectOutputs  []*structpb.Value
	}{
		{
			name:           "include_outputs=true returns output",
			includeOutputs: true,
			evalOutputs:    []pqtype.NullRawMessage{{RawMessage: outputJSON, Valid: true}},
			expectOutputs:  []*structpb.Value{expectedOutput},
		},
		{
			name:           "include_outputs=false omits output",
			includeOutputs: false,
			evalOutputs:    []pqtype.NullRawMessage{{Valid: false}},
			expectOutputs:  []*structpb.Value{nil},
		},
		{
			name:           "include_outputs=true with unreadable 401-digit number keeps page encodable",
			includeOutputs: true,
			evalOutputs: []pqtype.NullRawMessage{
				{RawMessage: unreadableNumberJSON, Valid: true},
				{RawMessage: outputJSON, Valid: true},
			},
			expectOutputs: []*structpb.Value{nil, expectedOutput},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)
			mockHist := mockhistory.NewMockEvaluationHistoryService(ctrl)

			efp := entmodels.NewEntityWithPropertiesFromInstance(
				entmodels.EntityInstance{
					ID:   entityID,
					Type: minderv1.Entity_ENTITY_REPOSITORIES,
					Name: "mindersec/minder",
				}, nil)

			mockStore.EXPECT().BeginTransaction().Return(nil, nil)
			mockStore.EXPECT().GetQuerierWithTransaction(gomock.Any()).Return(mockStore)
			mockStore.EXPECT().Rollback(gomock.Any()).Return(nil)
			mockStore.EXPECT().Commit(gomock.Any()).Return(nil)

			data := make([]*history.OneEvalHistoryAndEntity, len(tt.evalOutputs))
			for i, evalOutput := range tt.evalOutputs {
				rowEvalID := evalID
				if i > 0 {
					rowEvalID = uuid.New()
				}
				data[i] = &history.OneEvalHistoryAndEntity{
					EntityWithProperties: efp,
					EvalHistoryRow: db.ListEvaluationHistoryRow{
						EvaluationID:      rowEvalID,
						EvaluatedAt:       now,
						EntityType:        db.EntitiesRepository,
						EntityID:          entityID,
						ProjectID:         projectID,
						RuleType:          "rule_type",
						RuleName:          "rule_name",
						RuleSeverity:      "unknown",
						ProfileName:       "profile_name",
						EvaluationStatus:  db.EvalStatusTypesFailure,
						EvaluationDetails: "some details",
						EvalOutput:        evalOutput,
					},
				}
			}

			mockHist.EXPECT().
				ListEvaluationHistory(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), tt.includeOutputs).
				Return(&history.ListEvaluationHistoryResult{
					Data: data,
					Next: []byte("+1234567890"),
					Prev: []byte("-1234567890"),
				}, nil)

			server := Server{store: mockStore, history: mockHist}
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})

			resp, err := server.ListEvaluationHistory(ctx, &minderv1.ListEvaluationHistoryRequest{
				IncludeOutputs: tt.includeOutputs,
			})

			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Len(t, resp.Data, len(tt.expectOutputs))

			// Verify the whole page encodes cleanly with protojson (as grpc-gateway does).
			_, err = protojson.Marshal(resp)
			require.NoError(t, err)

			for i, want := range tt.expectOutputs {
				require.NotNil(t, resp.Data[i].Status)
				if want == nil {
					require.Nil(t, resp.Data[i].Status.Output)
				} else {
					require.NotNil(t, resp.Data[i].Status.Output)
					require.True(t,
						protojson.Format(want) == protojson.Format(resp.Data[i].Status.Output),
						"expected output %s, got %s",
						protojson.Format(want),
						protojson.Format(resp.Data[i].Status.Output),
					)
				}
			}
		})
	}
}

func TestListEvaluationHistoryCursorPageSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		cursor       *minderv1.Cursor
		expectedSize uint32
		expectedErr  bool
	}{
		{
			name:         "no cursor uses default size",
			cursor:       nil,
			expectedSize: defaultPageSize,
		},
		{
			name:         "cursor without size uses default size",
			cursor:       &minderv1.Cursor{Cursor: "KzEyMzQ1Njc4OTA="},
			expectedSize: defaultPageSize,
		},
		{
			name:         "cursor with size uses requested size",
			cursor:       &minderv1.Cursor{Cursor: "KzEyMzQ1Njc4OTA=", Size: 10},
			expectedSize: 10,
		},
		{
			name:        "cursor with size above max is rejected",
			cursor:      &minderv1.Cursor{Cursor: "KzEyMzQ1Njc4OTA=", Size: maxPageSize + 1},
			expectedErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)
			mockHist := mockhistory.NewMockEvaluationHistoryService(ctrl)

			if !tt.expectedErr {
				mockStore.EXPECT().BeginTransaction().Return(nil, nil)
				mockStore.EXPECT().GetQuerierWithTransaction(gomock.Any()).Return(mockStore)
				mockStore.EXPECT().Rollback(gomock.Any()).Return(nil)
				mockStore.EXPECT().Commit(gomock.Any()).Return(nil)

				mockHist.EXPECT().
					ListEvaluationHistory(gomock.Any(), gomock.Any(), gomock.Any(), tt.expectedSize, gomock.Any(), gomock.Any()).
					Return(&history.ListEvaluationHistoryResult{}, nil)
			}

			server := Server{store: mockStore, history: mockHist}
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: uuid.New()},
			})

			_, err := server.ListEvaluationHistory(ctx, &minderv1.ListEvaluationHistoryRequest{
				Cursor: tt.cursor,
			})
			if tt.expectedErr {
				require.Equal(t, codes.InvalidArgument, status.Code(err))
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestListEvaluationResultsEntityInfo(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	profileID := uuid.New()
	entityID := uuid.New()
	ruleTypeID := uuid.New()

	tests := []struct {
		name       string
		entityType db.Entities
		expectKeys []string
	}{
		{
			name:       "artifact entity info",
			entityType: db.EntitiesArtifact,
			expectKeys: []string{"artifact_name", "artifact_type", "entity_id", "entity_type", "provider", "artifact_id"},
		},
		{
			name:       "pull request entity info",
			entityType: db.EntitiesPullRequest,
			expectKeys: []string{"entity_id", "entity_type", "provider"}, // PR doesn't have specialized keys in getRuleEvalEntityInfo yet besides name
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)
			mockProps := mockpropssvc.NewMockPropertiesService(ctrl)

			var minderEntityType minderv1.Entity
			switch tt.entityType {
			case db.EntitiesArtifact:
				minderEntityType = minderv1.Entity_ENTITY_ARTIFACTS
			case db.EntitiesPullRequest:
				minderEntityType = minderv1.Entity_ENTITY_PULL_REQUESTS
			case db.EntitiesRepository, db.EntitiesBuildEnvironment, db.EntitiesRelease,
				db.EntitiesPipelineRun, db.EntitiesTaskRun, db.EntitiesBuild:
				minderEntityType = minderv1.Entity_ENTITY_REPOSITORIES
			}

			props := map[string]any{
				properties.PropertyName: "test-entity",
			}
			if tt.entityType == db.EntitiesArtifact {
				props[ghprop.ArtifactPropertyName] = "test-artifact"
				props[ghprop.ArtifactPropertyType] = "container"
			}

			psObj := properties.NewProperties(props)
			efp := entmodels.NewEntityWithPropertiesFromInstance(
				entmodels.EntityInstance{
					ID:   entityID,
					Type: minderEntityType,
					Name: "test-entity",
				}, psObj)

			mockProps.EXPECT().
				EntityWithPropertiesByID(gomock.Any(), entityID, projectID, gomock.Any()).
				Return(efp, nil)
			mockProps.EXPECT().
				RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil)
			mockStore.EXPECT().
				GetProfileStatusByProject(gomock.Any(), projectID).
				Return([]db.GetProfileStatusByProjectRow{
					{ID: profileID, ProfileStatus: db.EvalStatusTypesSuccess},
				}, nil)
			mockStore.EXPECT().
				ListProfilesByProjectIDAndLabel(gomock.Any(), gomock.Any()).
				Return([]db.ListProfilesByProjectIDAndLabelRow{
					{Profile: db.Profile{ID: profileID, Name: "test-profile", UpdatedAt: time.Now()}},
				}, nil)
			mockStore.EXPECT().
				ListRuleEvaluationsByProfileId(gomock.Any(), gomock.Any()).
				Return([]db.ListRuleEvaluationsByProfileIdRow{
					{
						RuleEvaluationID:      uuid.New(),
						EntityType:            tt.entityType,
						EntityID:              entityID,
						EntityName:            "test-entity",
						ProjectID:             projectID,
						RuleTypeID:            ruleTypeID,
						RuleName:              "my_rule",
						RuleTypeName:          "rule_type_a",
						RuleTypeReleasePhase:  db.ReleaseStatusAlpha,
						EvalStatus:            db.EvalStatusTypesFailure,
						EvalLastUpdated:       time.Now(),
						RemStatus:             db.RemediationStatusTypesSkipped,
						RemLastUpdated:        time.Now(),
						AlertStatus:           db.AlertStatusTypesOff,
						AlertLastUpdated:      time.Now(),
						RuleTypeSeverityValue: db.SeverityMedium,
						Provider:              "github",
					},
				}, nil)

			server := Server{store: mockStore, props: mockProps}
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})

			resp, err := server.ListEvaluationResults(ctx, &minderv1.ListEvaluationResultsRequest{})

			require.NoError(t, err)
			require.NotNil(t, resp)

			found := false
			for _, ent := range resp.Entities {
				for _, prof := range ent.Profiles {
					for _, res := range prof.Results {
						found = true
						for _, key := range tt.expectKeys {
							_, ok := res.EntityInfo[key]
							require.True(t, ok, "key %s not found in EntityInfo", key)
						}
					}
				}
			}
			require.True(t, found, "no results found in response")
		})
	}
}

func TestListEvaluationResultsNonGitHubRepoNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		repoName       string
		remMetadata    []byte
		expectedRemURL string
	}{
		{
			name:           "gitlab display name with space and no remediation metadata",
			repoName:       "my-group/My Project",
			remMetadata:    nil,
			expectedRemURL: "",
		},
		{
			name:           "gitlab display name with empty JSON remediation metadata",
			repoName:       "my-group/My Project",
			remMetadata:    []byte(`{}`),
			expectedRemURL: "",
		},
		{
			name:           "gitlab subgroup name with non-PR remediation metadata",
			repoName:       "my-group/sub-group/repo",
			remMetadata:    []byte(`{"issue_number": 7}`),
			expectedRemURL: "",
		},
		{
			name:           "non-slug repo name with pr_number keeps status and leaves URL empty",
			repoName:       "my-group/My Project",
			remMetadata:    []byte(`{"pr_number": 42}`),
			expectedRemURL: "",
		},
		{
			name:           "corrupt remediation metadata keeps status and leaves URL empty",
			repoName:       "mindersec/minder",
			remMetadata:    []byte(`{not-valid-json`),
			expectedRemURL: "",
		},
		{
			name:           "valid github slug with pr_number populates remediation URL",
			repoName:       "mindersec/minder",
			remMetadata:    []byte(`{"pr_number": 42}`),
			expectedRemURL: "https://github.com/mindersec/minder/pull/42",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			projectID := uuid.New()
			profileID := uuid.New()
			entityID := uuid.New()
			ruleTypeID := uuid.New()

			mockStore := mockdb.NewMockStore(ctrl)
			mockProps := mockpropssvc.NewMockPropertiesService(ctrl)

			psObj := properties.NewProperties(map[string]any{
				properties.PropertyName: tt.repoName,
			})
			efp := entmodels.NewEntityWithPropertiesFromInstance(
				entmodels.EntityInstance{
					ID:   entityID,
					Type: minderv1.Entity_ENTITY_REPOSITORIES,
					Name: tt.repoName,
				}, psObj)

			mockProps.EXPECT().
				EntityWithPropertiesByID(gomock.Any(), entityID, projectID, gomock.Any()).
				Return(efp, nil)
			mockProps.EXPECT().
				RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil)
			mockStore.EXPECT().
				GetProfileStatusByProject(gomock.Any(), projectID).
				Return([]db.GetProfileStatusByProjectRow{
					{ID: profileID, ProfileStatus: db.EvalStatusTypesFailure},
				}, nil)
			mockStore.EXPECT().
				ListProfilesByProjectIDAndLabel(gomock.Any(), gomock.Any()).
				Return([]db.ListProfilesByProjectIDAndLabelRow{
					{Profile: db.Profile{ID: profileID, Name: "test-profile", UpdatedAt: time.Now()}},
				}, nil)
			mockStore.EXPECT().
				ListRuleEvaluationsByProfileId(gomock.Any(), gomock.Any()).
				Return([]db.ListRuleEvaluationsByProfileIdRow{
					{
						RuleEvaluationID:      uuid.New(),
						EntityType:            db.EntitiesRepository,
						EntityID:              entityID,
						EntityName:            tt.repoName,
						ProjectID:             projectID,
						RuleTypeID:            ruleTypeID,
						RuleName:              "my_rule",
						RuleTypeName:          "rule_type_a",
						RuleTypeReleasePhase:  db.ReleaseStatusAlpha,
						EvalStatus:            db.EvalStatusTypesFailure,
						EvalLastUpdated:       time.Now(),
						RemStatus:             db.RemediationStatusTypesSkipped,
						RemLastUpdated:        time.Now(),
						RemMetadata:           tt.remMetadata,
						AlertStatus:           db.AlertStatusTypesOff,
						AlertLastUpdated:      time.Now(),
						RuleTypeSeverityValue: db.SeverityMedium,
						Provider:              "gitlab",
					},
				}, nil)

			server := Server{store: mockStore, props: mockProps}
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})

			resp, err := server.ListEvaluationResults(ctx, &minderv1.ListEvaluationResultsRequest{})

			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Len(t, resp.Entities, 1, "entity evaluation status must not be dropped")
			require.Len(t, resp.Entities[0].Profiles, 1)
			require.Len(t, resp.Entities[0].Profiles[0].Results, 1)

			got := resp.Entities[0].Profiles[0].Results[0]
			require.Equal(t, "rule_type_a", got.RuleTypeName)
			require.Equal(t, string(db.EvalStatusTypesFailure), got.Status)
			require.Equal(t, tt.expectedRemURL, got.RemediationUrl)
		})
	}
}

func TestEvalOutputsUnreadablePostgresGateway(t *testing.T) {
	t.Parallel()

	dbStore, cancelFunc, err := embedded.GetFakeStore()
	if cancelFunc != nil {
		t.Cleanup(cancelFunc)
	}
	require.NoError(t, err, "creating embedded Postgres store")

	ctx := context.Background()

	proj, err := dbStore.CreateProject(ctx, db.CreateProjectParams{
		Name:     "eval-output-e2e-project",
		Metadata: json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	prov, err := dbStore.CreateProvider(ctx, db.CreateProviderParams{
		Name:       "github-e2e",
		ProjectID:  proj.ID,
		Class:      db.ProviderClassGithub,
		Implements: []db.ProviderType{db.ProviderTypeGithub, db.ProviderTypeGit},
		AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
		Definition: json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	entity, err := dbStore.CreateEntityWithID(ctx, db.CreateEntityWithIDParams{
		ID:         uuid.New(),
		Name:       "mindersec/minder",
		ProjectID:  proj.ID,
		ProviderID: prov.ID,
		EntityType: db.EntitiesRepository,
	})
	require.NoError(t, err)

	propsService := propSvc.NewPropertiesService(dbStore)
	err = propsService.SaveAllProperties(ctx, entity.ID, properties.NewProperties(map[string]any{
		properties.PropertyName:       "mindersec/minder",
		properties.PropertyUpstreamID: "12345",
	}), nil)
	require.NoError(t, err)

	prof, err := dbStore.CreateProfile(ctx, db.CreateProfileParams{
		Name:      "eval-output-profile",
		ProjectID: proj.ID,
		Alert:     db.NullActionType{ActionType: db.ActionTypeOff, Valid: true},
		Remediate: db.NullActionType{ActionType: db.ActionTypeOff, Valid: true},
	})
	require.NoError(t, err)

	rt, err := dbStore.CreateRuleType(ctx, db.CreateRuleTypeParams{
		Name:          "eval_output_rule_type",
		ProjectID:     proj.ID,
		Description:   "rule type for unreadable output regression test",
		Guidance:      "fix it",
		Definition:    json.RawMessage(`{"in_entity":"repository","ruleSchema":{}}`),
		SeverityValue: db.SeverityMedium,
		ReleasePhase:  db.ReleaseStatusAlpha,
	})
	require.NoError(t, err)

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockProvMgr := mockpm.NewMockProviderManager(ctrl)
	mockProvMgr.EXPECT().InstantiateFromID(gomock.Any(), prov.ID).Return(nil, nil).AnyTimes()

	histSvc := history.NewEvaluationHistoryService(mockProvMgr)

	storeEval := func(ruleName string, output any) uuid.UUID {
		t.Helper()
		riID, upsertErr := dbStore.UpsertRuleInstance(ctx, db.UpsertRuleInstanceParams{
			ProjectID:  proj.ID,
			ProfileID:  prof.ID,
			RuleTypeID: rt.ID,
			Name:       ruleName,
			EntityType: db.EntitiesRepository,
			Def:        json.RawMessage(`{}`),
			Params:     json.RawMessage(`{}`),
		})
		require.NoError(t, upsertErr)

		var evalID uuid.UUID
		txErr := dbStore.WithTransactionErr(func(qtx db.ExtendQuerier) error {
			var storeErr error
			evalID, storeErr = histSvc.StoreEvaluationStatus(
				ctx,
				qtx,
				riID,
				prof.ID,
				db.EntitiesRepository,
				entity.ID,
				errors.New("rule failed"),
				json.RawMessage(`{}`),
				output,
			)
			if storeErr != nil {
				return storeErr
			}
			if remErr := qtx.InsertRemediationEvent(ctx, db.InsertRemediationEventParams{
				EvaluationID: evalID,
				Status:       db.RemediationStatusTypesSkipped,
				Details:      "",
				Metadata:     json.RawMessage(`{}`),
			}); remErr != nil {
				return remErr
			}
			return qtx.InsertAlertEvent(ctx, db.InsertAlertEventParams{
				EvaluationID: evalID,
				Status:       db.AlertStatusTypesOff,
				Details:      "",
				Metadata:     json.RawMessage(`{}`),
			})
		})
		require.NoError(t, txErr)
		return evalID
	}

	badEvalID := storeEval("rule_bad_top_level_output", json.Number("1e400"))
	nestedBadEvalID := storeEval("rule_bad_nested_output", map[string]any{
		"finding": "ok",
		"huge":    json.Number("1e400"),
	})
	goodEvalID := storeEval("rule_good_output", map[string]any{
		"finding": "detected_issue",
	})

	// Confirm PostgreSQL JSONB expanded 1e400 into a 401-digit number on disk.
	storedBad, err := dbStore.GetEvaluationOutput(ctx, badEvalID)
	require.NoError(t, err)
	require.True(t, storedBad.Output.Valid)
	require.Equal(t, "1"+strings.Repeat("0", 400), string(storedBad.Output.RawMessage))

	server := &Server{
		store:           dbStore,
		history:         histSvc,
		props:           propsService,
		providerManager: mockProvMgr,
	}

	gwmux := runtime.NewServeMux()
	require.NoError(t, minderv1.RegisterEvalResultsServiceHandlerServer(ctx, gwmux, server))

	reqCtx := engcontext.WithEntityContext(ctx, &engcontext.EntityContext{
		Project: engcontext.Project{ID: proj.ID},
	})

	doGet := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(reqCtx)
		rec := httptest.NewRecorder()
		gwmux.ServeHTTP(rec, req)
		return rec
	}

	expectedGood := &structpb.Value{}
	require.NoError(t, protojson.Unmarshal([]byte(`{"finding":"detected_issue"}`), expectedGood))

	// 1. grpc-gateway HTTP/JSON + direct RPC ListEvaluationHistory must keep the whole page encodable.
	listRec := doGet("/api/v1/history?include_outputs=true")
	require.Equal(t, http.StatusOK, listRec.Code, "body: %s", listRec.Body.String())

	var listResp minderv1.ListEvaluationHistoryResponse
	require.NoError(t, protojson.Unmarshal(listRec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data, 3)

	byEvalID := make(map[string]*minderv1.EvaluationHistory, len(listResp.Data))
	for _, item := range listResp.Data {
		byEvalID[item.GetId()] = item
	}
	require.Contains(t, byEvalID, badEvalID.String())
	require.Contains(t, byEvalID, nestedBadEvalID.String())
	require.Contains(t, byEvalID, goodEvalID.String())
	// grpc-gateway's default JSONPb marshaler emits unpopulated message fields as JSON null,
	// which protojson decodes back as Value_NullValue (AsInterface() == nil).
	require.Nil(t, byEvalID[badEvalID.String()].GetStatus().GetOutput().AsInterface())
	require.Nil(t, byEvalID[nestedBadEvalID.String()].GetStatus().GetOutput().AsInterface())
	require.NotNil(t, byEvalID[goodEvalID.String()].GetStatus().GetOutput())
	require.Equal(t,
		protojson.Format(expectedGood),
		protojson.Format(byEvalID[goodEvalID.String()].GetStatus().GetOutput()),
	)

	directListResp, err := server.ListEvaluationHistory(reqCtx, &minderv1.ListEvaluationHistoryRequest{
		IncludeOutputs: true,
	})
	require.NoError(t, err)
	require.Len(t, directListResp.GetData(), 3)
	for _, item := range directListResp.GetData() {
		switch item.GetId() {
		case badEvalID.String(), nestedBadEvalID.String():
			require.Nil(t, item.GetStatus().GetOutput())
		case goodEvalID.String():
			require.NotNil(t, item.GetStatus().GetOutput())
		}
	}

	// 2. GetEvaluationHistory over grpc-gateway HTTP/JSON returns null for unreadable outputs and value for valid output.
	getBadRec := doGet("/api/v1/history/" + badEvalID.String() + "?include_outputs=true")
	require.Equal(t, http.StatusOK, getBadRec.Code, "body: %s", getBadRec.Body.String())
	var getBadResp minderv1.GetEvaluationHistoryResponse
	require.NoError(t, protojson.Unmarshal(getBadRec.Body.Bytes(), &getBadResp))
	require.Nil(t, getBadResp.GetEvaluation().GetStatus().GetOutput().AsInterface())

	getGoodRec := doGet("/api/v1/history/" + goodEvalID.String() + "?include_outputs=true")
	require.Equal(t, http.StatusOK, getGoodRec.Code, "body: %s", getGoodRec.Body.String())
	var getGoodResp minderv1.GetEvaluationHistoryResponse
	require.NoError(t, protojson.Unmarshal(getGoodRec.Body.Bytes(), &getGoodResp))
	require.NotNil(t, getGoodResp.GetEvaluation().GetStatus().GetOutput())
	require.Equal(t,
		protojson.Format(expectedGood),
		protojson.Format(getGoodResp.GetEvaluation().GetStatus().GetOutput()),
	)

	// 3. ListEvaluationResults over grpc-gateway HTTP/JSON encodes all 3 results cleanly.
	resultsRec := doGet("/api/v1/results?include_outputs=true")
	require.Equal(t, http.StatusOK, resultsRec.Code, "body: %s", resultsRec.Body.String())
	var resultsResp minderv1.ListEvaluationResultsResponse
	require.NoError(t, protojson.Unmarshal(resultsRec.Body.Bytes(), &resultsResp))

	resultsByEvalID := make(map[string]*minderv1.RuleEvaluationStatus)
	for _, ent := range resultsResp.GetEntities() {
		for _, p := range ent.GetProfiles() {
			for _, r := range p.GetResults() {
				resultsByEvalID[r.GetRuleEvaluationId()] = r
			}
		}
	}
	require.Len(t, resultsByEvalID, 3)
	require.Nil(t, resultsByEvalID[badEvalID.String()].GetOutput().AsInterface())
	require.Nil(t, resultsByEvalID[nestedBadEvalID.String()].GetOutput().AsInterface())
	require.NotNil(t, resultsByEvalID[goodEvalID.String()].GetOutput())
	require.Equal(t,
		protojson.Format(expectedGood),
		protojson.Format(resultsByEvalID[goodEvalID.String()].GetOutput()),
	)
}
