// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request_comment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-github/v63/github"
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

func TestParseLineComments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		output       any
		wantItems    []lineComment
		wantProblems []string
		wantOmitted  int
	}{
		{
			name:         "no output",
			output:       nil,
			wantProblems: []string{`the rule output is not an object, so "comments" can't be read from it`},
		},
		{
			name:         "output is not an object",
			output:       []any{"a"},
			wantProblems: []string{`the rule output is not an object, so "comments" can't be read from it`},
		},
		{
			name:         "key missing",
			output:       map[string]any{"other": []any{}},
			wantProblems: []string{`"comments" is missing from the rule output`},
		},
		{
			name:   "key is null",
			output: map[string]any{"comments": nil},
		},
		{
			name:   "empty list",
			output: map[string]any{"comments": []any{}},
		},
		{
			name:         "key is not a list",
			output:       map[string]any{"comments": "nope"},
			wantProblems: []string{`"comments" in the rule output is not a list`},
		},
		{
			name: "single line, range, suggestion and deletion",
			output: map[string]any{"comments": []any{
				map[string]any{"file": "go.mod", "line": json.Number("3"), "message": "one"},
				map[string]any{"file": "a.go", "line": json.Number("1"), "end_line": json.Number("4"),
					"message": "range", "suggestion": "new\n"},
				map[string]any{"file": "b.go", "line": 2, "end_line": nil, "message": "delete",
					"suggestion": "", "extra": true},
				map[string]any{"file": "c.go", "line": 5, "message": "no suggestion", "suggestion": nil},
			}},
			wantItems: []lineComment{
				{File: "go.mod", Line: 3, EndLine: 3, Message: "one"},
				{File: "a.go", Line: 1, EndLine: 4, Message: "range", Suggestion: ptr("new\n")},
				{File: "b.go", Line: 2, EndLine: 2, Message: "delete", Suggestion: ptr("")},
				{File: "c.go", Line: 5, EndLine: 5, Message: "no suggestion"},
			},
		},
		{
			name: "invalid items are skipped and described",
			output: map[string]any{"comments": []any{
				"not an object",
				map[string]any{"line": 1, "message": "m"},
				map[string]any{"file": "a", "line": 1, "message": " "},
				map[string]any{"file": "a", "line": "1", "message": "m"},
				map[string]any{"file": "a", "line": 0, "message": "m"},
				map[string]any{"file": "a", "line": json.Number("1.5"), "message": "m"},
				map[string]any{"file": "a", "line": 5, "end_line": 4, "message": "m"},
				map[string]any{"file": "a", "line": 1, "message": "m", "suggestion": 3},
				map[string]any{"file": "a", "line": 1, "message": "m",
					"suggestion": strings.Repeat("x", maxLineCommentLength)},
				map[string]any{"file": "ok.go", "line": 9, "message": "valid",
					"suggestion": strings.Repeat("x", maxLineCommentLength-len("valid"))},
			}},
			wantItems: []lineComment{{File: "ok.go", Line: 9, EndLine: 9, Message: "valid",
				Suggestion: ptr(strings.Repeat("x", maxLineCommentLength-len("valid")))}},
			wantProblems: []string{
				`comments[0]: expected a map or struct, got "string"`,
				`comments[1]: "file" is required`,
				`comments[2]: "message" is required`,
				"comments[3]: 'line' expected type 'int', got unconvertible type 'string'",
				`comments[4]: "line" must be a positive integer`,
				`comments[5]: 'line' cannot parse value as 'int': strconv.ParseInt: parsing "1.5": invalid syntax`,
				`comments[6]: "end_line" (4) is before "line" (5)`,
				"comments[7]: 'suggestion' expected type 'string', got unconvertible type 'int'",
				fmt.Sprintf("comments[8]: the message and suggestion are longer than %d characters",
					maxLineCommentLength),
			},
		},
		{
			name: "items after the limit are counted, not read",
			output: map[string]any{"comments": append(
				slices.Repeat([]any{map[string]any{"file": "a.go", "line": 1, "message": "m"}}, maxLineComments),
				"not an object", "not an object")},
			wantItems:   slices.Repeat([]lineComment{{File: "a.go", Line: 1, EndLine: 1, Message: "m"}}, maxLineComments),
			wantOmitted: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := parseLineComments(tt.output, "comments")
			require.Equal(t, tt.wantItems, got.items)
			require.Equal(t, tt.wantProblems, got.problems)
			require.Equal(t, tt.wantOmitted, got.omitted)
		})
	}
}

func TestCommentBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		c    lineComment
		want string
	}{
		{
			name: "message only",
			c:    lineComment{Message: "Use a newer version"},
			want: "Use a newer version",
		},
		{
			name: "single-line suggestion",
			c:    lineComment{Message: "Bump", Suggestion: ptr("require x v1.2.3")},
			want: "Bump\n\n```suggestion\nrequire x v1.2.3\n```",
		},
		{
			name: "multi-line suggestion with a trailing newline",
			c:    lineComment{Message: "Add header", Suggestion: ptr("// a\n// b\n\npackage x\n")},
			want: "Add header\n\n```suggestion\n// a\n// b\n\npackage x\n```",
		},
		{
			name: "empty suggestion deletes the lines",
			c:    lineComment{Message: "Remove", Suggestion: ptr("")},
			want: "Remove\n\n```suggestion\n```",
		},
		{
			name: "suggestion that is one blank line",
			c:    lineComment{Message: "Blank", Suggestion: ptr("\n")},
			want: "Blank\n\n```suggestion\n\n```",
		},
		{
			name: "suggestion containing a fence gets a longer one",
			c:    lineComment{Message: "Docs", Suggestion: ptr("```go\nfmt.Println()\n```")},
			want: "Docs\n\n````suggestion\n```go\nfmt.Println()\n```\n````",
		},
		{
			name: "mentions in the message don't notify",
			c:    lineComment{Message: "Ask @user or @org/team, not me@ or @ alone"},
			want: "Ask @\u200duser or @\u200dorg/team, not me@ or @ alone",
		},
		{
			name: "the suggestion is unchanged",
			c:    lineComment{Message: "See @user", Suggestion: ptr("@Override\nvoid run() {}")},
			want: "See @\u200duser\n\n```suggestion\n@Override\nvoid run() {}\n```",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, commentBody(tt.c))
		})
	}
}

func TestNoMentions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{in: "@user first", want: "@\u200duser first"},
		{in: "(@user)", want: "(@\u200duser)"},
		{in: "hi @org/team", want: "hi @\u200dorg/team"},
		{in: "contact user@example.com", want: "contact user@example.com"},
		{in: "a_b@c d.e@f g-h@i j+k@l", want: "a_b@c d.e@f g-h@i j+k@l"},
		{in: "@ alone, and me@", want: "@ alone, and me@"},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, noMentions(tt.in))
		})
	}
}

func TestDraftComment(t *testing.T) {
	t.Parallel()

	require.Equal(t, &github.DraftReviewComment{
		Path: github.String("a.go"),
		Body: github.String("m"),
		Line: github.Int(4),
		Side: github.String("RIGHT"),
	}, draftComment(lineComment{File: "a.go", Line: 4, EndLine: 4, Message: "m"}))

	require.Equal(t, &github.DraftReviewComment{
		Path:      github.String("a.go"),
		Body:      github.String("m\n\n```suggestion\nx\n```"),
		StartLine: github.Int(2),
		StartSide: github.String("RIGHT"),
		Line:      github.Int(4),
		Side:      github.String("RIGHT"),
	}, draftComment(lineComment{File: "a.go", Line: 2, EndLine: 4, Message: "m", Suggestion: ptr("x")}))
}

func TestIsUnprocessable(t *testing.T) {
	t.Parallel()

	ghErr := func(code int) error {
		return fmt.Errorf("error creating review: %w",
			&github.ErrorResponse{Response: &http.Response{StatusCode: code}})
	}
	require.True(t, isUnprocessable(ghErr(http.StatusUnprocessableEntity)))
	require.False(t, isUnprocessable(ghErr(http.StatusInternalServerError)))
	require.False(t, isUnprocessable(errors.New("boom")))
}

func ptr(s string) *string {
	return &s
}

func TestNotice(t *testing.T) {
	t.Parallel()

	items := []lineComment{
		{File: "go.mod", Line: 3, EndLine: 3, Message: "Bump x"},
		{File: "a`b.go", Line: 1, EndLine: 2, Message: "Ask @user\nor mail me@example.com", Suggestion: ptr("@Override")},
	}
	rejectErr := errors.New("422 Unprocessable Entity: line must be part of the diff")

	tests := []struct {
		name      string
		parsed    *parsedLineComments
		rejectErr error
		want      string
	}{
		{
			name:   "everything was added",
			parsed: &parsedLineComments{items: items},
			want:   "",
		},
		{
			name:      "GitHub rejected the line comments",
			parsed:    &parsedLineComments{items: items, omitted: 1},
			rejectErr: rejectErr,
			want: "Minder couldn't add all of the line comments for rule `my-rule`." +
				"\n\nGitHub rejected the line comments, so the review was posted without them. GitHub's error:" +
				"\n\n```\n422 Unprocessable Entity: line must be part of the diff\n```" +
				"\n\nThe findings were:\n" +
				"\n- `go.mod` line 3: Bump x" +
				"\n- `ab.go` lines 1-2: Ask @\u200duser\n  or mail me@example.com" +
				"\n\nOnly the first 50 findings are added as line comments; 1 more weren't added.",
		},
		{
			name: "invalid items, listed up to a limit",
			parsed: &parsedLineComments{problems: func() []string {
				var p []string
				for i := range maxProblemsListed + 2 {
					p = append(p, fmt.Sprintf("comments[%d]: bad", i))
				}
				return p
			}()},
			want: "Minder couldn't add all of the line comments for rule `my-rule`." +
				"\n\n12 item(s) in the rule output were skipped because they are invalid:\n" +
				"\n- comments[0]: bad\n- comments[1]: bad\n- comments[2]: bad\n- comments[3]: bad" +
				"\n- comments[4]: bad\n- comments[5]: bad\n- comments[6]: bad\n- comments[7]: bad" +
				"\n- comments[8]: bad\n- comments[9]: bad\n- ...and 2 more",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.parsed.notice("my-rule", tt.rejectErr))
		})
	}

	t.Run("too long for one comment", func(t *testing.T) {
		t.Parallel()

		long := make([]lineComment, maxLineComments)
		for i := range long {
			long[i] = lineComment{File: strings.Repeat("d/", 1000) + "f.go", Line: 1, EndLine: 1,
				Message: strings.Repeat("x", maxLineCommentLength)}
		}
		got := (&parsedLineComments{items: long}).notice("my-rule", rejectErr)
		require.LessOrEqual(t, len(got), PrCommentMaxLength)
		require.True(t, strings.HasSuffix(got, "_The rest doesn't fit in this comment._"))
	})
}

func TestPullRequestCommentAlertLineComments(t *testing.T) {
	t.Parallel()

	const (
		owner  = "owner"
		repo   = "repo"
		number = 42
		sha    = "0123abcd"
		body   = "Found problems\n\n<!-- minder-rule: test-rule -->"
	)
	reviewID := int64(456)
	// minderUserID is the GitHub user that Minder posts its reviews as
	minderUserID := int64(7)

	comments := map[string]any{"comments": []any{
		map[string]any{"file": "a.go", "line": json.Number("1"), "message": "Add the license header",
			"suggestion": "// SPDX-License-Identifier: Apache-2.0\n\npackage a"},
		map[string]any{"file": "b.go", "line": json.Number("50"), "message": "Ask @user"},
		map[string]any{"file": "a.go", "message": "No line"},
	}}
	drafts := []*github.DraftReviewComment{{
		Path: github.String("a.go"),
		Body: github.String("Add the license header\n\n```suggestion\n// SPDX-License-Identifier: Apache-2.0\n\npackage a\n```"),
		Line: github.Int(1),
		Side: github.String("RIGHT"),
	}, {
		Path: github.String("b.go"),
		Body: github.String("Ask @\u200duser"),
		Line: github.Int(50),
		Side: github.String("RIGHT"),
	}}
	invalidNotice := "Minder couldn't add all of the line comments for rule `test-rule`." +
		"\n\n1 item(s) in the rule output were skipped because they are invalid:\n" +
		"\n- comments[2]: \"line\" must be a positive integer"

	lineComments := &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"}
	created := &github.PullRequestReview{ID: &reviewID}
	unprocessable := fmt.Errorf("error creating review: %w", &github.ErrorResponse{
		Response: &http.Response{StatusCode: http.StatusUnprocessableEntity},
	})
	noReviews := func(m *mock_provifv1.MockReviewPublisher) {
		m.EXPECT().ListReviews(gomock.Any(), owner, repo, number, gomock.Any()).Return(nil, nil)
	}
	withComments := func(n int) *github.PullRequestReviewRequest {
		req := &github.PullRequestReviewRequest{
			CommitID: github.String(sha),
			Body:     github.String(body),
			Event:    github.String("COMMENT"),
		}
		req.Comments = append(req.Comments, drafts[:n]...)
		return req
	}

	tests := []struct {
		name         string
		lineComments *pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments
		output       any
		setting      models.ActionOpt
		mockSetup    func(*testing.T, *mock_provifv1.MockReviewPublisher)
		expectedErr  error
	}{
		{
			name:    "without line_comments only the review is created, for the evaluated commit",
			output:  comments,
			setting: models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(0)).Return(created, nil)
			},
		},
		{
			name:         "creates a review with line comments, and a notice about invalid items",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(2)).Return(created, nil)
				m.EXPECT().CreateIssueComment(gomock.Any(), owner, repo, number, invalidNotice).Return(nil, nil)
			},
		},
		{
			name:         "all items valid: no notice",
			lineComments: lineComments,
			output:       map[string]any{"comments": comments["comments"].([]any)[:1]},
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(1)).Return(created, nil)
			},
		},
		{
			name:         "an empty list: the review is created as before, with no notice",
			lineComments: lineComments,
			output:       map[string]any{"comments": []any{}},
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(0)).Return(created, nil)
			},
		},
		{
			name:         "the key is missing: the review is created, with a notice",
			lineComments: lineComments,
			output:       map[string]any{},
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(0)).Return(created, nil)
				m.EXPECT().CreateIssueComment(gomock.Any(), owner, repo, number,
					"Minder couldn't add all of the line comments for rule `test-rule`."+
						"\n\n1 item(s) in the rule output were skipped because they are invalid:\n"+
						"\n- \"comments\" is missing from the rule output").Return(nil, nil)
			},
		},
		{
			name:         "more than the limit: the rest are counted in the notice",
			lineComments: lineComments,
			output: map[string]any{"comments": func() []any {
				var list []any
				for range maxLineComments + 2 {
					list = append(list, map[string]any{"file": "a.go", "line": 1, "message": "m"})
				}
				return list
			}()},
			setting: models.ActionOptOn,
			mockSetup: func(t *testing.T, m *mock_provifv1.MockReviewPublisher) {
				t.Helper()
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest,
					) (*github.PullRequestReview, error) {
						require.Len(t, req.Comments, maxLineComments)
						return created, nil
					})
				m.EXPECT().CreateIssueComment(gomock.Any(), owner, repo, number,
					"Minder couldn't add all of the line comments for rule `test-rule`."+
						"\n\nOnly the first 50 findings are added as line comments; 2 more weren't added.").
					Return(nil, nil)
			},
		},
		{
			name:         "an existing review only gets its body updated",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				m.EXPECT().ListReviews(gomock.Any(), owner, repo, number, gomock.Any()).
					Return([]*github.PullRequestReview{{
						ID:   &reviewID,
						Body: github.String("old" + body),
						User: &github.User{ID: github.Int64(minderUserID)},
					}}, nil)
				m.EXPECT().GetUserId(gomock.Any()).Return(minderUserID, nil)
				m.EXPECT().UpdateReview(gomock.Any(), owner, repo, number, reviewID, body).Return(created, nil)
			},
		},
		{
			name:         "GitHub rejects the line comments: retried without them, for the same commit",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(t *testing.T, m *mock_provifv1.MockReviewPublisher) {
				t.Helper()
				noReviews(m)
				gomock.InOrder(
					m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(2)).
						Return(nil, unprocessable),
					m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, &github.PullRequestReviewRequest{
						CommitID: github.String(sha),
						Body:     github.String(body),
						Event:    github.String("COMMENT"),
					}).Return(created, nil),
					m.EXPECT().CreateIssueComment(gomock.Any(), owner, repo, number, gomock.Any()).
						DoAndReturn(func(_ context.Context, _, _ string, _ int, notice string,
						) (*github.IssueComment, error) {
							require.Contains(t, notice, "GitHub rejected the line comments")
							require.Contains(t, notice, unprocessable.Error())
							require.Contains(t, notice, "- `a.go` line 1: Add the license header")
							require.Contains(t, notice, "- `b.go` line 50: Ask @\u200duser")
							require.Contains(t, notice, `- comments[2]: "line" must be a positive integer`)
							require.NotContains(t, notice, "<!-- minder-rule")
							return nil, nil
						}),
				)
			},
		},
		{
			name:         "the retry also fails: its error is returned, with no notice",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
					Return(nil, unprocessable).Times(2)
			},
			expectedErr: enginerr.ErrActionFailed,
		},
		{
			name:         "other errors are not retried",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
					Return(nil, errors.New("boom"))
			},
			expectedErr: enginerr.ErrActionFailed,
		},
		{
			name:         "the notice can't be posted: the action still succeeds",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(_ *testing.T, m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, withComments(2)).Return(created, nil)
				m.EXPECT().CreateIssueComment(gomock.Any(), owner, repo, number, invalidNotice).
					Return(nil, errors.New("boom"))
			},
		},
		{
			name:         "dry run makes no calls",
			lineComments: lineComments,
			output:       comments,
			setting:      models.ActionOptDryRun,
			mockSetup:    func(*testing.T, *mock_provifv1.MockReviewPublisher) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			gh := mock_provifv1.NewMockReviewPublisher(ctrl)
			tt.mockSetup(t, gh)

			alert, err := NewPullRequestCommentAlert(TestActionTypeValid,
				&pb.RuleType_Definition_Alert_AlertTypePRComment{
					ReviewMessage: "Found problems",
					LineComments:  tt.lineComments,
				}, gh, tt.setting)
			require.NoError(t, err)

			evalParams := &engif.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{},
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{Name: "test-rule"},
			}
			evalParams.SetEvalErr(enginerr.NewErrEvaluationFailed("failed"))
			evalParams.SetEvalResult(&interfaces.EvaluationResult{Output: tt.output})

			_, err = alert.Do(context.Background(), engif.ActionCmdOn,
				&pbinternal.PullRequest{RepoOwner: owner, RepoName: repo, Number: number, CommitSha: sha},
				evalParams, nil)
			if tt.expectedErr != nil {
				require.ErrorIs(t, err, tt.expectedErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
