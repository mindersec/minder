// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package pull_request provides the pull request remediation engine
package pull_request

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/osfs"
	billyutil "github.com/go-git/go-billy/v5/util"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/google/go-github/v63/github"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	mockghclient "github.com/mindersec/minder/internal/providers/github/mock"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/errors"
	interfaces2 "github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
)

const (
	repoOwner   = "stacklok"
	repoName    = "minder"
	dflBranchTo = "main"

	commitTitle = "Add Dependabot configuration for gomod"
	prBody      = `Adds Dependabot configuration for gomod`

	specialCharsEcosystem        = `"npm" & c++ <2.0 (it's old)`
	specialCharsEcosystemEscaped = `&#34;npm&#34; &amp; c&#43;&#43; &lt;2.0 (it&#39;s old)`

	authorLogin = "stacklok-bot"
	authorEmail = "bot@stacklok.com"

	frizbeeCommitTitle        = "Replace tags with sha"
	frizbeePrBody             = `This PR replaces tags with sha`
	frizbeePrBodyWithExcludes = `This PR replaces tags with sha`

	yqCommitTitle = "Replace dangerous PR events"
	yqPrBody      = `This PR replaces dangerous PR events`

	actionWithTags = `
on:
  workflow_call:
jobs:
  build:
    name: Verify build
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4 # v3.5.0
      - name: Extract version of Go to use
        run: echo "GOVERSION=$(sed -n 's/^go \([0-9.]*\)/\1/p' go.mod)" >> $GITHUB_ENV
      - uses: actions/setup-go@v5 # v4.0.0
        with:
          go-version-file: 'go.mod'
      - name: build
        run: make build
`
	checkoutV4Ref = "da39a3ee5e6b4b0d3255bfef95601890afd80709"
	setupV5Ref    = "1041e57c2fac284bdb7827ce55c6e3cb609e97b9"
)

var TestActionTypeValid interfaces.ActionType = "remediate-test"

var (
	// With the Dependabot title, 243 bytes, and 283 once each "+" is
	// escaped as "&#43;".
	longSpecialCharsEcosystem = "c" + strings.Repeat("+", 10) + strings.Repeat("x", 199)
)

func dependabotPrRem() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
		Method: "minder.content",
		Title:  "Add Dependabot configuration for {{.Profile.package_ecosystem }}",
		Body:   "Adds Dependabot configuration for {{.Profile.package_ecosystem }}",
		Contents: []*pb.RuleType_Definition_Remediate_PullRequestRemediation_Content{
			{
				Path:    ".github/dependabot.yml",
				Content: "dependabot config for {{ .EvalResultOutput.ViolationMsg }}",
			},
			{
				Path:    "README.md",
				Content: "This project uses dependabot for {{ .Profile.package_ecosystem }}",
			},
		},
	}
}

func frizbeePrRem() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
		Method: "minder.actions.replace_tags_with_sha",
		Title:  frizbeeCommitTitle,
		Body:   "This PR replaces tags with sha",
	}
}

func frizbeePrRemWithExcludes(e []string) *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
		Method: "minder.actions.replace_tags_with_sha",
		Title:  frizbeeCommitTitle,
		Body:   "This PR replaces tags with sha",
		ActionsReplaceTagsWithSha: &pb.RuleType_Definition_Remediate_PullRequestRemediation_ActionsReplaceTagsWithSha{
			Exclude: e,
		},
	}
}

func deletePrRem() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return deletePrRemWithPattern(".github/workflows/*.yml")
}

func deletePrRemWithPattern(pattern string) *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return deletePrRemWithPatterns(pattern)
}

func deletePrRemWithPatterns(patterns ...string) *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	vals := make([]*structpb.Value, 0, len(patterns))
	for _, pattern := range patterns {
		vals = append(vals, structpb.NewStructValue(&structpb.Struct{
			Fields: map[string]*structpb.Value{
				"pattern": structpb.NewStringValue(pattern),
				"type":    structpb.NewStringValue("glob"),
			},
		}))
	}

	return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
		Method: "minder.delete",
		Title:  "Delete workflow files",
		Body:   "This PR deletes workflow files",
		Params: &structpb.Struct{
			Fields: map[string]*structpb.Value{
				"patterns": {
					Kind: &structpb.Value_ListValue{
						ListValue: &structpb.ListValue{
							Values: vals,
						},
					},
				},
			},
		},
	}
}

func yqPrRem() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
		Method: "minder.yq.evaluate",
		Title:  yqCommitTitle,
		Body:   yqPrBody,
		Params: &structpb.Struct{
			Fields: map[string]*structpb.Value{
				"expression": {
					Kind: &structpb.Value_StringValue{
						StringValue: ".on = \"workflow_dispatch\"",
					},
				},
				"patterns": {
					Kind: &structpb.Value_ListValue{
						ListValue: &structpb.ListValue{
							Values: []*structpb.Value{
								structpb.NewStructValue(&structpb.Struct{
									Fields: map[string]*structpb.Value{
										"pattern": structpb.NewStringValue(".github/workflows/*.yml"),
										"type":    structpb.NewStringValue("glob"),
									},
								}),
								structpb.NewStructValue(&structpb.Struct{
									Fields: map[string]*structpb.Value{
										"pattern": structpb.NewStringValue(".github/workflows/*.yaml"),
										"type":    structpb.NewStringValue("glob"),
									},
								}),
							},
						},
					},
				},
			},
		},
	}
}

func yqEvalOutputPrRem() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
	return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
		Method: "minder.yq.evaluate",
		Title:  "Patch workflows selected by evaluation output",
		Body:   "This PR patches workflows selected by evaluation output",
		Params: &structpb.Struct{
			Fields: map[string]*structpb.Value{
				"expression": structpb.NewStringValue(`.on = "workflow_dispatch"`),
				"patterns": structpb.NewListValue(&structpb.ListValue{
					Values: []*structpb.Value{
						structpb.NewStructValue(&structpb.Struct{
							Fields: map[string]*structpb.Value{
								"pattern": structpb.NewStringValue(`{{ toJson .EvalResultOutput.files }}`),
								"type":    structpb.NewStringValue("eval_output"),
							},
						}),
					},
				}),
			},
		},
	}
}

type remediateArgs struct {
	remAction  models.ActionOpt
	ent        protoreflect.ProtoMessage
	pol        map[string]any
	params     map[string]any
	ruleID     uuid.UUID
	ruleName   string
	evalOutput any
}

func createTestRemArgs() *remediateArgs {
	return &remediateArgs{
		remAction: models.ActionOptOn,
		ent: &pb.Repository{
			Owner: repoOwner,
			Name:  repoName,
		},
		pol: map[string]any{
			"package_ecosystem": "gomod",
			"schedule_interval": "30 4-6 * * *",
		},
		params: map[string]any{
			// explicitly test non-default branch
			"branch": "dependabot/gomod",
		},
	}
}

func createTestRemArgsWithExcludes() *remediateArgs {
	return &remediateArgs{
		remAction: models.ActionOptOn,
		ent: &pb.Repository{
			Owner: repoOwner,
			Name:  repoName,
		},
		pol: map[string]any{
			"exclude": []any{"actions/setup-go@v5"},
		},
		params: map[string]any{
			// explicitly test non-default branch
			"branch": "dependabot/gomod",
		},
	}
}

func happyPathMockSetup(mockGitHub *mockghclient.MockGitHub) {
	// no pull request so far
	mockGitHub.EXPECT().
		ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).Return([]*github.PullRequest{}, nil)
	mockGitHub.EXPECT().
		GetName(gomock.Any()).Return("stacklok-bot", nil)
	mockGitHub.EXPECT().
		GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
	mockGitHub.EXPECT().
		AddAuthToPushOptions(gomock.Any(), gomock.Any()).Return(nil)
}

func resolveActionMockSetup(t *testing.T, mockGitHub *mockghclient.MockGitHub, url, ref string) {
	t.Helper()

	mockGitHub.EXPECT().
		NewRequest(http.MethodGet, url, nil).
		Return(&http.Request{}, nil)

	checkoutRef := github.Reference{
		Object: &github.GitObject{
			SHA:  github.String(ref),
			Type: github.String("commit"),
		},
	}
	jsonCheckoutRef, err := json.Marshal(checkoutRef)
	require.NoError(t, err, "unexpected error marshalling checkout ref")

	mockGitHub.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			Body:       io.NopCloser(bytes.NewBuffer(jsonCheckoutRef)),
			StatusCode: http.StatusOK,
		}, nil)
}

func mockRepoSetup(t *testing.T, postSetupHooks ...hookFunc) (*git.Repository, error) {
	t.Helper()

	upstream, err := mockUpstreamSetup(t, postSetupHooks...)
	if err != nil {
		return nil, err
	}

	clone, err := mockCloneSetup(upstream)
	if err != nil {
		return nil, err
	}

	return clone, nil
}

type hookFunc func(*git.Repository) error

func mockUpstreamSetup(t *testing.T, postSetupHooks ...hookFunc) (*git.Repository, error) {
	t.Helper()

	// On macOS (and other platforms where /var or /tmp is a symlink to /private/var),
	// git resolves symlinks when cloning via file:// URLs. We evaluate symlinks here so
	// the path matches what git computes and Billy's bound OS filesystem (WithBoundOS)
	// does not reject it as escaping the base directory.
	tmpdir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		return nil, err
	}
	fsStorer := filesystem.NewStorage(osfs.New(tmpdir), nil)
	// we create an OS filesystem with a bound OS so that the git repo can be
	// references as an upstream remote using file:// URL
	fs := osfs.New(tmpdir, osfs.WithBoundOS())

	// initialize the repo with a commit or else creating a branch will fail
	r, err := git.InitWithOptions(fsStorer, fs, git.InitOptions{DefaultBranch: "refs/heads/main"})
	if err != nil {
		return nil, err
	}

	wt, err := r.Worktree()
	if err != nil {
		return nil, err
	}

	// create a dummy commit or else checking out a branch fails
	// TODO(jakub): is this something to handle in the engine?
	f, err := wt.Filesystem.Create(".gitignore")
	if err != nil {
		return nil, err
	}

	_, err = f.Write([]byte("This is a test repo"))
	if err != nil {
		return nil, err
	}

	_, err = wt.Add(".gitignore")
	if err != nil {
		return nil, err
	}

	if err := wt.Filesystem.MkdirAll(".github/workflows", 0755); err != nil {
		return nil, err
	}

	f, err = wt.Filesystem.Create(".github/workflows/build.yml")
	if err != nil {
		return nil, err
	}

	_, err = f.Write([]byte(actionWithTags))
	if err != nil {
		return nil, err
	}

	_, err = wt.Add(".github/workflows/build.yml")
	if err != nil {
		return nil, err
	}

	_, err = wt.Commit("initial commit", &git.CommitOptions{
		Author: &object.Signature{
			Name:  authorLogin,
			Email: authorEmail,
			When:  time.Now(),
		},
	})
	if err != nil {
		return nil, err
	}

	for _, hook := range postSetupHooks {
		if err := hook(r); err != nil {
			return nil, err
		}
	}

	return r, nil
}

func mockCloneSetup(upstream *git.Repository) (*git.Repository, error) {
	mfs := memfs.New()
	memStorer := memory.NewStorage()

	upstreamWt, err := upstream.Worktree()
	if err != nil {
		return nil, err
	}

	upstreamRoot := upstreamWt.Filesystem.Root()
	clonePath := filepath.ToSlash(upstreamRoot)
	if !strings.HasPrefix(clonePath, "/") {
		clonePath = "/" + clonePath
	}
	cloneURL := (&url.URL{Scheme: "file", Path: clonePath}).String()
	clone, err := git.Clone(memStorer, mfs, &git.CloneOptions{
		URL: cloneURL,
	})
	if err != nil {
		return nil, err
	}

	return clone, nil
}

func defaultMockRepoSetup(t *testing.T) (*git.Repository, error) {
	t.Helper()

	return mockRepoSetup(t)
}

func mockRepoSetupWithBranch(t *testing.T) (*git.Repository, error) {
	t.Helper()

	return mockRepoSetup(t, func(repo *git.Repository) error {
		headRef, err := repo.Head()
		if err != nil {
			return err
		}

		// for some reason just checkout the new branch was throwing a panic
		// this is just a convoluted way of creating a new branch
		ref := plumbing.NewHashReference(
			plumbing.ReferenceName(
				refFromBranch(branchBaseName(commitTitle, "", uuid.Nil)),
			),
			headRef.Hash())

		return repo.Storer.SetReference(ref)
	})
}

// TestBranchTitleMatchesEarlierVersions checks that the title the branch name is
// built from is rendered as earlier versions rendered the title: HTML-escaped,
// with the same size limit. An open PR is found by its branch, so a different
// branch name would open a second PR.
func TestBranchTitleMatchesEarlierVersions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		ecosystem string
		want      string
		wantErr   error
	}{
		{
			name:      "plain value",
			ecosystem: "gomod",
			want:      commitTitle,
		},
		{
			name:      "value with special characters",
			ecosystem: specialCharsEcosystem,
			want:      "Add Dependabot configuration for " + specialCharsEcosystemEscaped,
		},
		{
			// Earlier versions failed to render this title, so no branch
			// for it can exist.
			name:      "escaped title over the limit",
			ecosystem: longSpecialCharsEcosystem,
			wantErr:   util.ErrExceededSizeLimit,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r, err := NewPullRequestRemediate(TestActionTypeValid, dependabotPrRem(), nil, models.ActionOptOn)
			require.NoError(t, err)

			tmplParams := &PrTemplateParams{
				Profile: map[string]any{"package_ecosystem": tt.ecosystem},
			}
			title, err := r.titleTemplate.Render(context.Background(), tmplParams, TitleMaxLength)
			require.NoError(t, err, "the title itself fits")
			require.Equal(t, "Add Dependabot configuration for "+tt.ecosystem, title)

			got, err := r.branchTitleTemplate.Render(context.Background(), tmplParams, branchTitleMaxLength)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

// TestBranchNamesUseEscapedTitle checks that both the rule-ID branch and the
// legacy branch are built from the HTML-escaped title, while the PR title is
// plain text. The legacy branch must match the branch a PR opened before
// rule-ID scoping was given, and those were named after the escaped title.
func TestBranchNamesUseEscapedTitle(t *testing.T) {
	t.Parallel()

	r, err := NewPullRequestRemediate(TestActionTypeValid, dependabotPrRem(), nil, models.ActionOptOn)
	require.NoError(t, err)

	ruleID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	params := &interfaces.EvalStatusParams{
		Rule: &models.RuleInstance{
			ID:   ruleID,
			Name: "dependabot",
			Def:  map[string]any{"package_ecosystem": specialCharsEcosystem},
		},
	}
	upstream, err := mockUpstreamSetup(t)
	require.NoError(t, err)
	clone, err := mockCloneSetup(upstream)
	require.NoError(t, err)
	wt, err := clone.Worktree()
	require.NoError(t, err)
	params.SetIngestResult(&interfaces2.Ingested{Fs: wt.Filesystem, Storer: clone.Storer})
	params.SetEvalResult(&interfaces2.EvaluationResult{Output: struct{ ViolationMsg string }{ViolationMsg: "gomod"}})

	p, err := r.renderPRParams(context.Background(), &pb.Repository{}, params, paramsPR{})
	require.NoError(t, err)

	escapedTitle := "Add Dependabot configuration for " + specialCharsEcosystemEscaped
	require.Equal(t, "Add Dependabot configuration for "+specialCharsEcosystem, p.title)
	require.Equal(t, branchBaseName(escapedTitle, "dependabot", ruleID), p.branch)
	require.Equal(t, branchBaseName(escapedTitle, "dependabot", uuid.Nil), p.legacyBranch)
}

func TestPullRequestRemediate(t *testing.T) {
	t.Parallel()

	type newPullRequestRemediateArgs struct {
		prRem      *pb.RuleType_Definition_Remediate_PullRequestRemediation
		actionType interfaces.ActionType
	}

	listUnavailable := &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusServiceUnavailable, Request: &http.Request{}}}

	tests := []struct {
		name                string
		newRemArgs          *newPullRequestRemediateArgs
		remArgs             *remediateArgs
		inputMetadata       json.RawMessage
		repoSetup           func(*testing.T) (*git.Repository, error)
		mockSetup           func(*testing.T, *mockghclient.MockGitHub)
		expectedErr         error
		expectedErrContains string
		wantInitErr         bool
		expectedMetadata    json.RawMessage
		expectedRemStatus   db.RemediationStatusTypes
	}{
		{
			name: "open a PR",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						commitTitle, prBody,
						refFromBranch(branchBaseName(commitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(42)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":42}`),
		},
		{
			// A title is plain text on GitHub, and it is also the commit
			// message, so template values must not be HTML-escaped.
			name: "open a PR whose title values are not HTML-escaped",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem: func() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
					prRem := dependabotPrRem()
					prRem.Body = prBody
					return prRem
				}(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.pol["package_ecosystem"] = specialCharsEcosystem
				return args
			}(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				happyPathMockSetup(mockGitHub)

				title := "Add Dependabot configuration for " + specialCharsEcosystem
				// The branch name is still built from the escaped title, so
				// it matches the branch of a PR from an earlier version.
				escapedTitle := "Add Dependabot configuration for " + specialCharsEcosystemEscaped
				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						title, prBody,
						refFromBranch(branchBaseName(escapedTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(42)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":42}`),
		},
		{
			name: "fail to open a PR",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						commitTitle, prBody,
						refFromBranch(branchBaseName(commitTitle, "", uuid.Nil)), dflBranchTo).
					Return(nil, fmt.Errorf("failed to create PR"))
			},
			expectedErr:      errors.ErrActionFailed,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name: "update an existing PR branch with a force-push",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: mockRepoSetupWithBranch,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						commitTitle, prBody,
						refFromBranch(branchBaseName(commitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(41)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":41}`),
		},
		{
			name: "A PR already exists, use it and don't open a new one",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return([]*github.PullRequest{
						{
							Body: github.String(prBody),
							Head: &github.PullRequestBranch{
								Ref: github.String("minder_add_dependabot_configuration_for_gomod"),
							},
							Number: github.Int(143),
						},
					}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":143}`),
		},
		{
			name: "A fork PR has the same branch name, open Minder's own PR",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return([]*github.PullRequest{
						prFrom(143, "someone/"+repoName, repoOwner+"/"+repoName,
							"minder_add_dependabot_configuration_for_gomod"),
					}, nil)
				mockGitHub.EXPECT().
					AddAuthToPushOptions(gomock.Any(), gomock.Any()).Return(nil)
				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						commitTitle, prBody,
						refFromBranch("minder_add_dependabot_configuration_for_gomod"), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(144)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":144}`),
		},
		{
			name: "Listing pull requests is unavailable, retry later",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return(nil, listUnavailable)
			},
			expectedErr:       listUnavailable,
			expectedRemStatus: db.RemediationStatusTypesError,
			expectedMetadata:  json.RawMessage(nil),
		},
		{
			name: "Listing pull requests is rejected, don't push or open a PR",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return(nil, &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusForbidden, Request: &http.Request{}}})
			},
			expectedErr:       errors.ErrActionFailed,
			expectedRemStatus: db.RemediationStatusTypesFailure,
			expectedMetadata:  json.RawMessage(nil),
		},
		{
			// A PR opened while the title was HTML-escaped is on a branch
			// named after the escaped title. It must still be found after the
			// title stopped being escaped.
			name: "A PR from an earlier version with an escaped title exists, use it",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.pol["package_ecosystem"] = "c++"
				return args
			}(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return([]*github.PullRequest{
						{
							Body: github.String(prBody),
							Head: &github.PullRequestBranch{
								Ref: github.String("minder_add_dependabot_configuration_for_c&#43;&#43;"),
							},
							Number: github.Int(42),
						},
					}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":42}`),
		},
		//
		//{
		//	name: "A branch for this PR already exists, shouldn't open a new PR, but only update the branch",
		//	newRemArgs: &newPullRequestRemediateArgs{
		//		prRem:      dependabotPrRem(),
		//		pbuild:     testGithubProviderBuilder(),
		//		actionType: TestActionTypeValid,
		//	},
		//	remArgs:   createTestRemArgs(),
		//	repoSetup: defaultMockRepoSetup,
		//	mockSetup: func(_ *testing.T, mockGitHub *mock_ghclient.MockGitHub) {
		//		// no pull requst so far
		//		mockGitHub.EXPECT().
		//			ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).Return([]*github.PullRequest{}, nil)
		//		// we need to get the user information and update the branch
		//		mockGitHub.EXPECT().
		//			GetName(gomock.Any()).Return("stacklok-bot", nil)
		//		// likewise we need to update the branch with a valid e-mail
		//		mockGitHub.EXPECT().
		//			GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
		//		mockGitHub.EXPECT().
		//			AddAuthToPushOptions(gomock.Any(), gomock.Any()).Return(nil)
		//		// this is the last call we expect to make. It returns existing PRs from this branch, so we
		//		// stop after having updated the branch
		//		mockGitHub.EXPECT().
		//			ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).Return([]*github.PullRequest{
		//			// it doesn't matter what we return here, we just need to return a non-empty list
		//			{
		//				Number: github.Int(1),
		//			},
		//		}, nil)
		//	},
		//},
		{
			name: "resolve tags using frizbee",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      frizbeePrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				resolveActionMockSetup(t, mockGitHub, "repos/actions/checkout/git/refs/tags/v4", checkoutV4Ref)
				resolveActionMockSetup(t, mockGitHub, "repos/actions/setup-go/git/refs/tags/v5", setupV5Ref)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						frizbeeCommitTitle, frizbeePrBody,
						refFromBranch(branchBaseName(frizbeeCommitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(40)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":40}`),
		},
		{
			name: "resolve tags using frizbee with excludes",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      frizbeePrRemWithExcludes([]string{"actions/setup-go@v5"}),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				resolveActionMockSetup(t, mockGitHub, "repos/actions/checkout/git/refs/tags/v4", checkoutV4Ref)
				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						frizbeeCommitTitle, frizbeePrBodyWithExcludes,
						refFromBranch(branchBaseName(frizbeeCommitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(43)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":43}`),
		},
		{
			name: "resolve tags using frizbee with excludes from rule",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      frizbeePrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgsWithExcludes(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				resolveActionMockSetup(t, mockGitHub, "repos/actions/checkout/git/refs/tags/v4", checkoutV4Ref)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						frizbeeCommitTitle, frizbeePrBodyWithExcludes,
						refFromBranch(branchBaseName(frizbeeCommitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(44)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":44}`),
		},
		{
			name: "replace PR events with YQ",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      yqPrRem(),
				actionType: TestActionTypeValid,
			},
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						yqCommitTitle, yqPrBody,
						refFromBranch(branchBaseName(yqCommitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(45)}, nil)
			},
			remArgs:          createTestRemArgs(),
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":45}`),
		},
		{
			name: "patch YQ targets from evaluation output",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      yqEvalOutputPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.evalOutput = map[string]any{
					"files": []any{".github/workflows/build.yml"},
				}
				return args
			}(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						"Patch workflows selected by evaluation output",
						"This PR patches workflows selected by evaluation output",
						refFromBranch(branchBaseName("Patch workflows selected by evaluation output", "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(48)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":48}`),
		},
		{
			name: "patch YQ with empty evaluation output has nothing to change",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      yqEvalOutputPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.evalOutput = map[string]any{
					"files": []any{},
				}
				return args
			}(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
			},
			expectedErr:         errors.ErrActionFailed,
			expectedErrContains: "nothing to change",
			expectedMetadata:    json.RawMessage(nil),
		},
		{
			name: "delete files using minder.delete",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      deletePrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						"Delete workflow files", "This PR deletes workflow files",
						refFromBranch(branchBaseName("Delete workflow files", "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(47)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":47}`),
		},
		{
			name: "delete files using minder.delete with overlapping patterns",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      deletePrRemWithPatterns(".github/workflows/*.yml", ".github/workflows/*"),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						"Delete workflow files", "This PR deletes workflow files",
						refFromBranch(branchBaseName("Delete workflow files", "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(48)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":48}`),
		},
		{
			name: "delete with no matching files has nothing to change",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      deletePrRemWithPattern(".github/workflows/*.yaml"),
				actionType: TestActionTypeValid,
			},
			remArgs:   createTestRemArgs(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(t *testing.T, mockGitHub *mockghclient.MockGitHub) {
				t.Helper()

				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
			},
			expectedErr:         errors.ErrActionFailed,
			expectedErrContains: "nothing to change",
			expectedMetadata:    json.RawMessage(nil),
		},
		{
			name: "open a PR with a rule name",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.ruleName = "my-rule"
				return args
			}(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				happyPathMockSetup(mockGitHub)

				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						commitTitle, prBody,
						refFromBranch("minder_my-rule_add_dependabot_configuration_for_gomod"), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(46)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":46}`),
		},
		{
			name: "reuse tracked legacy PR on upgrade when rule ID is set",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.ruleID = uuid.MustParse("44444444-4444-4444-4444-444444444444")
				args.ruleName = "my-rule"
				return args
			}(),
			inputMetadata: json.RawMessage(`{"pr_number":42}`),
			repoSetup:     defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return([]*github.PullRequest{{
						Number: github.Int(42),
						Head: &github.PullRequestBranch{
							Ref: github.String("minder_my-rule_add_dependabot_configuration_for_gomod"),
						},
					}}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":42}`),
		},
		{
			name: "do not reuse untracked legacy PR from another rule",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.ruleID = uuid.MustParse("55555555-5555-5555-5555-555555555555")
				args.ruleName = "my-rule"
				return args
			}(),
			repoSetup: defaultMockRepoSetup,
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetName(gomock.Any()).Return("stacklok-bot", nil)
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
				mockGitHub.EXPECT().
					ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
					Return([]*github.PullRequest{{
						Number: github.Int(42),
						Head: &github.PullRequestBranch{
							Ref: github.String("minder_my-rule_add_dependabot_configuration_for_gomod"),
						},
					}}, nil)
				mockGitHub.EXPECT().
					AddAuthToPushOptions(gomock.Any(), gomock.Any()).Return(nil)
				mockGitHub.EXPECT().
					CreatePullRequest(
						gomock.Any(),
						repoOwner, repoName,
						commitTitle, prBody,
						refFromBranch("minder_my-rule_b1bfaa40_add_dependabot_configuration_for_gomod"), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(43)}, nil)
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":43}`),
		},
		{
			name: "fail clearly when remediation branch already exists in local clone",
			newRemArgs: &newPullRequestRemediateArgs{
				prRem:      dependabotPrRem(),
				actionType: TestActionTypeValid,
			},
			remArgs: func() *remediateArgs {
				args := createTestRemArgs()
				args.ruleID = uuid.MustParse("33333333-3333-3333-3333-333333333333")
				args.ruleName = "my-rule"
				return args
			}(),
			repoSetup: func(t *testing.T) (*git.Repository, error) {
				t.Helper()

				repo, err := defaultMockRepoSetup(t)
				if err != nil {
					return nil, err
				}
				headRef, err := repo.Head()
				if err != nil {
					return nil, err
				}
				ref := plumbing.NewHashReference(
					plumbing.NewBranchReferenceName("minder_my-rule_a088eff9_add_dependabot_configuration_for_gomod"),
					headRef.Hash(),
				)
				if err := repo.Storer.SetReference(ref); err != nil {
					return nil, err
				}
				return repo, nil
			},
			mockSetup: func(_ *testing.T, mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetPrimaryEmail(gomock.Any()).Return("test@stacklok.com", nil)
			},
			expectedErr:         errors.ErrActionFailed,
			expectedErrContains: "branch name collision",
			expectedMetadata:    json.RawMessage(nil),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() {
				ctrl.Finish()
			})

			mockClient := mockghclient.NewMockGitHub(ctrl)

			engine, err := NewPullRequestRemediate(
				tt.newRemArgs.actionType, tt.newRemArgs.prRem, mockClient, tt.remArgs.remAction)
			if tt.wantInitErr {
				require.Error(t, err, "expected error")
				return
			}

			require.NoError(t, err, "unexpected error creating remediate engine")
			require.NotNil(t, engine, "expected non-nil remediate engine")

			tt.mockSetup(t, mockClient)

			evalParams := &interfaces.EvalStatusParams{
				Rule: &models.RuleInstance{
					ID:     tt.remArgs.ruleID,
					Def:    tt.remArgs.pol,
					Params: tt.remArgs.params,
					Name:   tt.remArgs.ruleName,
				},
			}

			testrepo, err := tt.repoSetup(t)
			require.NoError(t, err, "unexpected error creating test repo")
			testWt, err := testrepo.Worktree()
			require.NoError(t, err, "unexpected error creating test worktree")

			evalParams.SetIngestResult(
				&interfaces2.Ingested{
					Fs:     testWt.Filesystem,
					Storer: testrepo.Storer,
				})
			evalOutput := any(struct{ ViolationMsg string }{ViolationMsg: "gomod"})
			if tt.remArgs.evalOutput != nil {
				evalOutput = tt.remArgs.evalOutput
			}
			evalParams.SetEvalResult(&interfaces2.EvaluationResult{
				Output: evalOutput,
			})
			var inMeta *json.RawMessage
			if tt.inputMetadata != nil {
				inMeta = &tt.inputMetadata
			}
			retMeta, err := engine.Do(context.Background(),
				interfaces.ActionCmdOn,
				tt.remArgs.ent,
				evalParams,
				inMeta)

			require.ErrorIs(t, err, tt.expectedErr, "expected error")
			if tt.expectedErrContains != "" {
				require.ErrorContains(t, err, tt.expectedErrContains)
			}
			if tt.expectedRemStatus != "" {
				require.Equal(t, tt.expectedRemStatus, dbadapter.ErrorAsRemediationStatus(err))
			}
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

// Once a rule passes, its evaluation output is nil. Turning off or keeping a
// remediation must not depend on rendering the PR templates.
func TestPullRequestRemediateOffAndDoNothing(t *testing.T) {
	t.Parallel()

	// Same shape as insights_up_to_date in minder-rules-and-profiles
	yqEvalOutputExpressionPrRem := func() *pb.RuleType_Definition_Remediate_PullRequestRemediation {
		prRem := yqPrRem()
		prRem.Params.Fields["expression"] = structpb.NewStringValue(`. *= {{ .EvalResultOutput.patches }}`)
		return prRem
	}

	closePRMockSetup := func(mockGitHub *mockghclient.MockGitHub) {
		mockGitHub.EXPECT().
			ClosePullRequest(gomock.Any(), repoOwner, repoName, 42).
			Return(&github.PullRequest{Number: github.Int(42)}, nil)
	}

	closePRFailsMockSetup := func(status int) func(*mockghclient.MockGitHub) {
		return func(mockGitHub *mockghclient.MockGitHub) {
			mockGitHub.EXPECT().
				ClosePullRequest(gomock.Any(), repoOwner, repoName, 42).
				Return(nil, &github.ErrorResponse{
					Response: &http.Response{StatusCode: status, Request: &http.Request{}},
				})
		}
	}

	tests := []struct {
		name             string
		prRem            *pb.RuleType_Definition_Remediate_PullRequestRemediation
		setting          models.ActionOpt
		cmd              interfaces.ActionCmd
		metadata         json.RawMessage
		prevStatus       *db.ListRuleEvaluationsByProfileIdRow
		mockSetup        func(*mockghclient.MockGitHub)
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:        "turn off closes the PR when the eval_output pattern needs the eval output",
			prRem:       yqEvalOutputPrRem(),
			setting:     models.ActionOptOn,
			cmd:         interfaces.ActionCmdOff,
			mockSetup:   closePRMockSetup,
			expectedErr: errors.ErrActionSkipped,
		},
		{
			name:        "turn off closes the PR when the yq expression needs the eval output",
			prRem:       yqEvalOutputExpressionPrRem(),
			setting:     models.ActionOptOn,
			cmd:         interfaces.ActionCmdOff,
			mockSetup:   closePRMockSetup,
			expectedErr: errors.ErrActionSkipped,
		},
		{
			// No mock expectations, so any GitHub call fails the test
			name:    "do nothing returns the previous status without calling GitHub",
			prRem:   frizbeePrRem(),
			setting: models.ActionOptOn,
			cmd:     interfaces.ActionCmdDoNothing,
			prevStatus: &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:   db.RemediationStatusTypesPending,
				RemMetadata: json.RawMessage(`{"pr_number":42}`),
			},
			expectedErr:      errors.ErrActionPending,
			expectedMetadata: json.RawMessage(`{"pr_number":42}`),
		},
		{
			name:             "turn off fails with a server error, PR number is kept for a retry",
			prRem:            frizbeePrRem(),
			setting:          models.ActionOptOn,
			cmd:              interfaces.ActionCmdOff,
			mockSetup:        closePRFailsMockSetup(http.StatusBadGateway),
			expectedErr:      errors.ErrActionFailed,
			expectedMetadata: json.RawMessage(`{"pr_number":42,"close_attempts":1}`),
		},
		{
			name:        "turn off fails with a server error on the last attempt, PR number is dropped",
			prRem:       frizbeePrRem(),
			setting:     models.ActionOptOn,
			cmd:         interfaces.ActionCmdOff,
			metadata:    json.RawMessage(`{"pr_number":42,"close_attempts":4}`),
			mockSetup:   closePRFailsMockSetup(http.StatusBadGateway),
			expectedErr: errors.ErrActionFailed,
		},
		{
			// Retrying won't fix this, so the number is dropped and the
			// close isn't retried on every evaluation.
			name:        "turn off is rejected, PR number is dropped",
			prRem:       frizbeePrRem(),
			setting:     models.ActionOptOn,
			cmd:         interfaces.ActionCmdOff,
			mockSetup:   closePRFailsMockSetup(http.StatusUnprocessableEntity),
			expectedErr: errors.ErrActionFailed,
		},
		{
			name:    "dry run turn off prints the close command",
			prRem:   yqEvalOutputPrRem(),
			setting: models.ActionOptDryRun,
			cmd:     interfaces.ActionCmdOff,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr: errors.ErrActionSkipped,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mockghclient.NewMockGitHub(ctrl)
			if tt.mockSetup != nil {
				tt.mockSetup(mockClient)
			}

			engine, err := NewPullRequestRemediate(TestActionTypeValid, tt.prRem, mockClient, tt.setting)
			require.NoError(t, err, "unexpected error creating remediate engine")

			testrepo, err := defaultMockRepoSetup(t)
			require.NoError(t, err, "unexpected error creating test repo")
			testWt, err := testrepo.Worktree()
			require.NoError(t, err, "unexpected error creating test worktree")

			evalParams := &interfaces.EvalStatusParams{
				Rule:             &models.RuleInstance{Def: map[string]any{}},
				EvalStatusFromDb: tt.prevStatus,
			}
			evalParams.SetIngestResult(&interfaces2.Ingested{Fs: testWt.Filesystem, Storer: testrepo.Storer})
			// What the rego evaluator returns for a passing rule
			evalParams.SetEvalResult(&interfaces2.EvaluationResult{})

			metadata := json.RawMessage(`{"pr_number":42}`)
			if tt.metadata != nil {
				metadata = tt.metadata
			}
			retMeta, err := engine.Do(context.Background(), tt.cmd,
				&pb.Repository{Owner: repoOwner, Name: repoName}, evalParams, &metadata)

			require.ErrorIs(t, err, tt.expectedErr)
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

func TestYQRemediationCreateFile(t *testing.T) {
	t.Parallel()

	const filename = ".github/config/settings.yaml"
	for _, setting := range []models.ActionOpt{models.ActionOptOn, models.ActionOptDryRun} {
		t.Run(setting.String(), func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mockghclient.NewMockGitHub(ctrl)
			if setting == models.ActionOptOn {
				happyPathMockSetup(client)
				client.EXPECT().CreatePullRequest(gomock.Any(), repoOwner, repoName, yqCommitTitle, yqPrBody,
					refFromBranch(branchBaseName(yqCommitTitle, "", uuid.Nil)), dflBranchTo).
					Return(&github.PullRequest{Number: github.Int(46)}, nil)
			}

			config := yqPrRem()
			var err error
			config.Params, err = structpb.NewStruct(map[string]any{
				"expression": `.enabled = true`,
				"patterns": []any{map[string]any{
					"type": "exact", "pattern": filename, "create_if_needed": true,
				}},
			})
			require.NoError(t, err)
			engine, err := NewPullRequestRemediate(TestActionTypeValid, config, client, setting)
			require.NoError(t, err)
			upstream, err := mockUpstreamSetup(t)
			require.NoError(t, err)
			repo, err := mockCloneSetup(upstream)
			require.NoError(t, err)
			wt, err := repo.Worktree()
			require.NoError(t, err)
			params := &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}}
			params.SetIngestResult(&interfaces2.Ingested{Fs: wt.Filesystem, Storer: repo.Storer})
			metadata, err := engine.Do(context.Background(), interfaces.ActionCmdOn,
				&pb.Repository{Owner: repoOwner, Name: repoName}, params, nil)
			branchRef := plumbing.NewBranchReferenceName(branchBaseName(yqCommitTitle, "", uuid.Nil))
			if setting == models.ActionOptOn {
				require.ErrorIs(t, err, errors.ErrActionPending)
				require.JSONEq(t, `{"pr_number":46}`, string(metadata))
				ref, err := upstream.Reference(branchRef, true)
				require.NoError(t, err)
				commit, err := repo.CommitObject(ref.Hash())
				require.NoError(t, err)
				file, err := commit.File(filename)
				require.NoError(t, err)
				content, err := file.Contents()
				require.NoError(t, err)
				require.Equal(t, "enabled: true\n", content)
			} else {
				require.ErrorIs(t, err, errors.ErrActionSkipped)
				require.Nil(t, metadata)
			}
			// Dry run never writes; real remediation restores the ingested main branch.
			_, err = wt.Filesystem.Stat(filename)
			require.ErrorIs(t, err, os.ErrNotExist)
			head, err := repo.Head()
			require.NoError(t, err)
			require.Equal(t, plumbing.NewBranchReferenceName(dflBranchTo), head.Name())
		})
	}
}

func TestPullRequestRemediateUnchangedContent(t *testing.T) {
	t.Parallel()

	for _, opt := range []models.ActionOpt{models.ActionOptDryRun, models.ActionOptOn} {
		t.Run(opt.String(), func(t *testing.T) {
			t.Parallel()

			fs := memfs.New()
			repo, err := git.InitWithOptions(memory.NewStorage(), fs, git.InitOptions{DefaultBranch: plumbing.Main})
			require.NoError(t, err)
			wt, err := repo.Worktree()
			require.NoError(t, err)
			require.NoError(t, billyutil.WriteFile(fs, "README.md", []byte("This project uses dependabot for gomod"), 0o644))
			_, err = wt.Add("README.md")
			require.NoError(t, err)
			_, err = wt.Commit("initial", &git.CommitOptions{
				Author: &object.Signature{Name: authorLogin, Email: authorEmail, When: time.Now()},
			})
			require.NoError(t, err)

			client := mockghclient.NewMockGitHub(gomock.NewController(t))
			if opt == models.ActionOptOn {
				client.EXPECT().GetPrimaryEmail(gomock.Any()).Return(authorEmail, nil)
				client.EXPECT().GetName(gomock.Any()).Return(authorLogin, nil).AnyTimes()
			}
			cfg := dependabotPrRem()
			cfg.Contents = cfg.Contents[1:] // Only the README template.
			args := createTestRemArgs()
			params := &interfaces.EvalStatusParams{Rule: &models.RuleInstance{Def: args.pol}}
			params.SetIngestResult(&interfaces2.Ingested{Fs: fs, Storer: repo.Storer})
			engine, err := NewPullRequestRemediate(TestActionTypeValid, cfg, client, opt)
			require.NoError(t, err)

			meta, err := engine.Do(t.Context(), interfaces.ActionCmdOn, args.ent, params, nil)
			require.ErrorIs(t, err, errors.ErrActionFailed)
			require.ErrorContains(t, err, "nothing to change")
			require.Nil(t, meta)
		})
	}
}

func TestContentPlanKeepsChanges(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	require.NoError(t, billyutil.WriteFile(fs, "run.sh", []byte("run"), 0o755))
	require.NoError(t, billyutil.WriteFile(fs, "build.sh", []byte("build"), 0o644))
	require.NoError(t, billyutil.WriteFile(fs, "config", []byte("old"), 0o644))

	executable := "100755"
	cfg := dependabotPrRem()
	cfg.Contents = []*pb.RuleType_Definition_Remediate_PullRequestRemediation_Content{
		{Path: "run.sh", Content: "run"},
		{Path: "build.sh", Content: "build", Mode: &executable},
		{Path: "config", Content: "new"},
		{Path: "/config", Content: "old"}, // This write must undo the previous one.
		{Path: "README.md", Content: "new file"},
	}
	mod, err := newContentModification(&modificationConstructorParams{prCfg: cfg, bfs: newNoFollowFs(fs)})
	require.NoError(t, err)
	params := &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}}
	require.NoError(t, mod.createFsModEntries(t.Context(), nil, params))

	entries, err := mod.modifyFs()
	require.NoError(t, err)
	require.Len(t, entries, 4)
	require.Equal(t, "build.sh", entries[0].Path)
	require.Equal(t, "config", entries[1].Path)
	require.Equal(t, "/config", entries[2].Path)
	require.Equal(t, "README.md", entries[3].Path)
	got, err := billyutil.ReadFile(fs, "config")
	require.NoError(t, err)
	require.Equal(t, "old", string(got))
}

// An empty dry-run plan fails with ErrActionFailed, matching the live path.
func TestPullRequestRemediateDryRunNoMatchingDeletes(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	// No expectations: dry-run must not call GitHub.
	client := mockghclient.NewMockGitHub(ctrl)

	engine, err := NewPullRequestRemediate(
		TestActionTypeValid,
		deletePrRemWithPattern(".github/workflows/*.yaml"),
		client,
		models.ActionOptDryRun,
	)
	require.NoError(t, err)

	repo, err := defaultMockRepoSetup(t)
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)

	params := &interfaces.EvalStatusParams{
		Rule: &models.RuleInstance{},
	}
	params.SetIngestResult(&interfaces2.Ingested{
		Fs:     wt.Filesystem,
		Storer: repo.Storer,
	})

	metadata, err := engine.Do(
		context.Background(),
		interfaces.ActionCmdOn,
		&pb.Repository{Owner: repoOwner, Name: repoName},
		params,
		nil,
	)

	// The empty remediation plan should be reported as an action failure.
	require.ErrorIs(t, err, errors.ErrActionFailed)

	// The error should explain that there are no changes to apply.
	require.ErrorContains(t, err, "nothing to change")

	// A failed remediation should not return metadata.
	require.Nil(t, metadata)

	// Dry-run must not delete the existing file
	_, err = wt.Filesystem.Stat(".github/workflows/build.yml")
	require.NoError(t, err)
}

func TestPullRequestRemediate_DistinctRuleIDsShareIngestCache(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	t.Cleanup(func() {
		ctrl.Finish()
	})

	const (
		prTitle  = "Patch workflows selected by evaluation output"
		ruleName = "shared-rule"
		branchA  = "minder_shared-rule_b8f12ea8_patch_workflows_selected_by_evaluation_output"
		branchB  = "minder_shared-rule_3dc30fba_patch_workflows_selected_by_evaluation_output"
	)
	ruleIDA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	ruleIDB := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	mockClient := mockghclient.NewMockGitHub(ctrl)
	// First profile/rule instance pushes its own branch and opens PR #99.
	happyPathMockSetup(mockClient)
	mockClient.EXPECT().
		CreatePullRequest(
			gomock.Any(), repoOwner, repoName,
			prTitle, "This PR patches workflows selected by evaluation output",
			refFromBranch(branchA), dflBranchTo,
		).
		Return(&github.PullRequest{Number: github.Int(99)}, nil)
	// Second profile/rule instance (same rule name & title, different Rule.ID)
	// shares the cached Ingested Storer & Fs and opens its own PR #100.
	happyPathMockSetup(mockClient)
	mockClient.EXPECT().
		CreatePullRequest(
			gomock.Any(), repoOwner, repoName,
			prTitle, "This PR patches workflows selected by evaluation output",
			refFromBranch(branchB), dflBranchTo,
		).
		Return(&github.PullRequest{Number: github.Int(100)}, nil)

	engine, err := NewPullRequestRemediate(TestActionTypeValid, yqEvalOutputPrRem(), mockClient, models.ActionOptOn)
	require.NoError(t, err)

	upstream, err := mockUpstreamSetup(t)
	require.NoError(t, err)
	testrepo, err := mockCloneSetup(upstream)
	require.NoError(t, err)
	testWt, err := testrepo.Worktree()
	require.NoError(t, err)

	sharedIngest := &interfaces2.Ingested{
		Fs:     testWt.Filesystem,
		Storer: testrepo.Storer,
	}

	paramsA := &interfaces.EvalStatusParams{
		Rule: &models.RuleInstance{ID: ruleIDA, Name: ruleName},
	}
	paramsA.SetIngestResult(sharedIngest)
	paramsA.SetEvalResult(&interfaces2.EvaluationResult{
		Output: map[string]any{"files": []any{".github/workflows/build.yml"}},
	})
	metaA, err := engine.Do(context.Background(), interfaces.ActionCmdOn,
		&pb.Repository{Owner: repoOwner, Name: repoName}, paramsA, nil)
	require.ErrorIs(t, err, errors.ErrActionPending)
	require.JSONEq(t, `{"pr_number":99}`, string(metaA))

	paramsB := &interfaces.EvalStatusParams{
		Rule: &models.RuleInstance{ID: ruleIDB, Name: ruleName},
	}
	paramsB.SetIngestResult(sharedIngest)
	paramsB.SetEvalResult(&interfaces2.EvaluationResult{
		Output: map[string]any{"files": []any{".github/workflows/build.yml"}},
	})
	metaB, err := engine.Do(context.Background(), interfaces.ActionCmdOn,
		&pb.Repository{Owner: repoOwner, Name: repoName}, paramsB, nil)
	require.ErrorIs(t, err, errors.ErrActionPending)
	require.JSONEq(t, `{"pr_number":100}`, string(metaB))

	// Both distinct remediation branches were pushed to upstream.
	_, err = upstream.Reference(plumbing.NewBranchReferenceName(branchA), true)
	require.NoError(t, err)
	_, err = upstream.Reference(plumbing.NewBranchReferenceName(branchB), true)
	require.NoError(t, err)
}

func TestCheckoutToOriginallyFetchedBranch_CleansWorktree(t *testing.T) {
	t.Parallel()

	mfs := memfs.New()
	storer := memory.NewStorage()
	repo, err := git.InitWithOptions(storer, mfs, git.InitOptions{
		DefaultBranch: "refs/heads/main",
	})
	require.NoError(t, err)

	wt, err := repo.Worktree()
	require.NoError(t, err)

	// Create an initial commit on main so we have a valid HEAD.
	require.NoError(t, billyutil.WriteFile(mfs, "README.md", []byte("initial"), 0o644))

	_, err = wt.Add("README.md")
	require.NoError(t, err)
	_, err = wt.Commit("initial commit", &git.CommitOptions{
		Author: &object.Signature{Name: "test", Email: "t@t.com", When: time.Now()},
	})
	require.NoError(t, err)

	mainRef := plumbing.NewBranchReferenceName("main")

	// Checkout a remediation branch and simulate a partial failure:
	// modify a tracked file and create an untracked file without committing.
	err = wt.Checkout(&git.CheckoutOptions{
		Branch: plumbing.NewBranchReferenceName("minder_remediation"),
		Create: true,
	})
	require.NoError(t, err)

	// Dirty a tracked file (simulates remediation writing a compliant version).
	require.NoError(t, billyutil.WriteFile(mfs, "README.md", []byte("dirty content from failed remediation"), 0o644))

	// Create an untracked file (simulates remediation creating a new config).
	require.NoError(t, billyutil.WriteFile(mfs, "leftover.txt", []byte("should be removed"), 0o644))

	// Verify the worktree is actually dirty before we clean it.
	status, err := wt.Status()
	require.NoError(t, err)
	require.False(t, status.IsClean(), "worktree should be dirty before cleanup")

	// Run checkoutToOriginallyFetchedBranch — this is the code under test.
	logger := zerolog.Nop()
	checkoutToOriginallyFetchedBranch(&logger, wt, mainRef)

	// Assert: worktree should now be clean.
	status, err = wt.Status()
	require.NoError(t, err)
	require.True(t, status.IsClean(), "worktree should be clean after checkout with Force + Clean")

	// Assert: untracked file should have been removed by wt.Clean.
	_, err = mfs.Stat("leftover.txt")
	require.Error(t, err, "untracked file should have been removed by Clean")
}

func TestBranchBaseName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		title      string
		ruleName   string
		noRuleName bool
		ruleID     uuid.UUID
		want       string
	}{
		{
			name:  "valid title is unchanged",
			title: "Add Dependabot configuration for gomod",
			want:  "minder_my_rule_add_dependabot_configuration_for_gomod",
		},
		{
			name:  "valid title with a path is unchanged",
			title: "Ensure .github/dependabot.yml exists",
			want:  "minder_my_rule_ensure_.github/dependabot.yml_exists",
		},
		{
			name:  "valid title with an emoji is unchanged",
			title: "A \U0001F381 from Minder",
			want:  "minder_my_rule_a_\U0001F381_from_minder",
		},
		{
			name:  "conventional commit title",
			title: "chore: add dependabot config",
			want:  "minder_my_rule_chore__add_dependabot_config",
		},
		{
			name:  "bracketed prefix",
			title: "[security] pin actions",
			want:  "minder_my_rule__security__pin_actions",
		},
		{
			name:  "scope and question mark",
			title: "fix(ci): pin actions?",
			want:  "minder_my_rule_fix_ci___pin_actions_",
		},
		{
			name:  "double dot and @{",
			title: "a..b @{x}",
			want:  "minder_my_rule_a__b___x_",
		},
		{
			name:  "hidden and .lock components",
			title: "dir/.hidden/x.lock//y/",
			want:  "minder_my_rule_dir__hidden_x_lock__y_",
		},
		{
			name:  "trailing dot",
			title: "trailing dot.",
			want:  "minder_my_rule_trailing_dot_",
		},
		{
			name:     "rule name with all the allowed punctuation",
			title:    "Add Dependabot configuration",
			ruleName: "Review: 'AI' (LLM) code - check for hallucinations / errors",
			want:     "minder_review___ai___llm__code___check_for_hallucinations___errors_add_dependabot_configuration",
		},
		{
			name:   "non-nil rule ID appends hashed suffix",
			title:  "Add Dependabot config",
			ruleID: uuid.MustParse("11111111-1111-1111-1111-111111111111"),
			want:   "minder_my_rule_b8f12ea8_add_dependabot_config",
		},
		{
			name:   "distinct rule ID produces a different branch name",
			title:  "Add Dependabot config",
			ruleID: uuid.MustParse("22222222-2222-2222-2222-222222222222"),
			want:   "minder_my_rule_3dc30fba_add_dependabot_config",
		},
		{
			name:       "non-nil rule ID with empty rule name",
			title:      "Add Dependabot config",
			noRuleName: true,
			ruleID:     uuid.MustParse("11111111-1111-1111-1111-111111111111"),
			want:       "minder_b8f12ea8_add_dependabot_config",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ruleName := tt.ruleName
			if ruleName == "" && !tt.noRuleName {
				ruleName = "my_rule"
			}
			got := branchBaseName(tt.title, ruleName, tt.ruleID)
			require.Equal(t, tt.want, got)
			require.NoError(t, plumbing.NewBranchReferenceName(got).Validate())
		})
	}
}

// symlinkUpstreamSetup commits files and symbolic links (link -> target) to an
// on-disk repository on main, and returns it with its root directory.
func symlinkUpstreamSetup(t *testing.T, files, links map[string]string) (*git.Repository, string) {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.Main},
	})
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)

	for path, content := range files {
		require.NoError(t, billyutil.WriteFile(wt.Filesystem, path, []byte(content), 0o644))
		_, err := wt.Add(path)
		require.NoError(t, err)
	}
	for link, target := range links {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, link)), 0o755))
		require.NoError(t, os.Symlink(target, filepath.Join(dir, link)))
		_, err := wt.Add(link)
		require.NoError(t, err)
	}
	_, err = wt.Commit("initial commit", &git.CommitOptions{
		Author: &object.Signature{Name: authorLogin, Email: authorEmail, When: time.Now()},
	})
	require.NoError(t, err)

	return repo, dir
}

// A modification must change the path it names, never the file a symbolic link
// in the repository points to. Git stages the unchanged link, so following it
// silently drops the change from the pull request (or leaves nothing to
// commit), and on an on-disk checkout the link may point outside the repo.
func TestPullRequestRemediateDoesNotFollowSymlinks(t *testing.T) {
	t.Parallel()

	const title = "Fix repository configuration"

	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	outsideFile := filepath.Join(outsideDir, "outside.yml")
	require.NoError(t, os.WriteFile(outsideFile, []byte("outside: true\n"), 0o600))

	contentRem := func(paths ...string) *pb.RuleType_Definition_Remediate_PullRequestRemediation {
		rem := &pb.RuleType_Definition_Remediate_PullRequestRemediation{
			Method: "minder.content",
			Title:  title,
			Body:   "Fixes the repository configuration",
		}
		for _, path := range paths {
			rem.Contents = append(rem.Contents, &pb.RuleType_Definition_Remediate_PullRequestRemediation_Content{
				Path:    path,
				Content: "written by minder\n",
			})
		}
		return rem
	}
	yqExactRem := func(path string) *pb.RuleType_Definition_Remediate_PullRequestRemediation {
		params, err := structpb.NewStruct(map[string]any{
			"expression": ".enabled = true",
			"patterns":   []any{map[string]any{"type": "exact", "pattern": path}},
		})
		require.NoError(t, err)
		return &pb.RuleType_Definition_Remediate_PullRequestRemediation{
			Method: "minder.yq.evaluate",
			Title:  title,
			Body:   "Enables the setting",
			Params: params,
		}
	}

	tests := []struct {
		name  string
		files map[string]string
		links map[string]string
		prRem *pb.RuleType_Definition_Remediate_PullRequestRemediation
		// onDisk runs the remediation on the on-disk repository itself, as a
		// local runner would, instead of on an in-memory clone.
		onDisk bool
	}{
		{
			// Without the fix, the README change is committed and pushed while
			// the dependabot configuration is written into docs/dependabot.yml
			// and dropped.
			name:  "content target is a link next to other changes",
			files: map[string]string{"README.md": "readme\n", "docs/dependabot.yml": "shared\n"},
			links: map[string]string{".github/dependabot.yml": "../docs/dependabot.yml"},
			prRem: contentRem(".github/dependabot.yml", "README.md"),
		},
		{
			name:  "content target is under a linked directory",
			files: map[string]string{"docs/keep.yml": "keep\n"},
			links: map[string]string{".github": "docs"},
			prRem: contentRem(".github/dependabot.yml"),
		},
		{
			name:  "yq target is a link",
			files: map[string]string{"docs/settings.yml": "enabled: false\n"},
			links: map[string]string{".github/settings.yml": "../docs/settings.yml"},
			prRem: yqExactRem(".github/settings.yml"),
		},
		{
			name:  "frizbee workflow is a link",
			files: map[string]string{"ci/build.yml": actionWithTags},
			links: map[string]string{".github/workflows/build.yml": "../../ci/build.yml"},
			prRem: frizbeePrRem(),
		},
		{
			name:   "on-disk checkout with a link outside the repository",
			files:  map[string]string{"README.md": "readme\n"},
			links:  map[string]string{".github/dependabot.yml": outsideFile},
			prRem:  contentRem(".github/dependabot.yml"),
			onDisk: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			upstream, upstreamDir := symlinkUpstreamSetup(t, tt.files, tt.links)
			repo := upstream
			if !tt.onDisk {
				clone, err := mockCloneSetup(upstream)
				require.NoError(t, err)
				repo = clone
			}
			wt, err := repo.Worktree()
			require.NoError(t, err)

			ctrl := gomock.NewController(t)
			// Only the calls made before any file is written are expected: a
			// commit, push or pull request fails the test.
			mockGitHub := mockghclient.NewMockGitHub(ctrl)
			mockGitHub.EXPECT().GetPrimaryEmail(gomock.Any()).Return(authorEmail, nil).AnyTimes()

			engine, err := NewPullRequestRemediate(TestActionTypeValid, tt.prRem, mockGitHub, models.ActionOptOn)
			require.NoError(t, err)

			params := &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}}
			params.SetIngestResult(&interfaces2.Ingested{Fs: wt.Filesystem, Storer: repo.Storer})
			_, err = engine.Do(context.Background(), interfaces.ActionCmdOn,
				&pb.Repository{Owner: repoOwner, Name: repoName}, params, nil)
			require.ErrorContains(t, err, "symbolic link")

			if !tt.onDisk {
				branches, err := upstream.Branches()
				require.NoError(t, err)
				require.NoError(t, branches.ForEach(func(ref *plumbing.Reference) error {
					require.Equal(t, plumbing.Main, ref.Name(), "remediation branch was pushed")
					return nil
				}))
			}
			for path, content := range tt.files {
				got, err := os.ReadFile(filepath.Join(upstreamDir, path))
				require.NoError(t, err)
				require.Equal(t, content, string(got), "%s changed", path)
			}
			got, err := os.ReadFile(outsideFile)
			require.NoError(t, err)
			require.Equal(t, "outside: true\n", string(got))
		})
	}
}

func TestPullRequestRemediateDryRunInfoLogging(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		cmd       interfaces.ActionCmd
		metadata  *json.RawMessage
		mockSetup func(*mockghclient.MockGitHub)
		wantMsgs  []string
	}{
		{
			name: "action on logs title and body separately",
			cmd:  interfaces.ActionCmdOn,
			wantMsgs: []string{
				"title:\n" + commitTitle + "\n",
				"body:\n" + prBody,
			},
		},
		{
			name: "action off logs curl command",
			cmd:  interfaces.ActionCmdOff,
			metadata: func() *json.RawMessage {
				m := json.RawMessage(`{"pr_number":42}`)
				return &m
			}(),
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			wantMsgs: []string{
				"run the following curl command:",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mockghclient.NewMockGitHub(ctrl)
			if tt.mockSetup != nil {
				tt.mockSetup(mockClient)
			}

			engine, err := NewPullRequestRemediate(
				TestActionTypeValid,
				dependabotPrRem(),
				mockClient,
				models.ActionOptDryRun,
			)
			require.NoError(t, err)

			testrepo, err := defaultMockRepoSetup(t)
			require.NoError(t, err)
			testWt, err := testrepo.Worktree()
			require.NoError(t, err)

			args := createTestRemArgs()
			evalParams := &interfaces.EvalStatusParams{
				Rule: &models.RuleInstance{Def: args.pol, Params: args.params},
			}
			evalParams.SetIngestResult(&interfaces2.Ingested{Fs: testWt.Filesystem, Storer: testrepo.Storer})
			evalParams.SetEvalResult(&interfaces2.EvaluationResult{
				Output: map[string]any{"ViolationMsg": "test violation"},
			})

			var logBuf bytes.Buffer
			ctx := zerolog.New(&logBuf).Level(zerolog.InfoLevel).WithContext(context.Background())

			retMeta, err := engine.Do(ctx, tt.cmd, args.ent, evalParams, tt.metadata)
			require.ErrorIs(t, err, errors.ErrActionSkipped)
			require.Nil(t, retMeta)

			repo := args.ent.(*pb.Repository)
			lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
			require.Len(t, lines, len(tt.wantMsgs))
			for i, want := range tt.wantMsgs {
				var entry map[string]any
				require.NoError(t, json.Unmarshal([]byte(lines[i]), &entry))
				require.Equal(t, repo.String(), entry["repo"])
				require.Contains(t, entry["message"], want)
			}
		})
	}
}
