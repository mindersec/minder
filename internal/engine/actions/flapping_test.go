// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package actions_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	mockgh "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
)

// A rule which keeps failing must end up with one open alert, however often it is evaluated.
func TestDoActionsRepeatedFailureIsStable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		remediate    models.ActionOpt
		wantRemCalls int
		wantRem      db.RemediationStatusTypes
		// alert status after the first evaluation; it must be on after every later one
		wantFirstAlert db.AlertStatusTypes
	}{
		{"dry run", models.ActionOptDryRun, 0, db.RemediationStatusTypesSkipped, db.AlertStatusTypesOn},
		{"on", models.ActionOptOn, 1, db.RemediationStatusTypesSuccess, db.AlertStatusTypesOff},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gh := mockgh.NewMockGitHub(gomock.NewController(t))
			gh.EXPECT().GetBaseURL().Return("https://api.github.com/").AnyTimes()
			gh.EXPECT().NewRequest(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(httptest.NewRequest(http.MethodPatch, "/x", nil), nil).AnyTimes()
			gh.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil).
				Times(tt.wantRemCalls)
			gh.EXPECT().CreateSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
				gomock.Any(), gomock.Any(), gomock.Any()).Return("GHSA-test", nil).Times(1)

			ruleType := &pb.RuleType{Name: "r", Def: &pb.RuleType_Definition{
				Remediate: &pb.RuleType_Definition_Remediate{
					Type: "rest",
					Rest: &pb.RestType{Endpoint: "/x", Method: http.MethodPatch},
				},
				Alert: &pb.RuleType_Definition_Alert{
					Type:             "security_advisory",
					SecurityAdvisory: &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "high"},
				},
			}}
			cfg := &models.ActionConfiguration{Remediate: tt.remediate, Alert: models.ActionOptOn}
			engine, err := actions.NewRuleActions(context.Background(), ruleType, gh, cfg)
			require.NoError(t, err)

			var prev *db.ListRuleEvaluationsByProfileIdRow
			for i := range 6 {
				params := &engif.EvalStatusParams{
					Profile:          &models.ProfileAggregate{Name: "p", ActionConfig: *cfg},
					Rule:             &models.RuleInstance{Name: "r"},
					EvalStatusFromDb: prev,
				}
				params.SetEvalErr(interfaces.ErrEvaluationFailed)
				res := engine.DoActions(context.Background(), &pb.Repository{Owner: "o", Name: "n"}, params)
				// Store the result the way the executor does, for the next evaluation.
				prev = &db.ListRuleEvaluationsByProfileIdRow{
					RemStatus:     dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
					AlertStatus:   dbadapter.ErrorAsAlertStatus(res.AlertErr),
					RemMetadata:   res.RemediateMeta,
					AlertMetadata: res.AlertMeta,
				}
				assert.Equal(t, tt.wantRem, prev.RemStatus, "evaluation %d", i+1)
				wantAlert := db.AlertStatusTypesOn
				if i == 0 {
					wantAlert = tt.wantFirstAlert
				}
				assert.Equal(t, wantAlert, prev.AlertStatus, "evaluation %d", i+1)
			}
		})
	}
}
