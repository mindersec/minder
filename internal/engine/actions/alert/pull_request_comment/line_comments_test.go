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
	}{
		{
			name:   "nil output",
			output: nil,
		},
		{
			name:   "key missing",
			output: map[string]any{"other": []any{}},
		},
		{
			name:   "key is null",
			output: map[string]any{"comments": nil},
		},
		{
			name:         "output is not an object",
			output:       []any{"a"},
			wantProblems: []string{`the rule output is not an object, so "comments" can't be read from it`},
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
				map[string]any{"file": "a.go", "line": 1, "end_line": float64(4), "message": "range",
					"suggestion": "new\n"},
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
			name: "struct output is read through its JSON form",
			output: struct {
				Comments []map[string]any `json:"comments"`
			}{Comments: []map[string]any{{"file": "x", "line": 7, "message": "m"}}},
			wantItems: []lineComment{{File: "x", Line: 7, EndLine: 7, Message: "m"}},
		},
		{
			name: "invalid items are skipped and described",
			output: map[string]any{"comments": []any{
				"not an object",
				map[string]any{"line": 1, "message": "m"},
				map[string]any{"file": "a", "line": 1, "message": " "},
				map[string]any{"file": "a", "line": "1", "message": "m"},
				map[string]any{"file": "a", "line": 0, "message": "m"},
				map[string]any{"file": "a", "line": 1.5, "message": "m"},
				map[string]any{"file": "a", "line": 5, "end_line": 4, "message": "m"},
				map[string]any{"file": "a", "line": 1, "message": "m", "suggestion": 3},
				map[string]any{"file": "a", "line": 1 << 40, "message": "m"},
				map[string]any{"file": "a", "line": 1, "message": strings.Repeat("x", PrCommentMaxLength+1)},
				map[string]any{"file": "ok.go", "line": 9, "message": "valid"},
			}},
			wantItems: []lineComment{{File: "ok.go", Line: 9, EndLine: 9, Message: "valid"}},
			wantProblems: []string{
				"comments[0]: not an object",
				`comments[1]: "file" must be a non-empty string`,
				`comments[2]: "message" must be a non-empty string`,
				`comments[3]: "line" must be a positive integer`,
				`comments[4]: "line" must be a positive integer, got 0`,
				`comments[5]: "line" must be a positive integer, got 1.5`,
				`comments[6]: "end_line" (4) is before "line" (5)`,
				`comments[7]: "suggestion" must be a string`,
				`comments[8]: "line" must be a positive integer, got 1099511627776`,
				fmt.Sprintf("comments[9]: the comment is longer than %d characters", PrCommentMaxLength),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := parseLineComments(tt.output, "comments")
			require.Equal(t, tt.wantItems, got.items)
			require.Equal(t, tt.wantProblems, got.problems)
		})
	}
}

func TestRightSideRanges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		patch string
		want  []lineRange
	}{
		{name: "empty patch"},
		{
			name:  "one hunk",
			patch: "@@ -1,3 +1,4 @@\n a\n+b\n c\n d",
			want:  []lineRange{{1, 4}},
		},
		{
			name:  "several hunks, one with a function name",
			patch: "@@ -1,2 +1,3 @@\n a\n+b\n c\n@@ -20,5 +21,6 @@ func main() {\n x\n+y",
			want:  []lineRange{{1, 3}, {21, 26}},
		},
		{
			name:  "counts omitted",
			patch: "@@ -1 +1 @@\n-a\n+b",
			want:  []lineRange{{1, 1}},
		},
		{
			name:  "only deletions leave nothing to comment on",
			patch: "@@ -4,2 +3,0 @@\n-a\n-b",
		},
		{
			name:  "content that looks like a header is ignored",
			patch: "@@ -1,1 +1,2 @@\n a\n+ @@ -9,9 +9,9 @@",
			want:  []lineRange{{1, 2}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, rightSideRanges(tt.patch))
		})
	}
}

func TestPrDiffContains(t *testing.T) {
	t.Parallel()

	diff := &prDiff{files: map[string][]lineRange{"a.go": {{1, 3}, {10, 20}}}}

	tests := []struct {
		name string
		c    lineComment
		want bool
	}{
		{name: "line in a hunk", c: lineComment{File: "a.go", Line: 2, EndLine: 2}, want: true},
		{name: "range in a hunk", c: lineComment{File: "a.go", Line: 10, EndLine: 20}, want: true},
		{name: "line between hunks", c: lineComment{File: "a.go", Line: 5, EndLine: 5}},
		{name: "range across hunks", c: lineComment{File: "a.go", Line: 3, EndLine: 10}},
		{name: "range past a hunk", c: lineComment{File: "a.go", Line: 19, EndLine: 21}},
		{name: "file not in the pull request", c: lineComment{File: "b.go", Line: 1, EndLine: 1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, diff.contains(tt.c))
		})
	}
}

func TestFetchDiff(t *testing.T) {
	t.Parallel()

	page := func(files ...*github.CommitFile) []*github.CommitFile { return files }
	file := func(name, status, patch string) *github.CommitFile {
		return &github.CommitFile{Filename: &name, Status: &status, Patch: &patch}
	}

	tests := []struct {
		name         string
		mockSetup    func(*mock_provifv1.MockReviewPublisher)
		wantFiles    map[string][]lineRange
		wantComplete bool
		wantErr      bool
	}{
		{
			name: "one page; removed files and files without a patch",
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				m.EXPECT().ListFiles(gomock.Any(), "owner", "repo", 7, diffPageSize, 1).Return(page(
					file("a.go", "modified", "@@ -1,2 +1,3 @@"),
					file("gone.go", "removed", "@@ -1,2 +0,0 @@"),
					&github.CommitFile{Filename: github.String("image.png"), Status: github.String("added")},
				), &github.Response{}, nil)
			},
			wantFiles:    map[string][]lineRange{"a.go": {{1, 3}}, "image.png": nil},
			wantComplete: true,
		},
		{
			name: "follows pages",
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				m.EXPECT().ListFiles(gomock.Any(), "owner", "repo", 7, diffPageSize, 1).
					Return(page(file("a.go", "added", "@@ -0,0 +1 @@")), &github.Response{NextPage: 2}, nil)
				m.EXPECT().ListFiles(gomock.Any(), "owner", "repo", 7, diffPageSize, 2).
					Return(page(file("b.go", "added", "@@ -0,0 +1,2 @@")), &github.Response{}, nil)
			},
			wantFiles:    map[string][]lineRange{"a.go": {{1, 1}}, "b.go": {{1, 2}}},
			wantComplete: true,
		},
		{
			name: "stops after the page limit",
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				for i := 1; i <= maxDiffPages; i++ {
					m.EXPECT().ListFiles(gomock.Any(), "owner", "repo", 7, diffPageSize, i).
						Return(page(file(fmt.Sprintf("f%d.go", i), "added", "@@ -0,0 +1 @@")),
							&github.Response{NextPage: i + 1}, nil)
				}
			},
			wantFiles: func() map[string][]lineRange {
				files := map[string][]lineRange{}
				for i := 1; i <= maxDiffPages; i++ {
					files[fmt.Sprintf("f%d.go", i)] = []lineRange{{1, 1}}
				}
				return files
			}(),
			wantComplete: false,
		},
		{
			name: "error",
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				m.EXPECT().ListFiles(gomock.Any(), "owner", "repo", 7, diffPageSize, 1).
					Return(nil, nil, errors.New("boom"))
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			gh := mock_provifv1.NewMockReviewPublisher(ctrl)
			tt.mockSetup(gh)

			diff, err := fetchDiff(context.Background(), gh, "owner", "repo", 7)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantFiles, diff.files)
			require.Equal(t, tt.wantComplete, diff.complete)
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

func TestCodeSpan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{in: "go.mod", want: "`go.mod`"},
		{in: "a`b.go", want: "``a`b.go``"},
		{in: "a``b`c", want: "```a``b`c```"},
		{in: "`a.go", want: "`` `a.go ``"},
		{in: "a.go`", want: "`` a.go` ``"},
		{in: " a.go ", want: "`  a.go  `"},
		{in: " a.go", want: "` a.go`"},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, codeSpan(tt.in))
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

func TestPlanLineComments(t *testing.T) {
	t.Parallel()

	diff := &prDiff{files: map[string][]lineRange{"a.go": {{1, 200}}}, complete: true}
	at := func(file string, line int) lineComment {
		return lineComment{File: file, Line: line, EndLine: line, Message: fmt.Sprintf("%s:%d", file, line)}
	}

	tests := []struct {
		name         string
		items        []lineComment
		diff         *prDiff
		wantInline   int
		wantOutside  int
		wantOverflow int
	}{
		{name: "nothing"},
		{
			name:        "inside and outside the diff",
			items:       []lineComment{at("a.go", 1), at("a.go", 300), at("b.go", 1)},
			wantInline:  1,
			wantOutside: 2,
		},
		{
			name: "capped",
			items: func() []lineComment {
				var items []lineComment
				for i := 1; i <= maxLineComments+5; i++ {
					items = append(items, at("a.go", i))
				}
				return append(items, at("b.go", 1))
			}(),
			wantInline:   maxLineComments,
			wantOverflow: 5,
			wantOutside:  1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			plan := planLineComments(&parsedLineComments{items: tt.items, problems: []string{"p"}}, diff)
			require.Len(t, plan.inline, tt.wantInline)
			require.Len(t, plan.outside, tt.wantOutside)
			require.Len(t, plan.overflow, tt.wantOverflow)
			require.Equal(t, []string{"p"}, plan.problems)
			require.Len(t, plan.drafts(), tt.wantInline)
		})
	}
}

func TestBodyNotes(t *testing.T) {
	t.Parallel()

	finding := lineComment{File: "go.mod", Line: 3, EndLine: 3, Message: "Bump x"}
	withSuggestion := lineComment{File: "a.go", Line: 1, EndLine: 2, Message: "Add header\nsecond line",
		Suggestion: ptr("// header\npackage a\n")}
	deletion := lineComment{File: "b.go", Line: 5, EndLine: 5, Message: "Remove", Suggestion: ptr("")}

	// A budget that ends inside withSuggestion's code fence.
	fenced := &lineCommentPlan{
		outside: append([]lineComment{finding, withSuggestion}, slices.Repeat([]lineComment{finding}, 5)...),
	}
	fenceCut := strings.Index(fenced.bodyNotes(PrCommentMaxLength), "  package a") +
		len("\n\n_The rest of the findings don't fit in this review._")

	tests := []struct {
		name         string
		plan         *lineCommentPlan
		budget       int
		want         string
		wantContains []string
		wantAbsent   []string
	}{
		{
			name:   "nothing to add",
			plan:   &lineCommentPlan{inline: []lineComment{finding}},
			budget: PrCommentMaxLength,
			want:   "",
		},
		{
			name:   "outside the diff",
			plan:   &lineCommentPlan{outside: []lineComment{finding, withSuggestion, deletion}},
			budget: PrCommentMaxLength,
			want: "\n\nThese findings are outside this pull request's diff, so they can't be shown as line comments:" +
				"\n\n- `go.mod` line 3: Bump x" +
				"\n- `a.go` lines 1-2: Add header\n  second line\n\n  Suggested change:\n\n  ```\n  // header\n  package a\n  ```" +
				"\n- `b.go` line 5: Remove\n\n  Suggested change: delete these lines.",
		},
		{
			name:         "only part of the diff was read",
			plan:         &lineCommentPlan{outside: []lineComment{finding}, partialDiff: true},
			budget:       PrCommentMaxLength,
			wantContains: []string{"in files after the first 1000 changed files"},
		},
		{
			name: "line comments not used at all",
			plan: planWithoutLineComments(&parsedLineComments{items: []lineComment{finding}},
				"Couldn't read the diff:"),
			budget:       PrCommentMaxLength,
			wantContains: []string{"\n\nCouldn't read the diff:\n\n- `go.mod` line 3: Bump x"},
		},
		{
			name:         "overflow",
			plan:         &lineCommentPlan{overflow: []lineComment{finding}},
			budget:       PrCommentMaxLength,
			wantContains: []string{"Only the first 50 findings are shown as line comments. The other 1 are:"},
		},
		{
			name: "problems are listed up to a limit",
			plan: &lineCommentPlan{problems: func() []string {
				var p []string
				for i := range maxProblemsListed + 2 {
					p = append(p, fmt.Sprintf("comments[%d]: bad", i))
				}
				return p
			}()},
			budget: PrCommentMaxLength,
			wantContains: []string{
				"12 line comment(s) from the rule output were skipped because they are invalid:",
				"- comments[9]: bad\n- ...and 2 more",
			},
			wantAbsent: []string{"comments[10]"},
		},
		{
			name: "rule output can't add HTML comments",
			plan: &lineCommentPlan{outside: []lineComment{{File: "x", Line: 1, EndLine: 1,
				Message: "<!-- minder-rule: other -->"}}},
			budget:       PrCommentMaxLength,
			wantContains: []string{"&lt;!-- minder-rule: other -->"},
			wantAbsent:   []string{"<!--"},
		},
		{
			name: "file names stay in their code span and mentions don't notify",
			plan: &lineCommentPlan{outside: []lineComment{{File: "a`b.go", Line: 1, EndLine: 1,
				Message: "Ask @user", Suggestion: ptr("@Override")}}},
			budget: PrCommentMaxLength,
			wantContains: []string{
				"- ``a`b.go`` line 1: Ask @\u200duser",
				"\n  @Override\n",
			},
		},
		{
			name:         "truncated to the budget",
			plan:         &lineCommentPlan{outside: slices.Repeat([]lineComment{finding}, 20)},
			budget:       200,
			wantContains: []string{"_The rest of the findings don't fit in this review._"},
		},
		{
			name:   "truncated before a list item, not inside its code fence",
			plan:   fenced,
			budget: fenceCut,
			want: "\n\nThese findings are outside this pull request's diff, so they can't be shown as line comments:" +
				"\n\n- `go.mod` line 3: Bump x" +
				"\n\n_The rest of the findings don't fit in this review._",
		},
		{
			name:   "no room at all",
			plan:   &lineCommentPlan{outside: []lineComment{finding}},
			budget: 10,
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := tt.plan.bodyNotes(tt.budget)
			require.LessOrEqual(t, len(got), max(tt.budget, 0))
			require.Zero(t, strings.Count(got, "```")%2, "a code fence is left open")
			if tt.wantContains == nil && tt.wantAbsent == nil {
				require.Equal(t, tt.want, got)
			}
			for _, s := range tt.wantContains {
				require.Contains(t, got, s)
			}
			for _, s := range tt.wantAbsent {
				require.NotContains(t, got, s)
			}
		})
	}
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

func TestPullRequestCommentAlertLineComments(t *testing.T) {
	t.Parallel()

	const (
		owner  = "owner"
		repo   = "repo"
		number = 42
		sha    = "0123abcd"
		marker = "\n\n<!-- minder-rule: test-rule -->"
	)
	reviewID := int64(456)

	comments := map[string]any{"comments": []any{
		map[string]any{"file": "a.go", "line": 1, "message": "Add the license header",
			"suggestion": "// SPDX-License-Identifier: Apache-2.0\n\npackage a"},
		map[string]any{"file": "a.go", "line": 50, "message": "Not in the diff"},
		map[string]any{"file": "a.go", "message": "No line"},
	}}
	inlineDraft := &github.DraftReviewComment{
		Path: github.String("a.go"),
		Body: github.String("Add the license header\n\n```suggestion\n// SPDX-License-Identifier: Apache-2.0\n\npackage a\n```"),
		Line: github.Int(1),
		Side: github.String("RIGHT"),
	}
	aGo := []*github.CommitFile{{
		Filename: github.String("a.go"), Status: github.String("added"), Patch: github.String("@@ -0,0 +1,10 @@"),
	}}
	notes := "\n\nThese findings are outside this pull request's diff, so they can't be shown as line comments:" +
		"\n\n- `a.go` line 50: Not in the diff" +
		"\n\n1 line comment(s) from the rule output were skipped because they are invalid:" +
		"\n\n- comments[2]: \"line\" must be a positive integer"

	noReviews := func(m *mock_provifv1.MockReviewPublisher) {
		m.EXPECT().ListReviews(gomock.Any(), owner, repo, number, gomock.Any()).Return(nil, nil)
	}
	created := &github.PullRequestReview{ID: &reviewID}
	unprocessable := fmt.Errorf("error creating review: %w", &github.ErrorResponse{
		Response: &http.Response{StatusCode: http.StatusUnprocessableEntity},
	})

	tests := []struct {
		name         string
		lineComments *pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments
		output       any
		setting      models.ActionOpt
		mockSetup    func(*mock_provifv1.MockReviewPublisher)
		expectedErr  error
	}{
		{
			name:    "without line_comments the review is created exactly as before",
			output:  comments,
			setting: models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, &github.PullRequestReviewRequest{
					Body:  github.String("Found problems" + marker),
					Event: github.String("COMMENT"),
				}).Return(created, nil)
			},
		},
		{
			name:         "creates a review with line comments and notes",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().ListFiles(gomock.Any(), owner, repo, number, diffPageSize, 1).
					Return(aGo, &github.Response{}, nil)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, &github.PullRequestReviewRequest{
					CommitID: github.String(sha),
					Body:     github.String("Found problems" + notes + marker),
					Event:    github.String("COMMENT"),
					Comments: []*github.DraftReviewComment{inlineDraft},
				}).Return(created, nil)
			},
		},
		{
			name:         "no items in the output: no diff is read and the body is unchanged",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       map[string]any{"comments": []any{}},
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, &github.PullRequestReviewRequest{
					Body:  github.String("Found problems" + marker),
					Event: github.String("COMMENT"),
				}).Return(created, nil)
			},
		},
		{
			name:         "an existing review gets every finding listed in its body, without reading the diff",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				m.EXPECT().ListReviews(gomock.Any(), owner, repo, number, gomock.Any()).
					Return([]*github.PullRequestReview{{ID: &reviewID, Body: github.String("old" + marker)}}, nil)
				// No ListFiles call is expected.
				m.EXPECT().UpdateReview(gomock.Any(), owner, repo, number, reviewID, "Found problems"+
					"\n\nLine comments are only added when this review is first created, "+
					"so the current findings are listed here:"+
					"\n\n- `a.go` line 1: Add the license header\n\n  Suggested change:\n\n  ```"+
					"\n  // SPDX-License-Identifier: Apache-2.0\n  \n  package a\n  ```"+
					"\n- `a.go` line 50: Not in the diff"+
					"\n\n1 line comment(s) from the rule output were skipped because they are invalid:"+
					"\n\n- comments[2]: \"line\" must be a positive integer"+marker).Return(created, nil)
			},
		},
		{
			name:         "the diff can't be read: everything is listed in the body",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().ListFiles(gomock.Any(), owner, repo, number, diffPageSize, 1).
					Return(nil, nil, errors.New("boom"))
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest,
					) (*github.PullRequestReview, error) {
						require.Nil(t, req.Comments)
						require.Contains(t, req.GetBody(), "couldn't be read, so these findings are listed here")
						require.Contains(t, req.GetBody(), "- `a.go` line 1: Add the license header")
						require.Contains(t, req.GetBody(), "- `a.go` line 50: Not in the diff")
						return created, nil
					})
			},
		},
		{
			name:         "GitHub rejects the line comments: retried without them",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().ListFiles(gomock.Any(), owner, repo, number, diffPageSize, 1).
					Return(aGo, &github.Response{}, nil)
				gomock.InOrder(
					m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
						Return(nil, unprocessable),
					m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
						DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest,
						) (*github.PullRequestReview, error) {
							require.Nil(t, req.Comments)
							require.Equal(t, sha, req.GetCommitID())
							require.Contains(t, req.GetBody(), "GitHub didn't accept these findings as line comments")
							require.Contains(t, req.GetBody(), "- `a.go` line 1: Add the license header")
							return created, nil
						}),
				)
			},
		},
		{
			name:         "the retry also fails: its error is returned",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().ListFiles(gomock.Any(), owner, repo, number, diffPageSize, 1).
					Return(aGo, &github.Response{}, nil)
				// Exactly two attempts, both for the evaluated commit.
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest,
					) (*github.PullRequestReview, error) {
						require.Equal(t, sha, req.GetCommitID())
						return nil, unprocessable
					}).Times(2)
			},
			expectedErr: enginerr.ErrActionFailed,
		},
		{
			name:         "other errors are not retried",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().ListFiles(gomock.Any(), owner, repo, number, diffPageSize, 1).
					Return(aGo, &github.Response{}, nil)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, gomock.Any()).
					Return(nil, errors.New("boom"))
			},
			expectedErr: enginerr.ErrActionFailed,
		},
		{
			name:         "output of the wrong shape doesn't fail the action",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       "a plain string",
			setting:      models.ActionOptOn,
			mockSetup: func(m *mock_provifv1.MockReviewPublisher) {
				noReviews(m)
				m.EXPECT().CreateReview(gomock.Any(), owner, repo, number, &github.PullRequestReviewRequest{
					Body: github.String("Found problems" +
						"\n\n1 line comment(s) from the rule output were skipped because they are invalid:" +
						"\n\n- the rule output is not an object, so \"comments\" can't be read from it" + marker),
					Event: github.String("COMMENT"),
				}).Return(created, nil)
			},
		},
		{
			name:         "dry run makes no calls",
			lineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{FromOutput: "comments"},
			output:       comments,
			setting:      models.ActionOptDryRun,
			mockSetup:    func(*mock_provifv1.MockReviewPublisher) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			gh := mock_provifv1.NewMockReviewPublisher(ctrl)
			tt.mockSetup(gh)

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

func ptr(s string) *string {
	return &s
}
