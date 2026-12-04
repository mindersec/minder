// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package actions_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

// An errored remediation must be retried once per cooloff, however often the rule is evaluated.
func TestDoActionsErroredRemediationCooloff(t *testing.T) {
	t.Parallel()

	calls := 0
	gh := mockgh.NewMockGitHub(gomock.NewController(t))
	gh.EXPECT().GetBaseURL().Return("https://api.github.com/").AnyTimes()
	gh.EXPECT().NewRequest(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(httptest.NewRequest(http.MethodPatch, "/x", nil), nil).AnyTimes()
	gh.EXPECT().Do(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, *http.Request) (*http.Response, error) {
			calls++
			return nil, errors.New("boom")
		}).AnyTimes()

	ruleType := &pb.RuleType{Name: "r", Def: &pb.RuleType_Definition{
		Remediate: &pb.RuleType_Definition_Remediate{
			Type: "rest",
			Rest: &pb.RestType{Endpoint: "/x", Method: http.MethodPatch},
		},
	}}
	cfg := &models.ActionConfiguration{Remediate: models.ActionOptOn, Alert: models.ActionOptOff}
	engine, err := actions.NewRuleActions(context.Background(), ruleType, gh, cfg)
	require.NoError(t, err)

	var prev *db.ListRuleEvaluationsByProfileIdRow
	evaluate := func() {
		params := &engif.EvalStatusParams{
			Profile:          &models.ProfileAggregate{Name: "p", ActionConfig: *cfg},
			Rule:             &models.RuleInstance{Name: "r"},
			EvalStatusFromDb: prev,
		}
		params.SetEvalErr(interfaces.ErrEvaluationFailed)
		params.SetActionsErr(context.Background(),
			engine.DoActions(context.Background(), &pb.Repository{Owner: "o", Name: "n"}, params))
		res := params.GetActionsErr()
		require.Error(t, res.RemediateErr)
		// Store the result the way the executor does: every evaluation adds a new, freshly dated event.
		prev = &db.ListRuleEvaluationsByProfileIdRow{
			RemStatus:      dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
			RemDetails:     res.RemediateErr.Error(),
			RemMetadata:    res.RemediateMeta,
			RemLastUpdated: time.Now(),
		}
	}

	evaluate()
	firstDetails := prev.RemDetails
	for range 5 {
		evaluate()
		assert.Equal(t, db.RemediationStatusTypesError, prev.RemStatus)
		assert.Equal(t, firstDetails, prev.RemDetails)
	}
	assert.Equal(t, 1, calls, "no retry within the cooloff")

	// Move the last attempt into the past, leaving the newest event recent.
	var meta map[string]any
	require.NoError(t, json.Unmarshal(prev.RemMetadata, &meta))
	require.Contains(t, meta, "last_attempt")
	meta["last_attempt"] = time.Now().Add(-time.Hour)
	prev.RemMetadata, err = json.Marshal(meta)
	require.NoError(t, err)

	evaluate()
	assert.Equal(t, 2, calls, "retry once the cooloff has passed")
	evaluate()
	assert.Equal(t, 2, calls, "the retry starts a new cooloff")
}
