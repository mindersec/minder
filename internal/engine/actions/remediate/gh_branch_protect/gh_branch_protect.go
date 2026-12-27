// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package gh_branch_protect provides the github branch protection remediation engine
package gh_branch_protect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/google/go-github/v63/github"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/reflect/protoreflect"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	mindergh "github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

const (
	// RemediateType is the type of the REST remediation engine
	RemediateType = "gh_branch_protection"

	// PatchTemplateLimit is the maximum number of bytes for the patch template
	// Since patches may be medium sized JSON objects, we set a limit to avoid
	// excessive memory usage.
	PatchTemplateLimit = 2048

	// mediaTypeRequiredApprovingReviewsPreview matches the Accept header set by
	// go-github RepositoriesService.UpdateBranchProtection.
	mediaTypeRequiredApprovingReviewsPreview = "application/vnd.github.luke-cage-preview+json"
)

// GhBranchProtectRemediator keeps the status for a rule type that uses GH API to remediate branch protection
type GhBranchProtectRemediator struct {
	actionType    interfaces.ActionType
	cli           provifv1.GitHub
	patchTemplate *util.SafeTemplate
	setting       models.ActionOpt
}

// NewGhBranchProtectRemediator creates a new remediation engine that uses the GitHub API for branch protection
func NewGhBranchProtectRemediator(
	actionType interfaces.ActionType,
	ghp *pb.RuleType_Definition_Remediate_GhBranchProtectionType,
	cli provifv1.GitHub,
	setting models.ActionOpt,
) (*GhBranchProtectRemediator, error) {
	if actionType == "" {
		return nil, fmt.Errorf("action type cannot be empty")
	}

	patchTemplate, err := util.NewSafeTextTemplate(&ghp.Patch, "patch")
	if err != nil {
		return nil, fmt.Errorf("cannot parse patch template: %w", err)
	}

	return &GhBranchProtectRemediator{
		actionType:    actionType,
		cli:           cli,
		patchTemplate: patchTemplate,
		setting:       setting,
	}, nil
}

// PatchTemplateParams is the parameters for the REST endpoint template
type PatchTemplateParams struct {
	// Entity is the entity to be evaluated
	Entity any
	// Profile contains the rule definition data used in the template
	Profile map[string]any
	// Params contains the configured rule paramaters used in the template
	Params map[string]any
}

// Class returns the action type of the remediation engine
func (r *GhBranchProtectRemediator) Class() interfaces.ActionType {
	return r.actionType
}

// Type returns the action subtype of the remediation engine
func (*GhBranchProtectRemediator) Type() string {
	return RemediateType
}

// GetOnOffState returns the alert action state read from the profile
func (r *GhBranchProtectRemediator) GetOnOffState() models.ActionOpt {
	return models.ActionOptOrDefault(r.setting, models.ActionOptOff)
}

// Do perform the remediation
func (r *GhBranchProtectRemediator) Do(
	ctx context.Context,
	cmd interfaces.ActionCmd,
	ent protoreflect.ProtoMessage,
	params interfaces.ActionsParams,
	_ *json.RawMessage,
) (json.RawMessage, error) {
	// Remediating through rest(gh_branch_protection uses REST calls) doesn't really have a turn-off behavior so
	// only proceed with the remediation if the command is to turn on the action.
	// During a cooloff or while waiting, carry forward the previous status
	// instead of replacing it with skipped.
	if proceed, meta, err := handleActionCmd(cmd, params.GetEvalStatusFromDb()); !proceed {
		return meta, err
	}

	retp := &PatchTemplateParams{
		Entity:  ent,
		Profile: params.GetRule().Def,
		Params:  params.GetRule().Params,
	}

	repo, ok := ent.(*pb.Repository)
	if !ok {
		return nil, fmt.Errorf("expected repository, got %T", ent)
	}

	branch, err := util.JQReadFrom[string](ctx, ".branch", params.GetRule().Params)
	if err != nil && !errors.Is(err, util.ErrNoValueFound) {
		return nil, fmt.Errorf("error reading branch from params: %w", err)
	}
	// This sets the branch to the default one of the repository
	// in case no branch is configured via rule parameters.
	if branch == "" {
		branch = repo.DefaultBranch
	}

	// This check avoids passing around an empty branch name which
	// causes issues down the road. Besides, it does not make
	// sense to protect what does not exist. (cit. Ozz 2024-05-27)
	if branch == "" {
		return nil, fmt.Errorf("both rule param branch name and repo default branch are empty: %w", engerrors.ErrActionSkipped)
	}

	// get the current protection
	res, err := r.cli.GetBranchProtection(ctx, repo.Owner, repo.Name, branch)
	if errors.Is(err, github.ErrBranchNotProtected) {
		// this will create a new branch protection using github's defaults
		// which appear quite sensible
		res = &github.Protection{}
	} else if errors.Is(err, mindergh.ErrBranchNotFound) {
		return nil, fmt.Errorf("branch %s not found: %w", branch, engerrors.ErrActionSkipped)
	} else if err != nil {
		return nil, fmt.Errorf("error getting branch protection: %w", err)
	}

	req := protectionResultToRequest(res)

	var patch bytes.Buffer
	err = r.patchTemplate.Execute(ctx, &patch, retp, PatchTemplateLimit)
	if err != nil {
		return nil, fmt.Errorf("cannot execute patch template: %w", err)
	}

	zerolog.Ctx(ctx).Debug().Str("patch", patch.String()).Msg("patch")

	updatedRequest, err := patchRequest(req, patch.Bytes())
	if err != nil {
		return nil, fmt.Errorf("error patching request: %w", err)
	}

	switch r.setting {
	case models.ActionOptOn:
		err = r.cli.UpdateBranchProtection(ctx, repo.Owner, repo.Name, branch, updatedRequest)
	case models.ActionOptDryRun:
		err = r.dryRun(ctx, repo.Owner, repo.Name, branch, updatedRequest)
	case models.ActionOptOff, models.ActionOptUnknown:
		err = errors.New("unexpected action")
	}
	return nil, err
}

// handleActionCmd reports whether to run the remediation. DoNothing carries
// forward the previous status instead of skipping.
func handleActionCmd(
	cmd interfaces.ActionCmd,
	prev *db.ListRuleEvaluationsByProfileIdRow,
) (bool, json.RawMessage, error) {
	switch cmd {
	case interfaces.ActionCmdOn:
		return true, nil, nil
	case interfaces.ActionCmdDoNothing:
		meta, err := doNothing(prev)
		return false, meta, err
	case interfaces.ActionCmdOff:
		return false, nil, engerrors.ErrActionSkipped
	default:
		return false, nil, engerrors.ErrActionSkipped
	}
}

// doNothing carries forward the previous status. A failed remediation keeps
// its original failure details during a retry cooloff.
func doNothing(prev *db.ListRuleEvaluationsByProfileIdRow) (json.RawMessage, error) {
	if prev == nil {
		return nil, engerrors.ErrActionSkipped
	}
	if prev.RemStatus == db.RemediationStatusTypesError && prev.RemDetails != "" {
		return prev.RemMetadata, errors.New(prev.RemDetails)
	}
	return prev.RemMetadata, dbadapter.RemediationStatusAsError(prev)
}

// buildRequest builds the same PUT branch-protection request that
// go-github RepositoriesService.UpdateBranchProtection sends: path-escaped
// branch name (e.g. feature/x -> feature%2Fx), SetEscapeHTML(false) JSON
// encoding via cli.NewRequest, and the required preview Accept header.
func (r *GhBranchProtectRemediator) buildRequest(
	owner, repo, branch string, req *github.ProtectionRequest,
) (*http.Request, error) {
	endpoint := fmt.Sprintf("repos/%v/%v/branches/%v/protection",
		owner, repo, url.PathEscape(branch))
	httpReq, err := r.cli.NewRequest(http.MethodPut, endpoint, req)
	if err != nil {
		return nil, fmt.Errorf("cannot create request: %w", err)
	}
	httpReq.Header.Set("Accept", mediaTypeRequiredApprovingReviewsPreview)
	return httpReq, nil
}

func (r *GhBranchProtectRemediator) renderDryRunCurl(
	ctx context.Context, owner, repo, branch string, req *github.ProtectionRequest,
) (string, error) {
	httpReq, err := r.buildRequest(owner, repo, branch, req)
	if err != nil {
		return "", err
	}

	curlCmd, err := util.GenerateCurlCommandFromRequest(ctx, httpReq)
	if err != nil {
		return "", fmt.Errorf("cannot generate curl command: %w", err)
	}
	return curlCmd, nil
}

func (r *GhBranchProtectRemediator) dryRun(
	ctx context.Context, owner, repo, branch string, req *github.ProtectionRequest,
) error {
	curlCmd, err := r.renderDryRunCurl(ctx, owner, repo, branch, req)
	if err != nil {
		return err
	}

	log.Printf("run the following curl command: \n%s\n", curlCmd)
	return fmt.Errorf("dry run, no changes applied: %w", engerrors.ErrActionSkipped)
}

func patchRequest(
	req *github.ProtectionRequest,
	patch []byte,
) (*github.ProtectionRequest, error) {
	jReq, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("error marshalling request: %w", err)
	}

	mergedBytes, err := jsonpatch.MergePatch(jReq, patch)
	if err != nil {
		return nil, fmt.Errorf("error merging patch: %w", err)
	}

	merged := &github.ProtectionRequest{}
	err = json.Unmarshal(mergedBytes, merged)
	if err != nil {
		return nil, fmt.Errorf("error unmarshalling merged request: %w", err)
	}

	reconcileStatusChecks(merged.RequiredStatusChecks, patch)

	return merged, nil
}

// reconcileStatusChecks ensures at most one of RequiredStatusChecks.Contexts or
// RequiredStatusChecks.Checks is populated after applying a merge patch, since
// GitHub's branch protection API rejects requests containing both fields.
func reconcileStatusChecks(checks *github.RequiredStatusChecks, patch []byte) {
	if checks == nil || checks.Checks == nil || checks.Contexts == nil {
		return
	}
	if patchSetsContextsOnly(patch) {
		checks.Checks = nil
		return
	}
	checks.Contexts = nil
}

func patchSetsContextsOnly(patch []byte) bool {
	var raw map[string]any
	if err := json.Unmarshal(patch, &raw); err != nil {
		return false
	}
	rsc, ok := raw["required_status_checks"].(map[string]any)
	if !ok {
		return false
	}
	contextsVal, hasContexts := rsc["contexts"]
	checksVal, hasChecks := rsc["checks"]
	return hasContexts && contextsVal != nil && (!hasChecks || checksVal == nil)
}

func protectionResultToRequest(res *github.Protection) *github.ProtectionRequest {
	req := &github.ProtectionRequest{
		Restrictions:               branchRestrictionResponseToRequest(res.Restrictions),
		RequiredPullRequestReviews: pullRequestReviewsResponseToRequest(res.RequiredPullRequestReviews),
		RequiredStatusChecks:       res.RequiredStatusChecks,
	}

	if req.RequiredStatusChecks != nil {
		if req.RequiredStatusChecks.Checks != nil {
			// if both are set, the API will return an error as Contexts is now deprecated
			// but at the same time the API does return both fields, so we filter the deprecated
			// one manually
			req.RequiredStatusChecks.Contexts = nil
		}
	}

	if res.EnforceAdmins != nil {
		req.EnforceAdmins = res.EnforceAdmins.Enabled
	}

	if res.AllowForkSyncing != nil {
		req.AllowForkSyncing = res.AllowForkSyncing.Enabled
	}
	if res.LockBranch != nil {
		req.LockBranch = res.LockBranch.Enabled
	}
	if res.BlockCreations != nil {
		req.BlockCreations = res.BlockCreations.Enabled
	}
	if res.RequiredConversationResolution != nil {
		req.RequiredConversationResolution = github.Bool(res.RequiredConversationResolution.Enabled)
	}
	if res.AllowDeletions != nil {
		req.AllowDeletions = github.Bool(res.AllowDeletions.Enabled)
	}
	if res.AllowForcePushes != nil {
		req.AllowForcePushes = github.Bool(res.AllowForcePushes.Enabled)
	}
	if res.RequireLinearHistory != nil {
		req.RequireLinearHistory = github.Bool(res.RequireLinearHistory.Enabled)
	}

	return req
}

func branchRestrictionResponseToRequest(res *github.BranchRestrictions) *github.BranchRestrictionsRequest {
	if res == nil {
		return nil
	}
	return &github.BranchRestrictionsRequest{
		Users: userSliceToStringSlice(res.Users),
		Teams: sluggerSliceToStringSlice(res.Teams),
		Apps:  sluggerSliceToStringSlice(res.Apps),
	}
}

func pullRequestReviewsResponseToRequest(res *github.PullRequestReviewsEnforcement) *github.PullRequestReviewsEnforcementRequest {
	if res == nil {
		return nil
	}
	req := &github.PullRequestReviewsEnforcementRequest{
		DismissStaleReviews:          res.DismissStaleReviews,
		RequireCodeOwnerReviews:      res.RequireCodeOwnerReviews,
		RequiredApprovingReviewCount: res.RequiredApprovingReviewCount,
		RequireLastPushApproval:      github.Bool(res.RequireLastPushApproval),
	}

	if res.BypassPullRequestAllowances != nil {
		req.BypassPullRequestAllowancesRequest = &github.BypassPullRequestAllowancesRequest{
			Users: userSliceToStringSlice(res.BypassPullRequestAllowances.Users),
			Teams: sluggerSliceToStringSlice(res.BypassPullRequestAllowances.Teams),
			Apps:  sluggerSliceToStringSlice(res.BypassPullRequestAllowances.Apps),
		}
	}

	if res.DismissalRestrictions != nil {
		users := userSliceToStringSlice(res.DismissalRestrictions.Users)
		teams := sluggerSliceToStringSlice(res.DismissalRestrictions.Teams)
		apps := sluggerSliceToStringSlice(res.DismissalRestrictions.Apps)
		req.DismissalRestrictionsRequest = &github.DismissalRestrictionsRequest{
			Users: &users,
			Teams: &teams,
			Apps:  &apps,
		}
	}

	return req
}

func userSliceToStringSlice(users []*github.User) []string {
	// nil slice throws error, explicitly create an empty slice
	userStrs := make([]string, 0) // using make
	for _, user := range users {
		userStrs = append(userStrs, user.GetLogin())
	}
	return userStrs
}

type slugger interface {
	GetSlug() string
}

func sluggerSliceToStringSlice[S slugger](items []S) []string {
	// nil slice throws error, explicitly create an empty slice
	strs := make([]string, 0)
	for _, item := range items {
		strs = append(strs, item.GetSlug())
	}
	return strs
}
