// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package pull_request provides the pull request remediation engine
package pull_request

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/template"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/google/go-github/v63/github"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	mindergh "github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	engifv1 "github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

const (
	// RemediateType is the type of the REST remediation engine
	RemediateType = "pull_request"
)

const (
	// if no Mode is specified, create a regular file with 0644 UNIX permissions
	ghModeNonExecFile = "100644"
	dflBranchBaseName = "minder"
	ruleIDHashLen     = 8
)

const (
	prTemplateName = "prBody"
	prBodyTmplStr  = "{{.PrText}}"
)

const (
	// TitleMaxLength is the maximum number of bytes for the title
	TitleMaxLength = 256
	// branchTitleMaxLength is the limit for the HTML-escaped title that the
	// branch name is built from. It is the limit earlier versions applied to
	// the escaped title, so the branch name is the same as theirs, and a title
	// they could not render fails here as it did there.
	branchTitleMaxLength = TitleMaxLength

	// BodyMaxLength is the maximum number of bytes for the body
	BodyMaxLength = 5120
)

type pullRequestMetadata struct {
	Number int `json:"pr_number,omitempty"`
	// CloseAttempts counts the closes in a row that failed with a transient
	// error. The ID is dropped once it reaches mindergh.MaxCloseAttempts.
	CloseAttempts int `json:"close_attempts,omitempty"`
}

// Remediator is the remediation engine for the Pull Request remediation type
type Remediator struct {
	ghCli      provifv1.GitHub
	actionType interfaces.ActionType
	setting    models.ActionOpt

	prCfg                *pb.RuleType_Definition_Remediate_PullRequestRemediation
	modificationRegistry modificationRegistry

	titleTemplate       *util.SafeTemplate
	branchTitleTemplate *util.SafeTemplate
	bodyTemplate        *util.SafeTemplate
}

type paramsPR struct {
	ingested     *engifv1.Ingested
	repo         *pb.Repository
	title        string
	branch       string
	legacyBranch string
	modifier     fsModifier
	body         string
	metadata     *pullRequestMetadata
	prevStatus   *db.ListRuleEvaluationsByProfileIdRow
}

// NewPullRequestRemediate creates a new PR remediation engine
func NewPullRequestRemediate(
	actionType interfaces.ActionType,
	prCfg *pb.RuleType_Definition_Remediate_PullRequestRemediation,
	ghCli provifv1.GitHub,
	setting models.ActionOpt,
) (*Remediator, error) {
	err := prCfg.Validate()
	if err != nil {
		return nil, fmt.Errorf("pull request remediation config is invalid: %w", err)
	}

	// A title is plain text, so it is not HTML-escaped. The body is Markdown
	// and is.
	titleTmpl, err := util.NewSafeTextTemplate(&prCfg.Title, "title")
	if err != nil {
		return nil, fmt.Errorf("cannot parse title template: %w", err)
	}

	// The branch name is still built from the HTML-escaped title, as it was
	// when the title itself was HTML-escaped, so that a PR opened by an
	// earlier version is found instead of opening another one.
	branchTitleTmpl, err := util.NewSafeHTMLTemplate(&prCfg.Title, "branch-title")
	if err != nil {
		return nil, fmt.Errorf("cannot parse title template: %w", err)
	}

	bodyTmpl, err := util.NewSafeHTMLTemplate(&prCfg.Body, "body")
	if err != nil {
		return nil, fmt.Errorf("cannot parse body template: %w", err)
	}

	modRegistry := newModificationRegistry()
	modRegistry.registerBuiltIn()

	return &Remediator{
		ghCli:                ghCli,
		prCfg:                prCfg,
		actionType:           actionType,
		modificationRegistry: modRegistry,
		setting:              setting,

		titleTemplate:       titleTmpl,
		branchTitleTemplate: branchTitleTmpl,
		bodyTemplate:        bodyTmpl,
	}, nil
}

// PrTemplateParams is the parameters for the PR templates
type PrTemplateParams struct {
	// Entity is the entity to be evaluated
	Entity any
	// Profile are the parameters to be used in the template
	Profile map[string]any
	// Params are the rule instance parameters
	Params map[string]any
	// EvalResultOutput is the data output by the rule evaluation engine
	EvalResultOutput any
}

// Class returns the action type of the remediation engine
func (r *Remediator) Class() interfaces.ActionType {
	return r.actionType
}

// Type returns the action subtype of the remediation engine
func (*Remediator) Type() string {
	return RemediateType
}

// GetOnOffState returns the alert action state read from the profile
func (r *Remediator) GetOnOffState() models.ActionOpt {
	return models.ActionOptOrDefault(r.setting, models.ActionOptOff)
}

// Do perform the remediation
func (r *Remediator) Do(
	ctx context.Context,
	cmd interfaces.ActionCmd,
	ent proto.Message,
	params interfaces.ActionsParams,
	metadata *json.RawMessage,
) (json.RawMessage, error) {
	p, err := r.getParamsForPRRemediation(ctx, ent, params, metadata)
	if err != nil {
		return nil, fmt.Errorf("cannot get PR remediation params: %w", err)
	}
	var remErr error
	switch r.setting {
	case models.ActionOptOn:
		return r.run(ctx, cmd, ent, params, p)
	case models.ActionOptDryRun:
		return r.dryRun(ctx, cmd, ent, params, p)
	case models.ActionOptOff, models.ActionOptUnknown:
		remErr = errors.New("unexpected action")
	}
	return nil, remErr
}

// getParamsForPRRemediation returns what every command needs: the repository,
// the stored remediation metadata and the previous status.
func (*Remediator) getParamsForPRRemediation(
	ctx context.Context,
	ent proto.Message,
	params interfaces.ActionsParams,
	metadata *json.RawMessage,
) (*paramsPR, error) {
	logger := zerolog.Ctx(ctx)

	repo, ok := ent.(*pb.Repository)
	if !ok {
		return nil, fmt.Errorf("expected repository, got %T", ent)
	}

	// Unmarshal the existing remediation metadata, if any
	meta := &pullRequestMetadata{}
	if metadata != nil {
		err := json.Unmarshal(*metadata, meta)
		if err != nil {
			// There's nothing saved apparently, so no need to fail here, but do log the error
			logger.Debug().Msgf("error unmarshalling remediation metadata: %v", err)
		}
	}
	return &paramsPR{
		repo:       repo,
		metadata:   meta,
		prevStatus: params.GetEvalStatusFromDb(),
	}, nil
}

// renderPRParams returns a copy of p with the PR title, body and file changes
// filled in. Only ActionCmdOn needs these: turn_off and do_nothing work from the
// stored PR number, and rendering can fail for them because EvalResultOutput is
// nil once the rule passes.
func (r *Remediator) renderPRParams(
	ctx context.Context,
	ent proto.Message,
	params interfaces.ActionsParams,
	p paramsPR,
) (*paramsPR, error) {
	tmplParams := &PrTemplateParams{
		Entity:  ent,
		Profile: params.GetRule().Def,
		Params:  params.GetRule().Params,
	}

	if params.GetEvalResult() != nil {
		tmplParams.EvalResultOutput = params.GetEvalResult().Output
	}

	p.ingested = params.GetIngestResult()
	if p.ingested == nil || p.ingested.Fs == nil || p.ingested.Storer == nil {
		return nil, errors.New("ingested filesystem is nil or no git repo was ingested")
	}

	var err error
	p.title, err = r.titleTemplate.Render(ctx, tmplParams, TitleMaxLength)
	if err != nil {
		return nil, fmt.Errorf("cannot execute title template: %w", err)
	}
	branchTitle, err := r.branchTitleTemplate.Render(ctx, tmplParams, branchTitleMaxLength)
	if err != nil {
		return nil, fmt.Errorf("cannot execute title template for the branch name: %w", err)
	}
	rule := params.GetRule()
	p.branch = branchBaseName(branchTitle, rule.Name, rule.ID)
	if rule.ID != uuid.Nil {
		p.legacyBranch = branchBaseName(branchTitle, rule.Name, uuid.Nil)
	}

	p.modifier, err = r.modificationRegistry.getModification(getMethod(r.prCfg), &modificationConstructorParams{
		prCfg: r.prCfg,
		ghCli: r.ghCli,
		// Modifications must not follow symbolic links in the repository; git
		// itself keeps the unwrapped filesystem.
		bfs: newNoFollowFs(p.ingested.Fs),
		def: params.GetRule().Def,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot get modification: %w", err)
	}

	err = p.modifier.createFsModEntries(ctx, ent, params)
	if err != nil {
		return nil, fmt.Errorf("cannot create PR entries: %w", err)
	}

	p.body, err = r.getPrBodyText(ctx, tmplParams)
	if err != nil {
		return nil, fmt.Errorf("cannot create PR full body text: %w", err)
	}
	return &p, nil
}

func (r *Remediator) dryRun(
	ctx context.Context,
	cmd interfaces.ActionCmd,
	ent proto.Message,
	params interfaces.ActionsParams,
	p *paramsPR,
) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx).With().Str("repo", p.repo.String()).Logger()
	// Process the command
	switch cmd {
	case interfaces.ActionCmdOn:
		rendered, err := r.renderPRParams(ctx, ent, params, *p)
		if err != nil {
			return nil, fmt.Errorf("cannot get PR remediation params: %w", err)
		}
		// TODO: jsonize too
		logger.Info().Msgf("title:\n%s\n", rendered.title)
		logger.Info().Msgf("body:\n%s\n", rendered.body)

		if err := rendered.modifier.writeSummary(os.Stdout); err != nil {
			if errors.Is(err, errNoSummaryEntries) {
				return nil, fmt.Errorf("nothing to change: %w", enginerr.ErrActionFailed)
			}
			return nil, fmt.Errorf("cannot write summary: %w", err)
		}
		return nil, fmt.Errorf("dry run, no changes applied: %w", enginerr.ErrActionSkipped)
	case interfaces.ActionCmdOff:
		if p.metadata == nil || p.metadata.Number == 0 {
			// We cannot do anything without a PR number, so we assume that closing this is a success
			return nil, fmt.Errorf("no pull request number provided: %w", enginerr.ErrActionSkipped)
		}
		endpoint := fmt.Sprintf("repos/%v/%v/pulls/%d", p.repo.GetOwner(), p.repo.GetName(), p.metadata.Number)
		body := "{\"state\": \"closed\"}"
		curlCmd, err := util.GenerateCurlCommand(ctx, "PATCH", r.ghCli.GetBaseURL(), endpoint, body)
		if err != nil {
			return nil, fmt.Errorf("cannot generate curl command to close a pull request: %w", err)
		}
		logger.Info().Msgf("run the following curl command: \n%s\n", curlCmd)
		return nil, fmt.Errorf("dry run, no changes applied: %w", enginerr.ErrActionSkipped)
	case interfaces.ActionCmdDoNothing:
		return r.runDoNothing(ctx, p)
	}
	return nil, fmt.Errorf("unimplemented action command: %w", enginerr.ErrActionSkipped)
}
func (r *Remediator) runOn(
	ctx context.Context,
	p *paramsPR,
) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx).With().Str("repo", p.repo.String()).Logger()
	repo, err := git.Open(p.ingested.Storer, p.ingested.Fs)
	if err != nil {
		return nil, fmt.Errorf("cannot open git repo: %w", err)
	}

	wt, err := repo.Worktree()
	if err != nil {
		return nil, fmt.Errorf("cannot get worktree: %w", err)
	}

	logger.Debug().Msg("Getting authenticated user details")
	email, err := r.ghCli.GetPrimaryEmail(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot get primary email: %w", err)
	}

	currentHeadReference, err := repo.Head()
	if err != nil {
		return nil, fmt.Errorf("cannot get current HEAD: %w", err)
	}
	currHeadName := currentHeadReference.Name()

	// This resets the worktree so we don't corrupt the ingest cache (at least the main/originally-fetched branch).
	// This also makes sure, all new remediations check out from main branch rather than prev remediation branch.
	defer checkoutToOriginallyFetchedBranch(&logger, wt, currHeadName)

	logger.Debug().Str("branch", p.branch).Msg("Checking out branch")
	if err := checkoutNewRemediationBranch(repo, wt, p.branch); err != nil {
		return nil, err
	}

	logger.Debug().Msg("Creating file entries")
	changeEntries, err := p.modifier.modifyFs()
	if err != nil {
		return nil, fmt.Errorf("cannot modifyFs: %w", err)
	}
	if len(changeEntries) == 0 {
		return nil, fmt.Errorf("nothing to change: %w", enginerr.ErrActionFailed)
	}

	logger.Debug().Msg("Staging changes")
	if err := stageChanges(wt, changeEntries); err != nil {
		return nil, err
	}

	logger.Debug().Msg("Committing changes")
	_, err = wt.Commit(p.title, &git.CommitOptions{
		Author: &object.Signature{
			Name:  userNameForCommit(ctx, r.ghCli),
			Email: email,
			When:  time.Now(),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("cannot commit: %w", err)
	}

	refspec := refFromBranch(p.branch)

	l := logger.With().Str("branchBaseName", p.branch).Logger()

	// Check if a PR already exists for this branch (or a tracked legacy branch
	// opened before rule-ID scoping was added).
	prNumber, err := getPRNumberFromBranch(ctx, r.ghCli, p.repo, p.branch, p.legacyBranch, p.metadata)
	if err != nil {
		// We can't tell whether a PR already uses the branch, and pushing
		// would force-push over it.
		listErr := fmt.Errorf("cannot list pull requests: %w", err)
		if !mindergh.IsTransientError(err) {
			return nil, fmt.Errorf("%w, %w", listErr, enginerr.ErrActionFailed)
		}
		// A plain error is stored as remediation status "error", so the
		// next evaluation retries after the cooloff.
		return nil, listErr
	}

	// If no PR exists, push the branch and create a PR
	if prNumber == 0 {
		err = pushBranch(ctx, repo, refspec, r.ghCli)
		if err != nil {
			return nil, fmt.Errorf("cannot push branch: %w", err)
		}

		pr, err := r.ghCli.CreatePullRequest(
			ctx, p.repo.GetOwner(), p.repo.GetName(),
			p.title, p.body,
			refspec,
			currHeadName.Short(),
		)
		if err != nil {
			return nil, fmt.Errorf("cannot create pull request: %w, %w", err, enginerr.ErrActionFailed)
		}
		// Return the new PR number
		prNumber = pr.GetNumber()
		l = l.With().Str("pr_origin", "newly_created").Logger()
	} else {
		l = l.With().Str("pr_origin", "already_existed").Logger()
	}

	newMeta, err := json.Marshal(pullRequestMetadata{Number: prNumber})
	if err != nil {
		return nil, fmt.Errorf("error marshalling pull request remediation metadata json: %w", err)
	}
	// Success - return the new metadata for storing the pull request number
	l.Info().Int("pr_number", prNumber).Msg("pull request remediation completed")
	return newMeta, enginerr.ErrActionPending
}

const (
	// prListPageSize is the largest page GitHub returns for the pull
	// request list API.
	prListPageSize = 100
	// prListMaxPages bounds the lookup at 5,000 open pull requests.
	prListMaxPages = 50
)

func getPRNumberFromBranch(
	ctx context.Context,
	cli provifv1.GitHub,
	repo *pb.Repository,
	branchName string,
	legacyBranchName string,
	meta *pullRequestMetadata,
) (int, error) {
	opts := &github.PullRequestListOptions{
		// TODO: This is not working as expected, need to fix this
		// Head: fmt.Sprintf("%s:%s", repo.GetOwner(), branchName),
		State:       "open",
		ListOptions: github.ListOptions{PerPage: prListPageSize},
	}
	var ret int
	trackedPR := cmp.Or(meta, &pullRequestMetadata{}).Number
	// Check every page: a remediation PR missed past the first page would
	// be force-pushed over (#7592).
	for page := 1; ; page++ {
		if page > prListMaxPages {
			return 0, fmt.Errorf("more than %d pages of open pull requests", prListMaxPages)
		}
		opts.Page = page
		openPrs, err := cli.ListPullRequests(ctx, repo.GetOwner(), repo.GetName(), opts)
		if err != nil {
			return 0, err
		}
		for _, pr := range openPrs {
			if !isSameRepoPR(pr) {
				continue
			}
			if pr.GetHead().GetRef() == branchName {
				return pr.GetNumber(), nil
			}
			if pr.GetHead().GetRef() == legacyBranchName && pr.GetNumber() == trackedPR {
				ret = pr.GetNumber()
			}
		}
		if len(openPrs) < prListPageSize {
			return ret, nil
		}
	}
}

// isSameRepoPR reports whether the head branch of pr is in the repository the
// pull request targets. Minder pushes its branches there, so a pull request
// from a fork is never its own, whatever the branch is called. The head
// repository is missing when a fork was deleted.
func isSameRepoPR(pr *github.PullRequest) bool {
	return pr.GetHead().GetRepo().GetFullName() == pr.GetBase().GetRepo().GetFullName()
}

func (r *Remediator) runOff(
	ctx context.Context,
	p *paramsPR,
) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx).With().Str("repo", p.repo.String()).Logger()

	if p.metadata == nil || p.metadata.Number == 0 {
		// We cannot do anything without a PR number, so we assume that closing this is a success
		return nil, fmt.Errorf("no pull request number provided: %w", enginerr.ErrActionSkipped)
	}

	pr, err := r.ghCli.ClosePullRequest(ctx, p.repo.GetOwner(), p.repo.GetName(), p.metadata.Number)
	if err != nil {
		closeErr := fmt.Errorf("error closing pull request %d: %w, %w", p.metadata.Number, err, enginerr.ErrActionFailed)
		p.metadata.CloseAttempts++
		if !mindergh.ShouldRetry(err, p.metadata.CloseAttempts) {
			// Retrying won't help, or has already failed too often, so drop the
			// pull request number and don't try again.
			return nil, closeErr
		}
		// Keep the pull request number, so the next evaluation retries the close.
		meta, mErr := json.Marshal(p.metadata)
		if mErr != nil {
			return nil, fmt.Errorf("error marshalling pull request remediation metadata json: %w", mErr)
		}
		return meta, closeErr
	}
	logger.Info().Int("pr_number", pr.GetNumber()).Msg("pull request closed")
	return nil, enginerr.ErrActionSkipped
}

func (r *Remediator) run(
	ctx context.Context,
	cmd interfaces.ActionCmd,
	ent proto.Message,
	params interfaces.ActionsParams,
	p *paramsPR,
) (json.RawMessage, error) {
	// Process the command
	switch cmd {
	case interfaces.ActionCmdOn:
		rendered, err := r.renderPRParams(ctx, ent, params, *p)
		if err != nil {
			return nil, fmt.Errorf("cannot get PR remediation params: %w", err)
		}
		return r.runOn(ctx, rendered)
	case interfaces.ActionCmdOff:
		return r.runOff(ctx, p)
	case interfaces.ActionCmdDoNothing:
		return r.runDoNothing(ctx, p)
	}
	return nil, enginerr.ErrActionSkipped
}

func pushBranch(ctx context.Context, repo *git.Repository, refspec string, gh provifv1.GitHub) error {
	var b bytes.Buffer
	pushOptions := &git.PushOptions{
		RemoteName: guessRemote(repo),
		Force:      true,
		RefSpecs: []config.RefSpec{
			config.RefSpec(
				fmt.Sprintf("+%s:%s", refspec, refspec),
			),
		},
		Progress: &b,
	}
	err := gh.AddAuthToPushOptions(ctx, pushOptions)
	if err != nil {
		return fmt.Errorf("cannot add auth to push options: %w", err)
	}

	err = repo.PushContext(ctx, pushOptions)
	if err != nil {
		return fmt.Errorf("cannot push: %w", err)
	}
	zerolog.Ctx(ctx).Debug().Msgf("Push output: %s", b.String())
	return nil
}

func guessRemote(gitRepo *git.Repository) string {
	remotes, err := gitRepo.Remotes()
	if err != nil {
		return ""
	}

	if len(remotes) == 0 {
		return ""
	}

	for _, remote := range remotes {
		if remote.Config().Name == "origin" {
			return remote.Config().Name
		}
	}

	return remotes[0].Config().Name
}

func refFromBranch(branchFrom string) string {
	return fmt.Sprintf("refs/heads/%s", branchFrom)
}

func branchBaseName(prTitle, ruleName string, ruleID uuid.UUID) string {
	parts := []string{dflBranchBaseName}
	if ruleName != "" {
		parts = append(parts, strings.ReplaceAll(strings.ToLower(ruleName), " ", "_"))
	}
	if ruleID != uuid.Nil {
		parts = append(parts, shortRuleIDHash(ruleID))
	}
	parts = append(parts, strings.ReplaceAll(strings.ToLower(prTitle), " ", "_"))
	return sanitizeBranchName(strings.Join(parts, "_"))
}

func shortRuleIDHash(ruleID uuid.UUID) string {
	sum := sha256.Sum256(ruleID[:])
	return hex.EncodeToString(sum[:])[:ruleIDHashLen]
}

// sanitizeBranchName returns name unchanged when git accepts it as a branch
// name, so branches opened by earlier versions of Minder are still found.
// Otherwise it replaces every character other than a-z, 0-9 and '_' with '_'.
func sanitizeBranchName(name string) string {
	if plumbing.NewBranchReferenceName(name).Validate() == nil {
		return name
	}
	return strings.Map(func(r rune) rune {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, name)
}

func userNameForCommit(ctx context.Context, gh provifv1.GitHub) string {
	var name string

	// we ignore errors here, as we can still create a commit without a name
	// and errors are checked when getting the primary email
	name, _ = gh.GetName(ctx)
	if name == "" {
		name, _ = gh.GetLogin(ctx)
	}
	return name
}

func (r *Remediator) getPrBodyText(ctx context.Context, tmplParams *PrTemplateParams) (string, error) {
	body := new(bytes.Buffer)
	if err := r.bodyTemplate.Execute(ctx, body, tmplParams, BodyMaxLength); err != nil {
		return "", fmt.Errorf("cannot execute body template: %w", err)
	}

	prFullBodyText, err := createReviewBody(body.String())
	if err != nil {
		return "", fmt.Errorf("cannot create PR full body text: %w", err)
	}

	return prFullBodyText, nil
}

func getMethod(prCfg *pb.RuleType_Definition_Remediate_PullRequestRemediation) string {
	if prCfg.Method == "" {
		return minderContentModification
	}

	return prCfg.Method
}

func createReviewBody(prText string) (string, error) {
	tmpl, err := template.New(prTemplateName).Option("missingkey=error").Parse(prBodyTmplStr)
	if err != nil {
		return "", err
	}

	data := struct {
		PrText string
	}{
		PrText: prText,
	}

	// Execute the template
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}

	return buf.String(), nil
}

func checkoutNewRemediationBranch(
	repo *git.Repository,
	wt *git.Worktree,
	branchName string,
) error {
	branchRef := plumbing.NewBranchReferenceName(branchName)
	// Pre-check lifted from go-git's Worktree.createBranch because go-git v5
	// (and v6's checkBranchAbsent) returns an untyped formatted error string
	// ("a branch named %q already exists") rather than a sentinel error. If a
	// future go-git version exposes a typed/sentinel error, this check can be
	// replaced by matching the error from wt.Checkout directly.
	_, err := repo.Storer.Reference(branchRef)
	if err == nil {
		return fmt.Errorf(
			"remediation branch %q already exists in local clone (branch name collision): %w",
			branchName, enginerr.ErrActionFailed,
		)
	}
	if !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return fmt.Errorf("cannot inspect remediation branch %q: %w", branchName, err)
	}

	if err := wt.Checkout(&git.CheckoutOptions{
		Branch: branchRef,
		Create: true,
	}); err != nil {
		return fmt.Errorf("cannot checkout branch: %w", err)
	}
	return nil
}

func checkoutToOriginallyFetchedBranch(
	logger *zerolog.Logger,
	wt *git.Worktree,
	originallyFetchedBranch plumbing.ReferenceName,
) {
	err := wt.Checkout(&git.CheckoutOptions{
		Branch: originallyFetchedBranch,
		Force:  true,
	})
	if err != nil {
		logger.Err(err).Msg(
			"unable to checkout to the previous head, this can corrupt the ingest cache, should not happen",
		)
		return
	}

	// Clean any untracked files or directories left over from the failed or
	// aborted remediation so they don't leak into subsequent evaluations.
	status, err := wt.Status()
	if err == nil {
		for file, fileStatus := range status {
			if fileStatus.Worktree == git.Untracked {
				if removeErr := wt.Filesystem.Remove(file); removeErr != nil {
					logger.Debug().Err(removeErr).Str("file", file).Msg("unable to remove untracked file")
				}
			}
		}
	} else {
		logger.Err(err).Msg("unable to get worktree status for cleanup")
	}

	logger.Info().Msg(fmt.Sprintf("checked out back to %s branch", originallyFetchedBranch))
}

// runDoNothing returns the previous remediation status
func (*Remediator) runDoNothing(ctx context.Context, p *paramsPR) (json.RawMessage, error) {
	logger := zerolog.Ctx(ctx).With().Str("repo", p.repo.String()).Logger()

	logger.Debug().Msg("Running do nothing")

	// Return the previous remediation status.
	err := dbadapter.RemediationStatusAsError(p.prevStatus)
	// If there is a valid remediation metadata, return it too
	if p.prevStatus != nil {
		if p.prevStatus.RemStatus == db.RemediationStatusTypesError && p.prevStatus.RemDetails != "" {
			return p.prevStatus.RemMetadata, errors.New(p.prevStatus.RemDetails)
		}
		return p.prevStatus.RemMetadata, err
	}
	// If there is no remediation metadata, return nil as the metadata and the error
	return nil, err
}

func stageChanges(wt *git.Worktree, entries []*fsEntry) error {
	for _, entry := range entries {
		if entry.Delete {
			if _, err := wt.Remove(entry.Path); err != nil {
				return fmt.Errorf("cannot stage deletion of %s: %w", entry.Path, err)
			}
			continue
		}
		if _, err := wt.Add(entry.Path); err != nil {
			return fmt.Errorf("cannot add file %s: %w", entry.Path, err)
		}
	}
	return nil
}
