// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request_comment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"

	github "github.com/google/go-github/v63/github"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/db"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	pbinternal "github.com/mindersec/minder/internal/proto"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
	mock_provifv1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

var TestActionTypeValid engif.ActionType = "alert-test"

const (
	evaluationFailureDetails = "evaluation failure reason"
	violationMsg             = "violation message"
)

func TestPullRequestCommentAlert(t *testing.T) {
	t.Parallel()

	reviewID := int64(456)
	reviewIDStr := strconv.FormatInt(reviewID, 10)
	successfulRunMetadata := json.RawMessage(fmt.Sprintf(`{"review_id":"%s"}`, reviewIDStr))

	tests := []struct {
		name                string
		actionType          engif.ActionType
		isRemediation       bool
		cmd                 engif.ActionCmd
		reviewMsg           string
		reviewAction        string
		inputMetadata       *json.RawMessage
		prevStatus          *db.ListRuleEvaluationsByProfileIdRow
		nilPrevStatus       bool
		mockSetup           func(*mock_provifv1.MockReviewPublisher)
		expectedErr         error
		expectedErrContains string
		// expectMeta indicates whether we expect non-nil metadata back
		expectMeta   bool
		expectedMeta json.RawMessage
	}{
		{
			name:       "create a PR comment",
			actionType: TestActionTypeValid,
			reviewMsg:  "This is a constant review message",
			cmd:        engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&github.PullRequestReview{ID: github.Int64(reviewID)}, nil)
			},
			expectMeta: true,
		},
		{
			name:       "create a PR comment with eval error details template",
			actionType: TestActionTypeValid,
			reviewMsg:  "{{ .EvalErrorDetails }}",
			cmd:        engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest) (*github.PullRequestReview, error) {
						expectedBody := fmt.Sprintf("%s\n\n<!-- minder-rule: test-rule -->", evaluationFailureDetails)
						if req.GetBody() != expectedBody {
							return nil, fmt.Errorf("expected review body to be %s, got %s", expectedBody, req.GetBody())
						}
						return &github.PullRequestReview{ID: github.Int64(reviewID)}, nil
					})
			},
			expectMeta: true,
		},
		{
			name:       "create a PR comment with eval result output template",
			actionType: TestActionTypeValid,
			reviewMsg:  "{{ .EvalResultOutput.ViolationMsg }}",
			cmd:        engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest) (*github.PullRequestReview, error) {
						expectedBody := fmt.Sprintf("%s\n\n<!-- minder-rule: test-rule -->", violationMsg)
						if req.GetBody() != expectedBody {
							return nil, fmt.Errorf("expected review body to be %s, got %s", expectedBody, req.GetBody())
						}
						return &github.PullRequestReview{ID: github.Int64(reviewID)}, nil
					})
			},
			expectMeta: true,
		},
		{
			name:       "error from provider creating PR comment",
			actionType: TestActionTypeValid,
			reviewMsg:  "This is a constant review message",
			cmd:        engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, fmt.Errorf("failed to create PR comment"))
			},
			expectedErr: enginerr.ErrActionFailed,
			expectMeta:  false,
		},
		{
			name:          "dismiss PR comment",
			actionType:    TestActionTypeValid,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOff,
			inputMetadata: &successfulRunMetadata,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:   github.Int64(reviewID),
							Body: github.String("<!-- minder-rule: test-rule -->"),
						},
					}, nil)
				mockPublisher.EXPECT().
					DismissReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
			expectedErr: enginerr.ErrActionTurnedOff,
			expectMeta:  false,
		},
		{
			name:       "update an existing PR review",
			actionType: TestActionTypeValid,
			reviewMsg:  "Updated review message",
			cmd:        engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:   github.Int64(reviewID),
							Body: github.String("<!-- minder-rule: test-rule -->"),
						},
					}, nil)
				mockPublisher.EXPECT().
					UpdateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
					Return(&github.PullRequestReview{ID: github.Int64(reviewID)}, nil)
			},
			expectMeta: true,
		},
		{
			name:         "create a PR comment with REQUEST_CHANGES",
			actionType:   TestActionTypeValid,
			reviewMsg:    "Please fix this",
			reviewAction: "request_changes",
			cmd:          engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest) (*github.PullRequestReview, error) {
						if req.GetEvent() != "REQUEST_CHANGES" {
							return nil, fmt.Errorf("expected event to be REQUEST_CHANGES, got %s", req.GetEvent())
						}
						return &github.PullRequestReview{ID: github.Int64(reviewID)}, nil
					})
			},
			expectMeta: true,
		},
		{
			name:         "create a new PR review when previous review is dismissed",
			actionType:   TestActionTypeValid,
			reviewMsg:    "Please fix this again",
			reviewAction: "request_changes",
			cmd:          engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:    github.Int64(123),
							Body:  github.String("<!-- minder-rule: test-rule -->"),
							State: github.String("DISMISSED"),
						},
					}, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest) (*github.PullRequestReview, error) {
						if req.GetEvent() != "REQUEST_CHANGES" {
							return nil, fmt.Errorf("expected event to be REQUEST_CHANGES, got %s", req.GetEvent())
						}
						return &github.PullRequestReview{ID: github.Int64(reviewID)}, nil
					})
			},
			expectMeta: true,
		},
		{
			name:          "turn off succeeds without dismissing when review is already dismissed",
			actionType:    TestActionTypeValid,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOff,
			inputMetadata: &successfulRunMetadata,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:    github.Int64(reviewID),
							Body:  github.String("<!-- minder-rule: test-rule -->"),
							State: github.String("DISMISSED"),
						},
					}, nil)
			},
			expectedErr: enginerr.ErrActionTurnedOff,
			expectMeta:  false,
		},
		{
			name:       "update active PR review and ignore older dismissed review",
			actionType: TestActionTypeValid,
			reviewMsg:  "Updated review message",
			cmd:        engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:    github.Int64(123),
							Body:  github.String("<!-- minder-rule: test-rule -->"),
							State: github.String("DISMISSED"),
						},
						{
							ID:    github.Int64(reviewID),
							Body:  github.String("<!-- minder-rule: test-rule -->"),
							State: github.String("CHANGES_REQUESTED"),
						},
					}, nil)
				mockPublisher.EXPECT().
					UpdateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
					Return(&github.PullRequestReview{ID: github.Int64(reviewID)}, nil)
			},
			expectMeta: true,
		},
		{
			name:          "dismiss active PR review and ignore older dismissed review",
			actionType:    TestActionTypeValid,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOff,
			inputMetadata: &successfulRunMetadata,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:    github.Int64(123),
							Body:  github.String("<!-- minder-rule: test-rule -->"),
							State: github.String("DISMISSED"),
						},
						{
							ID:    github.Int64(reviewID),
							Body:  github.String("<!-- minder-rule: test-rule -->"),
							State: github.String("CHANGES_REQUESTED"),
						},
					}, nil)
				mockPublisher.EXPECT().
					DismissReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
			expectedErr: enginerr.ErrActionTurnedOff,
			expectMeta:  false,
		},
		{
			name:          "remediation creates PR comment and returns pending",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOn,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
				mockPublisher.EXPECT().
					CreateReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&github.PullRequestReview{ID: github.Int64(reviewID)}, nil)
			},
			expectedErr: enginerr.ErrActionPending,
			expectMeta:  true,
		},
		{
			name:          "remediation dismisses PR comment and returns skipped",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOff,
			inputMetadata: &successfulRunMetadata,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:   github.Int64(reviewID),
							Body: github.String("<!-- minder-rule: test-rule -->"),
						},
					}, nil)
				mockPublisher.EXPECT().
					DismissReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
			expectedErr: enginerr.ErrActionSkipped,
			expectMeta:  false,
		},
		{
			name:          "remediation turn off with no active review returns skipped",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOff,
			inputMetadata: &successfulRunMetadata,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, nil)
			},
			expectedErr: enginerr.ErrActionSkipped,
			expectMeta:  false,
		},
		{
			name:          "remediation turn off when review is already dismissed returns skipped",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdOff,
			inputMetadata: &successfulRunMetadata,
			mockSetup: func(mockPublisher *mock_provifv1.MockReviewPublisher) {
				mockPublisher.EXPECT().
					ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return([]*github.PullRequestReview{
						{
							ID:   github.Int64(reviewID),
							Body: github.String("<!-- minder-rule: test-rule -->"),
						},
					}, nil)
				mockPublisher.EXPECT().
					DismissReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
					Return(nil, enginerr.ErrNotFound)
			},
			expectedErr: enginerr.ErrActionSkipped,
			expectMeta:  false,
		},
		{
			name:          "remediation do_nothing preserves remediation state instead of alert state",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdDoNothing,
			inputMetadata: &successfulRunMetadata,
			prevStatus: &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:     db.RemediationStatusTypesPending,
				RemMetadata:   successfulRunMetadata,
				AlertStatus:   db.AlertStatusTypesOff,
				AlertMetadata: json.RawMessage(`{}`),
			},
			mockSetup:    func(*mock_provifv1.MockReviewPublisher) {},
			expectedErr:  enginerr.ErrActionPending,
			expectMeta:   true,
			expectedMeta: successfulRunMetadata,
		},
		{
			name:          "remediation do_nothing preserves error details during retry cooloff",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdDoNothing,
			inputMetadata: &successfulRunMetadata,
			prevStatus: &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:     db.RemediationStatusTypesError,
				RemDetails:    "upstream rate limit",
				RemMetadata:   successfulRunMetadata,
				AlertStatus:   db.AlertStatusTypesOn,
				AlertMetadata: json.RawMessage(`{"review_id":"999"}`),
			},
			mockSetup:           func(*mock_provifv1.MockReviewPublisher) {},
			expectedErrContains: "upstream rate limit",
			expectMeta:          true,
			expectedMeta:        successfulRunMetadata,
		},
		{
			name:          "remediation do_nothing with nil previous status returns skipped",
			actionType:    "remediate",
			isRemediation: true,
			reviewMsg:     "This is a constant review message",
			cmd:           engif.ActionCmdDoNothing,
			nilPrevStatus: true,
			mockSetup:     func(*mock_provifv1.MockReviewPublisher) {},
			expectedErr:   enginerr.ErrActionSkipped,
			expectMeta:    false,
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() {
				ctrl.Finish()
			})

			reviewAction := tt.reviewAction
			prCommentCfg := pb.RuleType_Definition_Alert_AlertTypePRComment{
				ReviewMessage: tt.reviewMsg,
				Action:        &reviewAction,
			}

			mockClient := mock_provifv1.NewMockReviewPublisher(ctrl)
			tt.mockSetup(mockClient)

			var (
				prCommentAlert *Alert
				err            error
			)
			if tt.isRemediation {
				prCommentAlert, err = NewPullRequestCommentRemediate(
					tt.actionType, &prCommentCfg, mockClient, models.ActionOptOn)
			} else {
				prCommentAlert, err = NewPullRequestCommentAlert(
					tt.actionType, &prCommentCfg, mockClient, models.ActionOptOn)
			}
			require.NoError(t, err)
			require.NotNil(t, prCommentAlert)

			prevStatus := tt.prevStatus
			if prevStatus == nil && !tt.nilPrevStatus {
				prevStatus = &db.ListRuleEvaluationsByProfileIdRow{}
			}
			evalParams := &engif.EvalStatusParams{
				EvalStatusFromDb: prevStatus,
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{Name: "test-rule"},
			}
			evalParams.SetEvalErr(enginerr.NewErrEvaluationFailed(evaluationFailureDetails))
			evalParams.SetEvalResult(&interfaces.EvaluationResult{
				Output: exampleOutput{ViolationMsg: violationMsg},
			})

			retMeta, err := prCommentAlert.Do(
				context.Background(),
				tt.cmd,
				&pbinternal.PullRequest{},
				evalParams,
				tt.inputMetadata,
			)
			if tt.expectedErrContains != "" {
				require.ErrorContains(t, err, tt.expectedErrContains)
			} else {
				require.ErrorIs(t, err, tt.expectedErr, "expected error")
			}
			if tt.expectedMeta != nil {
				require.Equal(t, tt.expectedMeta, retMeta)
			} else if tt.expectMeta {
				require.NotNil(t, retMeta)
			} else {
				require.Nil(t, retMeta)
			}
		})
	}
}

func TestPullRequestCommentAlertDryRun(t *testing.T) {
	t.Parallel()

	storedMetadata := json.RawMessage(`{"review_id":"456"}`)
	emptyMetadata := json.RawMessage(`{}`)

	tests := []struct {
		name             string
		cmd              engif.ActionCmd
		reviewMsg        string
		prevStatus       db.AlertStatusTypes
		prevMetadata     json.RawMessage
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:             "turn_off with a stored review ID keeps the previous status and metadata",
			cmd:              engif.ActionCmdOff,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     storedMetadata,
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "turn_off with a stored review ID keeps a previous error status",
			cmd:              engif.ActionCmdOff,
			prevStatus:       db.AlertStatusTypesError,
			prevMetadata:     storedMetadata,
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "turn_off without a review ID turns the alert off",
			cmd:              engif.ActionCmdOff,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     emptyMetadata,
			expectedErr:      enginerr.ErrActionTurnedOff,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:             "turn_on only logs the review",
			cmd:              engif.ActionCmdOn,
			prevStatus:       db.AlertStatusTypesOff,
			prevMetadata:     emptyMetadata,
			expectedErr:      nil,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:             "do_nothing keeps the previous status and metadata",
			cmd:              engif.ActionCmdDoNothing,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     storedMetadata,
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "turn_off skips rendering EvalResultOutput template when eval result is nil",
			cmd:              engif.ActionCmdOff,
			reviewMsg:        "{{ .EvalResultOutput.ViolationMsg }}",
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     storedMetadata,
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "do_nothing skips rendering EvalResultOutput template when eval result is nil",
			cmd:              engif.ActionCmdDoNothing,
			reviewMsg:        "{{ .EvalResultOutput.ViolationMsg }}",
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     storedMetadata,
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

			reviewMsg := tt.reviewMsg
			if reviewMsg == "" {
				reviewMsg = "This is a constant review message"
			}
			prCommentCfg := pb.RuleType_Definition_Alert_AlertTypePRComment{
				ReviewMessage: reviewMsg,
			}

			// No expectations: a dry run must not call GitHub.
			mockClient := mock_provifv1.NewMockReviewPublisher(ctrl)

			prCommentAlert, err := NewPullRequestCommentAlert(
				TestActionTypeValid, &prCommentCfg, mockClient, models.ActionOptDryRun)
			require.NoError(t, err)

			evalParams := &engif.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{
					AlertStatus:   tt.prevStatus,
					AlertMetadata: tt.prevMetadata,
				},
				Profile: &models.ProfileAggregate{},
				Rule:    &models.RuleInstance{Name: "test-rule"},
			}

			retMeta, err := prCommentAlert.Do(
				context.Background(),
				tt.cmd,
				&pbinternal.PullRequest{},
				evalParams,
				&tt.prevMetadata,
			)
			require.ErrorIs(t, err, tt.expectedErr, "expected error")
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

type exampleOutput struct {
	ViolationMsg string
}

func TestPullRequestCommentSkipsTemplateWhenNotTurningOn(t *testing.T) {
	t.Parallel()

	reviewID := int64(456)
	storedMeta := json.RawMessage(`{"review_id":"456"}`)
	requestChanges := "request_changes"
	lineComments := &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"}

	dismissMocks := func(m *mock_provifv1.MockReviewPublisher) {
		m.EXPECT().
			ListReviews(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return([]*github.PullRequestReview{
				{
					ID:    github.Int64(reviewID),
					Body:  github.String("<!-- minder-rule: test-rule -->"),
					State: github.String("CHANGES_REQUESTED"),
				},
			}, nil)
		m.EXPECT().
			DismissReview(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), reviewID, gomock.Any()).
			Return(&github.PullRequestReview{}, nil)
	}

	tests := []struct {
		name          string
		isRemediation bool
		cmd           engif.ActionCmd
		prevStatus    *db.ListRuleEvaluationsByProfileIdRow
		mockSetup     func(*mock_provifv1.MockReviewPublisher)
		expectedErr   error
		expectedMeta  json.RawMessage
	}{
		{
			name:        "alert turn_off dismisses review when eval output is nil",
			cmd:         engif.ActionCmdOff,
			prevStatus:  &db.ListRuleEvaluationsByProfileIdRow{},
			mockSetup:   dismissMocks,
			expectedErr: enginerr.ErrActionTurnedOff,
		},
		{
			name:          "remediation turn_off dismisses review when eval output is nil",
			isRemediation: true,
			cmd:           engif.ActionCmdOff,
			prevStatus:    &db.ListRuleEvaluationsByProfileIdRow{},
			mockSetup:     dismissMocks,
			expectedErr:   enginerr.ErrActionSkipped,
		},
		{
			name: "alert do_nothing preserves status when eval output is nil",
			cmd:  engif.ActionCmdDoNothing,
			prevStatus: &db.ListRuleEvaluationsByProfileIdRow{
				AlertStatus:   db.AlertStatusTypesOn,
				AlertMetadata: storedMeta,
			},
			mockSetup:    func(*mock_provifv1.MockReviewPublisher) {},
			expectedMeta: storedMeta,
		},
		{
			name:          "remediation do_nothing preserves status when eval output is nil",
			isRemediation: true,
			cmd:           engif.ActionCmdDoNothing,
			prevStatus: &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:   db.RemediationStatusTypesPending,
				RemMetadata: storedMeta,
			},
			mockSetup:    func(*mock_provifv1.MockReviewPublisher) {},
			expectedErr:  enginerr.ErrActionPending,
			expectedMeta: storedMeta,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mock_provifv1.NewMockReviewPublisher(ctrl)
			tt.mockSetup(mockClient)

			cfg := &pb.RuleType_Definition_Alert_AlertTypePRComment{
				ReviewMessage: "{{ .EvalResultOutput.ViolationMsg }}",
				Action:        &requestChanges,
				LineComments:  lineComments,
			}

			var (
				action *Alert
				err    error
			)
			if tt.isRemediation {
				action, err = NewPullRequestCommentRemediate("remediate", cfg, mockClient, models.ActionOptOn)
			} else {
				action, err = NewPullRequestCommentAlert(TestActionTypeValid, cfg, mockClient, models.ActionOptOn)
			}
			require.NoError(t, err)

			evalParams := &engif.EvalStatusParams{
				EvalStatusFromDb: tt.prevStatus,
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{Name: "test-rule"},
			}
			// Passing Rego evaluations leave EvalResult.Output nil.
			evalParams.SetEvalResult(&interfaces.EvaluationResult{})

			var logBuf bytes.Buffer
			ctx := zerolog.New(&logBuf).WithContext(context.Background())

			retMeta, err := action.Do(ctx, tt.cmd, &pbinternal.PullRequest{}, evalParams, &storedMeta)
			require.ErrorIs(t, err, tt.expectedErr)
			require.Equal(t, tt.expectedMeta, retMeta)
			require.NotContains(t, logBuf.String(), "skipping invalid line comments")
		})
	}
}

func TestNewPullRequestCommentValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		action    engif.ActionType
		cfg       *pb.RuleType_Definition_Alert_AlertTypePRComment
		wantError string
	}{
		{
			name:      "empty action type",
			action:    "",
			cfg:       &pb.RuleType_Definition_Alert_AlertTypePRComment{ReviewMessage: "hello"},
			wantError: "action type cannot be empty",
		},
		{
			name:      "nil review config",
			action:    TestActionTypeValid,
			cfg:       nil,
			wantError: "pull request comment configuration cannot be nil",
		},
		{
			name:      "empty review message",
			action:    TestActionTypeValid,
			cfg:       &pb.RuleType_Definition_Alert_AlertTypePRComment{ReviewMessage: ""},
			wantError: "cannot parse review message template",
		},
		{
			name:      "invalid review message template",
			action:    TestActionTypeValid,
			cfg:       &pb.RuleType_Definition_Alert_AlertTypePRComment{ReviewMessage: "{{ .Unclosed"},
			wantError: "cannot parse review message template",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mock_provifv1.NewMockReviewPublisher(ctrl)

			alert, err := NewPullRequestCommentAlert(tt.action, tt.cfg, mockClient, models.ActionOptOn)
			require.Nil(t, alert)
			require.ErrorContains(t, err, tt.wantError)
		})
	}
}
