// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package pull_request_comment provides necessary interfaces and implementations for
// processing pull request comment alerts.
package pull_request_comment

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v63/github"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/reflect/protoreflect"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	pbinternal "github.com/mindersec/minder/internal/proto"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

const (
	// AlertType is the type of the pull request comment alert engine
	AlertType = "pull_request_comment"
	// PrCommentMaxLength is the maximum length of the pull request comment
	// (this was derived from the limit of the GitHub API)
	PrCommentMaxLength = 65536
)

// Alert is the structure backing the pull request comment action.
type Alert struct {
	actionType    interfaces.ActionType
	gh            provifv1.ReviewPublisher
	reviewCfg     *pb.RuleType_Definition_Alert_AlertTypePRComment
	commentTmpl   *util.SafeTemplate
	setting       models.ActionOpt
	isRemediation bool
}

// PrCommentTemplateParams is the parameters for the PR comment templates
type PrCommentTemplateParams struct {
	// EvalErrorDetails is the details of the error that occurred during evaluation, which may be empty
	EvalErrorDetails string

	// EvalResult is the output of the evaluation, which may be empty
	EvalResultOutput any
}

type paramsPR struct {
	Owner      string
	Repo       string
	CommitSha  string
	Number     int
	Comment    string
	RuleName   string
	Event      string
	Metadata   *alertMetadata
	prevStatus *db.ListRuleEvaluationsByProfileIdRow
	// lineComments is nil unless the rule type configures line_comments.
	lineComments *parsedLineComments
}

type alertMetadata struct {
	ReviewID       string     `json:"review_id,omitempty"`
	SubmittedAt    *time.Time `json:"submitted_at,omitempty"`
	PullRequestUrl *string    `json:"pull_request_url,omitempty"`
}

// NewPullRequestCommentAlert creates a new pull request comment alert action
func NewPullRequestCommentAlert(
	actionType interfaces.ActionType,
	reviewCfg *pb.RuleType_Definition_Alert_AlertTypePRComment,
	gh provifv1.ReviewPublisher,
	setting models.ActionOpt,
) (*Alert, error) {
	return newPullRequestComment(actionType, reviewCfg, gh, setting, false)
}

// NewPullRequestCommentRemediate creates a new pull request comment remediation action.
func NewPullRequestCommentRemediate(
	actionType interfaces.ActionType,
	reviewCfg *pb.RuleType_Definition_Alert_AlertTypePRComment,
	gh provifv1.ReviewPublisher,
	setting models.ActionOpt,
) (*Alert, error) {
	return newPullRequestComment(actionType, reviewCfg, gh, setting, true)
}

func newPullRequestComment(
	actionType interfaces.ActionType,
	reviewCfg *pb.RuleType_Definition_Alert_AlertTypePRComment,
	gh provifv1.ReviewPublisher,
	setting models.ActionOpt,
	isRemediation bool,
) (*Alert, error) {
	if actionType == "" {
		return nil, fmt.Errorf("action type cannot be empty")
	}
	if reviewCfg == nil {
		return nil, fmt.Errorf("pull request comment configuration cannot be nil")
	}

	commentTmpl, err := util.NewSafeHTMLTemplate(&reviewCfg.ReviewMessage, "message")
	if err != nil {
		return nil, fmt.Errorf("cannot parse review message template: %w", err)
	}

	return &Alert{
		actionType:    actionType,
		gh:            gh,
		reviewCfg:     reviewCfg,
		commentTmpl:   commentTmpl,
		setting:       setting,
		isRemediation: isRemediation,
	}, nil
}

// Class returns the action type of the PR comment alert engine
func (alert *Alert) Class() interfaces.ActionType {
	return alert.actionType
}

// Type returns the action subtype of the PR comment alert engine
func (*Alert) Type() string {
	return AlertType
}

// GetOnOffState returns the alert action state read from the profile
func (alert *Alert) GetOnOffState() models.ActionOpt {
	return models.ActionOptOrDefault(alert.setting, models.ActionOptOff)
}

// Do comments on a pull request
func (alert *Alert) Do(
	ctx context.Context,
	cmd interfaces.ActionCmd,
	entity protoreflect.ProtoMessage,
	params interfaces.ActionsParams,
	metadata *json.RawMessage,
) (json.RawMessage, error) {
	pr, ok := entity.(*pbinternal.PullRequest)
	if !ok {
		return nil, fmt.Errorf("expected pull request, got %T", entity)
	}

	commentParams, err := alert.getParamsForPRComment(ctx, pr, params, metadata)
	if err != nil {
		return nil, fmt.Errorf("error extracting parameters for PR comment: %w", err)
	}

	// Process the command based on the action setting
	switch alert.setting {
	case models.ActionOptOn:
		return alert.run(ctx, commentParams, params, cmd)
	case models.ActionOptDryRun:
		return alert.runDry(ctx, commentParams, params, cmd)
	case models.ActionOptOff, models.ActionOptUnknown:
		return nil, fmt.Errorf("unexpected action setting: %w", enginerr.ErrActionFailed)
	}
	return nil, enginerr.ErrActionSkipped
}

func (alert *Alert) run(
	ctx context.Context,
	params *paramsPR,
	actionParams interfaces.ActionsParams,
	cmd interfaces.ActionCmd,
) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx).With().
		Str("owner", params.Owner).
		Str("repo", params.Repo).
		Int("pr", params.Number).
		Logger()

	// Process the command
	switch cmd {
	// Create or update a review
	case interfaces.ActionCmdOn:
		return alert.runOn(ctx, params, actionParams, logger)
	// Dismiss the review
	case interfaces.ActionCmdOff:
		existingReview, err := alert.findExistingReview(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("error searching for existing PR review: %w", err)
		}

		if existingReview == nil {
			logger.Debug().Msg("No PR review to dismiss")
			return nil, alert.turnedOffErr()
		}

		reviewID := existingReview.GetID()
		if _, err := alert.gh.DismissReview(
			ctx, params.Owner, params.Repo, params.Number, reviewID, &github.PullRequestReviewDismissalRequest{
				Message: github.String("Dismissed due to alert being turned off"),
			},
		); err != nil {
			if errors.Is(err, enginerr.ErrNotFound) {
				return nil, fmt.Errorf("PR review already dismissed: %w, %w", err, alert.turnedOffErr())
			}
			return nil, fmt.Errorf("error dismissing PR review: %w, %w", err, enginerr.ErrActionFailed)
		}
		logger.Info().Int64("review_id", reviewID).Msg("PR review dismissed")
		return nil, alert.turnedOffErr()
	case interfaces.ActionCmdDoNothing:
		// Return the previous alert status.
		return alert.runDoNothing(ctx, params)
	}
	return nil, enginerr.ErrActionSkipped
}

func (alert *Alert) runOn(
	ctx context.Context,
	params *paramsPR,
	actionParams interfaces.ActionsParams,
	logger zerolog.Logger,
) (json.RawMessage, error) {
	if err := alert.renderCommentParams(ctx, actionParams, params); err != nil {
		return nil, fmt.Errorf("error extracting parameters for PR comment: %w", err)
	}

	existingReview, err := alert.findExistingReview(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("error searching for existing PR review: %w", err)
	}

	var reviewID int64
	if existingReview != nil {
		// TODO: replace the review's line comments with the current ones.
		// For now, they are only added when the review is created.
		reviewID = existingReview.GetID()
		if _, err := alert.gh.UpdateReview(ctx, params.Owner, params.Repo, params.Number, reviewID, params.Comment); err != nil {
			return nil, fmt.Errorf("error updating PR review: %w, %w", err, enginerr.ErrActionFailed)
		}
		logger.Info().Int64("review_id", reviewID).Msg("PR review updated")
	} else {
		review, err := alert.createReview(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("error creating PR review: %w, %w", err, enginerr.ErrActionFailed)
		}
		reviewID = review.GetID()
		existingReview = review
		logger.Info().Int64("review_id", reviewID).Msg("PR review created")
	}

	now := time.Now()
	newMeta, err := json.Marshal(alertMetadata{
		ReviewID:       strconv.FormatInt(reviewID, 10),
		SubmittedAt:    &now,
		PullRequestUrl: existingReview.HTMLURL,
	})
	if err != nil {
		return nil, fmt.Errorf("error marshalling alert metadata json: %w", err)
	}

	if alert.isRemediation {
		return newMeta, enginerr.ErrActionPending
	}

	return newMeta, nil
}

// createReview creates the review, with line comments if the rule type uses
// them. If GitHub rejects the line comments, it creates the review without
// them. Findings that didn't become line comments are described in a separate
// pull request comment.
func (alert *Alert) createReview(ctx context.Context, params *paramsPR) (*github.PullRequestReview, error) {
	req := &github.PullRequestReviewRequest{
		// Attach the review to the evaluated commit, which the line comments'
		// line numbers refer to, even if the pull request has a newer head.
		CommitID: github.String(params.CommitSha),
		Body:     github.String(params.Comment),
		Event:    github.String(params.Event),
	}
	lc := params.lineComments
	if lc == nil {
		return alert.gh.CreateReview(ctx, params.Owner, params.Repo, params.Number, req)
	}

	for _, c := range lc.items {
		req.Comments = append(req.Comments, draftComment(c))
	}

	review, err := alert.gh.CreateReview(ctx, params.Owner, params.Repo, params.Number, req)
	var rejectErr error
	if err != nil && len(lc.items) > 0 && isUnprocessable(err) {
		zerolog.Ctx(ctx).Warn().Err(err).Int("line_comments", len(lc.items)).
			Msg("GitHub rejected the review's line comments; creating the review without them")
		rejectErr = err
		// Keep the evaluated commit, so that the review isn't attached to a
		// newer head that Minder hasn't evaluated.
		req = &github.PullRequestReviewRequest{CommitID: req.CommitID, Body: req.Body, Event: req.Event}
		review, err = alert.gh.CreateReview(ctx, params.Owner, params.Repo, params.Number, req)
	}
	if err != nil {
		return nil, err
	}

	if notice := lc.notice(params.RuleName, rejectErr); notice != "" {
		if _, err := alert.gh.CreateIssueComment(ctx, params.Owner, params.Repo, params.Number, notice); err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("cannot post the notice about line comments that weren't added")
		}
	}
	return review, nil
}

func (alert *Alert) findExistingReview(ctx context.Context, params *paramsPR) (*github.PullRequestReview, error) {
	// List reviews
	reviews, err := alert.gh.ListReviews(ctx, params.Owner, params.Repo, params.Number, nil)
	if err != nil {
		return nil, err
	}

	magicComment := fmt.Sprintf("<!-- minder-rule: %s -->", params.RuleName)
	for _, r := range reviews {
		if strings.EqualFold(r.GetState(), "DISMISSED") {
			continue
		}
		if r.GetBody() != "" && strings.Contains(r.GetBody(), magicComment) {
			return r, nil
		}
	}
	return nil, nil
}

// runDry runs the pull request comment action in dry run mode, which logs the comment that would be made
func (alert *Alert) runDry(
	ctx context.Context,
	params *paramsPR,
	actionParams interfaces.ActionsParams,
	cmd interfaces.ActionCmd,
) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx)

	// Process the command
	switch cmd {
	case interfaces.ActionCmdOn:
		if err := alert.renderCommentParams(ctx, actionParams, params); err != nil {
			return nil, fmt.Errorf("error extracting parameters for PR comment: %w", err)
		}
		body := github.String(params.Comment)
		logger.Info().Msgf("dry run: create a PR comment on PR %d in repo %s/%s with the following body: %s",
			params.Number, params.Owner, params.Repo, *body)
		if params.lineComments != nil {
			logger.Info().Msgf("dry run: up to %d line comment(s) from the rule output, %d invalid item(s) skipped",
				len(params.lineComments.items), len(params.lineComments.problems))
		}
		return nil, nil
	case interfaces.ActionCmdOff:
		if params.Metadata == nil || params.Metadata.ReviewID == "" {
			// We cannot do anything without the PR review ID, so we assume that turning the action off is a success
			return nil, fmt.Errorf("no PR comment ID provided: %w", alert.turnedOffErr())
		}
		logger.Info().Msgf("dry run: dismiss PR comment %s on PR %d in repo %s/%s", params.Metadata.ReviewID,
			params.Number, params.Owner, params.Repo)
		// Nothing was dismissed, so keep the previous status and review ID.
		return alert.runDoNothing(ctx, params)
	case interfaces.ActionCmdDoNothing:
		// Return the previous status.
		return alert.runDoNothing(ctx, params)

	}
	return nil, enginerr.ErrActionSkipped
}

func (alert *Alert) turnedOffErr() error {
	if alert.isRemediation {
		return enginerr.ErrActionSkipped
	}
	return enginerr.ErrActionTurnedOff
}

// runDoNothing returns the previous action status and metadata.
func (alert *Alert) runDoNothing(ctx context.Context, params *paramsPR) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx).With().Str("repo", params.Repo).Logger()

	logger.Debug().Msg("Running do nothing")

	if alert.isRemediation {
		if params.prevStatus != nil &&
			params.prevStatus.RemStatus == db.RemediationStatusTypesError &&
			params.prevStatus.RemDetails != "" {
			return params.prevStatus.RemMetadata, errors.New(params.prevStatus.RemDetails)
		}
		err := dbadapter.RemediationStatusAsError(params.prevStatus)
		if params.prevStatus != nil {
			return params.prevStatus.RemMetadata, err
		}
		return nil, err
	}

	// Return the previous alert status.
	err := dbadapter.AlertStatusAsError(params.prevStatus)
	// If there is a valid alert metadata, return it too
	if params.prevStatus != nil {
		return params.prevStatus.AlertMetadata, err
	}
	// If there is no alert metadata, return nil as the metadata and the error
	return nil, err
}

// getParamsForPRComment extracts command-independent details from the entity.
func (*Alert) getParamsForPRComment(
	ctx context.Context,
	pr *pbinternal.PullRequest,
	params interfaces.ActionsParams,
	metadata *json.RawMessage,
) (*paramsPR, error) {
	logger := zerolog.Ctx(ctx)
	result := &paramsPR{
		prevStatus: params.GetEvalStatusFromDb(),
		Owner:      pr.GetRepoOwner(),
		Repo:       pr.GetRepoName(),
		CommitSha:  pr.GetCommitSha(),
		RuleName:   params.GetRule().Name,
	}

	// The GitHub Go API takes an int32, but our proto stores an int64; make sure we don't overflow
	// The PR number is an int in GitHub and Gitlab; in practice overflow will never happen.
	if pr.Number > math.MaxInt {
		return nil, fmt.Errorf("pr number is too large")
	}
	result.Number = int(pr.Number)

	// Unmarshal the existing alert metadata, if any
	if metadata != nil {
		meta := &alertMetadata{}
		err := json.Unmarshal(*metadata, meta)
		if err != nil {
			// There's nothing saved apparently, so no need to fail here, but do log the error
			logger.Debug().Msgf("error unmarshalling alert metadata: %v", err)
		} else {
			result.Metadata = meta
		}
	}

	return result, nil
}

// renderCommentParams renders the review message and extracts line comments
// from the evaluation output. Only ActionCmdOn needs them: ActionCmdOff and
// ActionCmdDoNothing can run once the rule passes, when EvalResultOutput is nil.
func (alert *Alert) renderCommentParams(
	ctx context.Context,
	params interfaces.ActionsParams,
	result *paramsPR,
) error {
	tmplParams := &PrCommentTemplateParams{
		EvalErrorDetails: dbadapter.ErrorAsEvalDetails(params.GetEvalErr()),
	}

	if params.GetEvalResult() != nil {
		tmplParams.EvalResultOutput = params.GetEvalResult().Output
	}

	comment, err := alert.commentTmpl.Render(ctx, tmplParams, PrCommentMaxLength)
	if err != nil {
		return fmt.Errorf("cannot render review message template: %w", err)
	}

	action := cmp.Or(alert.reviewCfg.GetAction(), "comment")
	if strings.EqualFold(action, "request_changes") {
		result.Event = "REQUEST_CHANGES"
	} else {
		result.Event = "COMMENT"
	}

	// Add magic comment to identify Minder reviews for this rule
	result.Comment = fmt.Sprintf("%s\n\n<!-- minder-rule: %s -->", comment, result.RuleName)

	if lc := alert.reviewCfg.GetLineComments(); lc != nil {
		var output any
		if params.GetEvalResult() != nil {
			output = params.GetEvalResult().Output
		}
		result.lineComments = parseLineComments(output, lc.GetFromOutput())
		if len(result.lineComments.problems) > 0 {
			zerolog.Ctx(ctx).Warn().Strs("problems", result.lineComments.problems).
				Msg("skipping invalid line comments from the rule output")
		}
	}

	return nil
}
