// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package security_advisory provides necessary interfaces and implementations for
// creating alerts of type security advisory.

package security_advisory

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	pbinternal "github.com/mindersec/minder/internal/proto"
	mockghclient "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/profiles/models"
)

var TestActionTypeValid interfaces.ActionType = "alert-test"

func expectRepository(client *mockghclient.MockGitHub, private bool) {
	client.EXPECT().GetRepository(gomock.Any(), "owner", "repo").
		Return(&github.Repository{Private: &private}, nil)
}

func TestSecurityAdvisoryAlert(t *testing.T) {
	t.Parallel()

	saID := "123"

	closeSAMockSetup := func(closeErr error) func(*mockghclient.MockGitHub) {
		return func(mockGitHub *mockghclient.MockGitHub) {
			mockGitHub.EXPECT().
				CloseSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), "GHSA-xxxx").
				Return(closeErr)
		}
	}

	tests := []struct {
		name             string
		actionType       interfaces.ActionType
		cmd              interfaces.ActionCmd
		metadata         json.RawMessage
		mockSetup        func(*mockghclient.MockGitHub)
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:       "create a security advisory",
			actionType: TestActionTypeValid,
			cmd:        interfaces.ActionCmdOn,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
				expectRepository(mockGitHub, false)
				mockGitHub.EXPECT().
					CreateSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), pb.Severity_VALUE_HIGH.String(),
						gomock.Any(), gomock.Any(), gomock.Any()).
					Return(saID, nil)
			},
			expectedErr:      nil,
			expectedMetadata: json.RawMessage(fmt.Sprintf(`{"ghsa_id":"%s"}`, saID)),
		},
		{
			name:       "error from provider creating security advisory",
			actionType: TestActionTypeValid,
			cmd:        interfaces.ActionCmdOn,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
				expectRepository(mockGitHub, false)
				mockGitHub.EXPECT().
					CreateSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), pb.Severity_VALUE_HIGH.String(),
						gomock.Any(), gomock.Any(), gomock.Any()).
					Return("", fmt.Errorf("failed to create security advisory"))
			},
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:             "turn_on keeps an advisory whose close failed",
			actionType:       TestActionTypeValid,
			cmd:              interfaces.ActionCmdOn,
			metadata:         json.RawMessage(`{"ghsa_id":"GHSA-xxxx","close_attempts":2}`),
			mockSetup:        func(*mockghclient.MockGitHub) {},
			expectedMetadata: json.RawMessage(`{"ghsa_id":"GHSA-xxxx"}`),
		},
		{
			name:             "close fails, GHSA_ID is kept for a retry",
			actionType:       TestActionTypeValid,
			cmd:              interfaces.ActionCmdOff,
			metadata:         json.RawMessage(`{"ghsa_id":"GHSA-xxxx"}`),
			mockSetup:        closeSAMockSetup(fmt.Errorf("%w: 502 Bad Gateway", enginerr.ErrServerError)),
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: json.RawMessage(`{"ghsa_id":"GHSA-xxxx","close_attempts":1}`),
		},
		{
			name:        "close keeps failing, GHSA_ID is dropped after the last attempt",
			actionType:  TestActionTypeValid,
			cmd:         interfaces.ActionCmdOff,
			metadata:    json.RawMessage(`{"ghsa_id":"GHSA-xxxx","close_attempts":4}`),
			mockSetup:   closeSAMockSetup(fmt.Errorf("%w: 502 Bad Gateway", enginerr.ErrServerError)),
			expectedErr: enginerr.ErrActionFailed,
		},
		{
			name:        "close is rejected, GHSA_ID is dropped",
			actionType:  TestActionTypeValid,
			cmd:         interfaces.ActionCmdOff,
			metadata:    json.RawMessage(`{"ghsa_id":"GHSA-xxxx"}`),
			mockSetup:   closeSAMockSetup(fmt.Errorf("%w: 422 Unprocessable Entity", enginerr.ErrValidateOrSpammed)),
			expectedErr: enginerr.ErrActionFailed,
		},
		{
			name:        "advisory no longer exists",
			actionType:  TestActionTypeValid,
			cmd:         interfaces.ActionCmdOff,
			metadata:    json.RawMessage(`{"ghsa_id":"GHSA-xxxx"}`),
			mockSetup:   closeSAMockSetup(fmt.Errorf("%w: 404 Not Found", enginerr.ErrNotFound)),
			expectedErr: enginerr.ErrActionTurnedOff,
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() {
				ctrl.Finish()
			})

			ruleType := pb.RuleType{
				Name:                "rule_type_1",
				ShortFailureMessage: "This is a failure message",
				Def: &pb.RuleType_Definition{
					Alert:     &pb.RuleType_Definition_Alert{},
					Remediate: &pb.RuleType_Definition_Remediate{},
				},
			}
			saCfg := pb.RuleType_Definition_Alert_AlertTypeSA{
				Severity: pb.Severity_VALUE_HIGH.String(),
			}

			mockClient := mockghclient.NewMockGitHub(ctrl)
			tt.mockSetup(mockClient)

			saAlert, err := NewSecurityAdvisoryAlert(
				tt.actionType, &ruleType, &saCfg, mockClient, models.ActionOptOn)
			require.NoError(t, err)
			require.NotNil(t, saAlert)

			evalParams := &interfaces.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{},
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{},
			}

			var metadata *json.RawMessage
			if tt.metadata != nil {
				metadata = &tt.metadata
			}

			retMeta, err := saAlert.Do(
				context.Background(),
				tt.cmd,
				&pbinternal.PullRequest{RepoOwner: "owner", RepoName: "repo"},
				evalParams,
				metadata,
			)
			require.ErrorIs(t, err, tt.expectedErr, "expected error")
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

func TestSecurityAdvisoryAlertDryRun(t *testing.T) {
	t.Parallel()

	storedMetadata := json.RawMessage(`{"ghsa_id":"GHSA-xxxx-yyyy-zzzz"}`)
	emptyMetadata := json.RawMessage(`{}`)

	tests := []struct {
		name             string
		cmd              interfaces.ActionCmd
		prevStatus       db.AlertStatusTypes
		prevMetadata     json.RawMessage
		mockSetup        func(*mockghclient.MockGitHub)
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:         "turn_off with a stored GHSA ID keeps the previous status and metadata",
			cmd:          interfaces.ActionCmdOff,
			prevStatus:   db.AlertStatusTypesOn,
			prevMetadata: storedMetadata,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
		{
			name:         "turn_off with a stored GHSA ID keeps a previous error status",
			cmd:          interfaces.ActionCmdOff,
			prevStatus:   db.AlertStatusTypesError,
			prevMetadata: storedMetadata,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "turn_off without a GHSA ID turns the alert off",
			cmd:              interfaces.ActionCmdOff,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     emptyMetadata,
			mockSetup:        func(*mockghclient.MockGitHub) {},
			expectedErr:      enginerr.ErrActionTurnedOff,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:         "turn_on only logs the request",
			cmd:          interfaces.ActionCmdOn,
			prevStatus:   db.AlertStatusTypesOff,
			prevMetadata: emptyMetadata,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/").Times(2)
				expectRepository(mockGitHub, false)
			},
			expectedErr:      nil,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:             "turn_on with a stored GHSA ID keeps the previous status and metadata",
			cmd:              interfaces.ActionCmdOn,
			prevStatus:       db.AlertStatusTypesError,
			prevMetadata:     storedMetadata,
			mockSetup:        func(*mockghclient.MockGitHub) {},
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "do_nothing keeps the previous status and metadata",
			cmd:              interfaces.ActionCmdDoNothing,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     storedMetadata,
			mockSetup:        func(*mockghclient.MockGitHub) {},
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() {
				ctrl.Finish()
			})

			ruleType := pb.RuleType{
				Name:                "rule_type_1",
				ShortFailureMessage: "This is a failure message",
				Def: &pb.RuleType_Definition{
					Alert:     &pb.RuleType_Definition_Alert{},
					Remediate: &pb.RuleType_Definition_Remediate{},
				},
			}
			saCfg := pb.RuleType_Definition_Alert_AlertTypeSA{
				Severity: pb.Severity_VALUE_HIGH.String(),
			}

			// Any call not set up here, such as CloseSecurityAdvisory, fails the test.
			mockClient := mockghclient.NewMockGitHub(ctrl)
			tt.mockSetup(mockClient)

			saAlert, err := NewSecurityAdvisoryAlert(
				TestActionTypeValid, &ruleType, &saCfg, mockClient, models.ActionOptDryRun)
			require.NoError(t, err)

			evalParams := &interfaces.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{
					AlertStatus:   tt.prevStatus,
					AlertMetadata: tt.prevMetadata,
				},
				Profile: &models.ProfileAggregate{},
				Rule:    &models.RuleInstance{},
			}

			retMeta, err := saAlert.Do(
				context.Background(),
				tt.cmd,
				&pbinternal.PullRequest{RepoOwner: "owner", RepoName: "repo"},
				evalParams,
				&tt.prevMetadata,
			)
			require.ErrorIs(t, err, tt.expectedErr, "expected error")
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

func TestGetSeverityString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		saCfg    *pb.RuleType_Definition_Alert_AlertTypeSA
		ruleType *pb.RuleType
		want     string
	}{
		{
			name:     "saCfg info normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "info"},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_HIGH}},
			want:     "low",
		},
		{
			name:     "saCfg unknown normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "unknown"},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_HIGH}},
			want:     "low",
		},
		{
			name:     "saCfg explicit valid severity overrides ruleType",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "critical"},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_LOW}},
			want:     "critical",
		},
		{
			name:     "empty saCfg falls back to ruleType severity",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_MEDIUM}},
			want:     "medium",
		},
		{
			name:     "empty saCfg and ruleType info normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_INFO}},
			want:     "low",
		},
		{
			name:     "empty saCfg and ruleType unknown normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_UNKNOWN}},
			want:     "low",
		},
		{
			name:     "empty saCfg and ruleType unspecified normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_UNSPECIFIED}},
			want:     "low",
		},
		{
			name:     "nil saCfg and nil ruleType severity normalize to low",
			saCfg:    nil,
			ruleType: &pb.RuleType{},
			want:     "low",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := &Alert{
				saCfg:    tt.saCfg,
				ruleType: tt.ruleType,
			}
			require.Equal(t, tt.want, a.getSeverityString())
		})
	}
}

func TestSecurityAdvisoryAlertPrivateRepository(t *testing.T) {
	t.Parallel()

	const (
		dotCom = "https://api.github.com/"
		ghes   = "https://ghe.example.com/api/v3/"
	)
	privateRepo := &pb.Repository{Owner: "owner", Name: "repo", IsPrivate: true}
	pr := &pbinternal.PullRequest{RepoOwner: "owner", RepoName: "repo"}
	expectPrivate := func(client *mockghclient.MockGitHub) {
		expectRepository(client, true)
	}
	expectCreate := func(mockGitHub *mockghclient.MockGitHub) {
		mockGitHub.EXPECT().
			CreateSecurityAdvisory(gomock.Any(), "owner", "repo", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return("GHSA-new", nil)
	}

	tests := []struct {
		name        string
		setting     models.ActionOpt
		cmd         interfaces.ActionCmd
		entity      protoreflect.ProtoMessage
		baseURL     string
		metadata    json.RawMessage
		mockSetup   func(*mockghclient.MockGitHub)
		wantErr     error
		wantStatus  db.AlertStatusTypes
		wantErrText string
	}{
		{
			name:        "private repository on GitHub.com is not available",
			setting:     models.ActionOptOn,
			cmd:         interfaces.ActionCmdOn,
			entity:      privateRepo,
			baseURL:     dotCom,
			wantErr:     enginerr.ErrActionNotAvailable,
			wantStatus:  db.AlertStatusTypesNotAvailable,
			wantErrText: "private repositories",
		},
		{
			name:        "private repository on GitHub.com in dry run is not available",
			setting:     models.ActionOptDryRun,
			cmd:         interfaces.ActionCmdOn,
			entity:      privateRepo,
			baseURL:     dotCom,
			wantErr:     enginerr.ErrActionNotAvailable,
			wantStatus:  db.AlertStatusTypesNotAvailable,
			wantErrText: "private repositories",
		},
		{
			name:        "pull request in a private repository",
			entity:      pr,
			setting:     models.ActionOptOn,
			cmd:         interfaces.ActionCmdOn,
			baseURL:     dotCom,
			mockSetup:   expectPrivate,
			wantErr:     enginerr.ErrActionNotAvailable,
			wantStatus:  db.AlertStatusTypesNotAvailable,
			wantErrText: "private repositories",
		},
		{
			name:        "public artifact in a private repository in dry run",
			entity:      &pb.Artifact{Owner: "owner", Repository: "repo", Visibility: "public"},
			setting:     models.ActionOptDryRun,
			cmd:         interfaces.ActionCmdOn,
			baseURL:     dotCom,
			mockSetup:   expectPrivate,
			wantErr:     enginerr.ErrActionNotAvailable,
			wantStatus:  db.AlertStatusTypesNotAvailable,
			wantErrText: "private repositories",
		},
		{
			name:    "private artifact in a public repository",
			entity:  &pb.Artifact{Owner: "owner", Repository: "repo", Visibility: "private"},
			setting: models.ActionOptOn,
			cmd:     interfaces.ActionCmdOn,
			baseURL: dotCom,
			mockSetup: func(client *mockghclient.MockGitHub) {
				expectRepository(client, false)
				expectCreate(client)
			},
			wantStatus: db.AlertStatusTypesOn,
		},
		{
			name:    "repository lookup failure does not imply a private repository",
			entity:  pr,
			setting: models.ActionOptOn,
			cmd:     interfaces.ActionCmdOn,
			baseURL: dotCom,
			mockSetup: func(client *mockghclient.MockGitHub) {
				client.EXPECT().GetRepository(gomock.Any(), "owner", "repo").Return(nil, enginerr.ErrNotFound)
			},
			wantErr:    enginerr.ErrNotFound,
			wantStatus: db.AlertStatusTypesError,
		},
		{
			name:    "repository response without visibility",
			entity:  pr,
			setting: models.ActionOptOn,
			cmd:     interfaces.ActionCmdOn,
			baseURL: dotCom,
			mockSetup: func(client *mockghclient.MockGitHub) {
				client.EXPECT().GetRepository(gomock.Any(), "owner", "repo").Return(&github.Repository{}, nil)
			},
			wantErr:    enginerr.ErrActionFailed,
			wantStatus: db.AlertStatusTypesError,
		},
		{
			name:       "artifact without a repository",
			entity:     &pb.Artifact{Owner: "owner"},
			setting:    models.ActionOptOn,
			cmd:        interfaces.ActionCmdOn,
			baseURL:    dotCom,
			wantErr:    enginerr.ErrActionFailed,
			wantStatus: db.AlertStatusTypesError,
		},
		{
			name:       "pull request on GitHub Enterprise Server skips the lookup",
			entity:     pr,
			setting:    models.ActionOptOn,
			cmd:        interfaces.ActionCmdOn,
			baseURL:    ghes,
			mockSetup:  expectCreate,
			wantStatus: db.AlertStatusTypesOn,
		},
		{
			name:       "existing advisory on a pull request skips the lookup",
			entity:     pr,
			setting:    models.ActionOptOn,
			cmd:        interfaces.ActionCmdOn,
			baseURL:    dotCom,
			metadata:   json.RawMessage(`{"ghsa_id":"GHSA-old"}`),
			wantStatus: db.AlertStatusTypesOn,
		},
		{
			name:       "existing advisory on a private repository is retained",
			entity:     privateRepo,
			setting:    models.ActionOptOn,
			cmd:        interfaces.ActionCmdOn,
			baseURL:    dotCom,
			metadata:   json.RawMessage(`{"ghsa_id":"GHSA-old"}`),
			wantStatus: db.AlertStatusTypesOn,
		},
		{
			name:       "public repository on GitHub.com still opens an advisory",
			entity:     &pb.Repository{Owner: "owner", Name: "repo"},
			setting:    models.ActionOptOn,
			cmd:        interfaces.ActionCmdOn,
			baseURL:    dotCom,
			mockSetup:  expectCreate,
			wantStatus: db.AlertStatusTypesOn,
		},
		{
			name:       "private repository on GitHub Enterprise Server still opens an advisory",
			setting:    models.ActionOptOn,
			cmd:        interfaces.ActionCmdOn,
			entity:     privateRepo,
			baseURL:    ghes,
			mockSetup:  expectCreate,
			wantStatus: db.AlertStatusTypesOn,
		},
		{
			name:     "an advisory opened earlier on a private repository is still closed",
			setting:  models.ActionOptOn,
			cmd:      interfaces.ActionCmdOff,
			entity:   privateRepo,
			baseURL:  dotCom,
			metadata: json.RawMessage(`{"ghsa_id":"GHSA-old"}`),
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().CloseSecurityAdvisory(gomock.Any(), "owner", "repo", "GHSA-old").Return(nil)
			},
			wantErr:    enginerr.ErrActionTurnedOff,
			wantStatus: db.AlertStatusTypesOff,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mockghclient.NewMockGitHub(ctrl)
			mockClient.EXPECT().GetBaseURL().Return(tt.baseURL).AnyTimes()
			if tt.mockSetup != nil {
				tt.mockSetup(mockClient)
			}

			ruleType := pb.RuleType{
				Name: "rule_type_1",
				Def:  &pb.RuleType_Definition{Alert: &pb.RuleType_Definition_Alert{}},
			}
			saCfg := pb.RuleType_Definition_Alert_AlertTypeSA{Severity: pb.Severity_VALUE_HIGH.String()}
			saAlert, err := NewSecurityAdvisoryAlert(TestActionTypeValid, &ruleType, &saCfg, mockClient, tt.setting)
			require.NoError(t, err)

			var metadata *json.RawMessage
			if tt.metadata != nil {
				metadata = &tt.metadata
			}
			gotMetadata, err := saAlert.Do(t.Context(), tt.cmd, tt.entity, &interfaces.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{},
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{},
			}, metadata)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			if tt.wantErrText != "" {
				require.ErrorContains(t, err, tt.wantErrText)
				var unavailable *enginerr.ActionNotAvailableError
				require.ErrorAs(t, err, &unavailable)
				require.Contains(t, unavailable.Reason, tt.wantErrText)
				require.Contains(t, unavailable.Reason, "https://github.blog/changelog/")
			}
			require.Equal(t, tt.wantStatus, dbadapter.ErrorAsAlertStatus(err))
			if tt.cmd == interfaces.ActionCmdOn && tt.metadata != nil {
				require.JSONEq(t, string(tt.metadata), string(gotMetadata))
			}
		})
	}
}
