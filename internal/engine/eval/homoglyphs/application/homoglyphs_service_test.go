// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"

	pbinternal "github.com/mindersec/minder/internal/proto"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

const (
	headSHA = "1111111111111111111111111111111111111111"
	oldSHA  = "2222222222222222222222222222222222222222"

	// Reviews as posted before each homoglyphs type had its own marker. These
	// are spelled out because such reviews exist on GitHub and can't change.
	legacyMarker          = "<!-- minder: pr-review-homoglyphs-body -->"
	legacyInvisibleReview = legacyMarker + "\n\n" +
		"### :warning: Minder Has Identified Potential Invisible Unicode Characters\n\n" +
		"These characters could be indicative of malicious code practices.\n" +
		"Please review the content to ensure its integrity and safety."
	legacyMixedReview = legacyMarker + "\n\n" +
		"### :warning: Minder Has Identified Potential Mixed Scripts\n\n" +
		"This combination can be indicative of an attempt to obscure malicious code or phishing attempts.\n" +
		"Please review the content carefully to ensure its integrity and safety."

	// The markers of the reviews which are posted now. Changing them would
	// make Minder lose track of its existing reviews.
	invisibleCharsMarker = "<!-- minder: pr-review-homoglyphs-invisible-characters-body -->"
	mixedScriptsMarker   = "<!-- minder: pr-review-homoglyphs-mixed-scripts-body -->"

	// The first letter of "admin" is a Cyrillic one here.
	mixedScriptsLine = "var \u0430dmin = 1"
	invisibleLine    = "var x\u200b = 2"
)

type finding struct {
	path string
	line int
	body string
}

var (
	mixedFinding     = finding{"main.go", 3, "**Mixed Scripts Found:**"}
	invisibleFinding = finding{"main.go", 4, "**Invisible Characters Found:**"}
)

// fakeReviews keeps the reviews of one pull request, like GitHub does.
type fakeReviews struct {
	interfaces.GitHubIssuePRClient

	reviews   []*github.PullRequestReview
	created   []*github.PullRequestReviewRequest
	dismissed []int64
	listErr   error
}

func (f *fakeReviews) add(body, sha, state string) {
	f.reviews = append(f.reviews, &github.PullRequestReview{
		ID:       github.Int64(int64(len(f.reviews) + 1)),
		Body:     github.String(body),
		CommitID: github.String(sha),
		State:    github.String(state),
	})
}

func (f *fakeReviews) ListReviews(
	context.Context, string, string, int, *github.ListOptions,
) ([]*github.PullRequestReview, error) {
	return f.reviews, f.listErr
}

func (f *fakeReviews) CreateReview(
	_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest,
) (*github.PullRequestReview, error) {
	f.created = append(f.created, req)
	f.add(req.GetBody(), req.GetCommitID(), "COMMENTED")
	return f.reviews[len(f.reviews)-1], nil
}

func (f *fakeReviews) DismissReview(
	_ context.Context, _, _ string, _ int, id int64, _ *github.PullRequestReviewDismissalRequest,
) (*github.PullRequestReview, error) {
	f.dismissed = append(f.dismissed, id)
	// A dismissal that fails must not prevent the new review.
	return nil, errors.New("cannot dismiss review")
}

// findings returns every line comment posted on the pull request.
func (f *fakeReviews) findings() []finding {
	var out []finding
	for _, req := range f.created {
		for _, c := range req.Comments {
			out = append(out, finding{c.GetPath(), c.GetLine(), c.GetBody()})
		}
	}
	return out
}

func requireFindings(t *testing.T, want []finding, got []finding) {
	t.Helper()
	require.Len(t, got, len(want))
	for _, w := range want {
		require.Condition(t, func() bool {
			for _, g := range got {
				if g.path == w.path && g.line == w.line && strings.HasPrefix(g.body, w.body) {
					return true
				}
			}
			return false
		}, "missing %+v in %+v", w, got)
	}
}

func evalHomoglyphs(t *testing.T, client interfaces.GitHubIssuePRClient, homoglyphsType, line3, line4 string) error {
	t.Helper()

	// Each evaluation gets a new evaluator, as in the engine.
	evaluator, err := NewHomoglyphsEvaluator(context.Background(),
		&pb.RuleType_Definition_Eval_Homoglyphs{Type: homoglyphsType}, client)
	require.NoError(t, err)

	_, err = evaluator.Eval(context.Background(), nil, nil, nil, &interfaces.Ingested{
		Object: &pbinternal.PrContents{
			Pr: &pbinternal.PullRequest{RepoOwner: "owner", RepoName: "repo", Number: 1, CommitSha: headSHA},
			Files: []*pbinternal.PrContents_File{{
				Name: "main.go",
				PatchLines: []*pbinternal.PrContents_File_Line{
					{LineNumber: 3, Content: line3},
					{LineNumber: 4, Content: line4},
				},
			}},
		},
	})
	return err
}

// Both homoglyphs types review the same pull request, so one must not take the
// other's review for its own and drop its findings.
func TestHomoglyphsTypesReviewSameCommit(t *testing.T) {
	t.Parallel()

	const clean = "var y = 3"

	tests := []struct {
		name         string
		types        []string
		line3, line4 string
		want         []finding
	}{
		{
			name:  "mixed scripts only",
			types: []string{mixedScript},
			line3: mixedScriptsLine, line4: invisibleLine,
			want: []finding{mixedFinding},
		},
		{
			name:  "invisible characters only",
			types: []string{invisibleCharacters},
			line3: mixedScriptsLine, line4: invisibleLine,
			want: []finding{invisibleFinding},
		},
		{
			name:  "invisible characters, then mixed scripts",
			types: []string{invisibleCharacters, mixedScript},
			line3: mixedScriptsLine, line4: invisibleLine,
			want: []finding{invisibleFinding, mixedFinding},
		},
		{
			name:  "mixed scripts, then invisible characters",
			types: []string{mixedScript, invisibleCharacters},
			line3: mixedScriptsLine, line4: invisibleLine,
			want: []finding{mixedFinding, invisibleFinding},
		},
		{
			name:  "both types, one violation",
			types: []string{invisibleCharacters, mixedScript},
			line3: mixedScriptsLine, line4: clean,
			want: []finding{mixedFinding},
		},
		{
			name:  "both types, no violations",
			types: []string{invisibleCharacters, mixedScript},
			line3: clean, line4: clean,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			client := &fakeReviews{}
			// The second round must not add reviews.
			for range 2 {
				failures := 0
				for _, homoglyphsType := range tt.types {
					if err := evalHomoglyphs(t, client, homoglyphsType, tt.line3, tt.line4); err != nil {
						require.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
						failures++
					}
				}
				require.Equal(t, len(tt.want), failures)
				require.Len(t, client.created, len(tt.want))
				requireFindings(t, tt.want, client.findings())
			}
			require.Empty(t, client.dismissed)
		})
	}
}

func TestHomoglyphsPreviousReviews(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// homoglyphsType is the type which is evaluated, mixed scripts if empty
		homoglyphsType string
		body           string
		sha            string
		state          string
		wantReview     bool
		wantDismissed  bool
	}{
		{name: "own review on this commit", body: mixedScriptsMarker + "\n\nfindings", sha: headSHA},
		{
			name:           "own invisible characters review on this commit",
			homoglyphsType: invisibleCharacters, body: invisibleCharsMarker + "\n\nfindings", sha: headSHA,
		},
		{name: "own legacy review on this commit", body: legacyMixedReview, sha: headSHA},
		{name: "own legacy review on an older commit", body: legacyMixedReview, sha: oldSHA, wantReview: true, wantDismissed: true},
		{
			name:           "own legacy invisible characters review on this commit",
			homoglyphsType: invisibleCharacters, body: legacyInvisibleReview, sha: headSHA,
		},
		{
			name:           "own legacy invisible characters review on an older commit",
			homoglyphsType: invisibleCharacters, body: legacyInvisibleReview, sha: oldSHA, wantReview: true, wantDismissed: true,
		},
		{name: "own legacy review, dismissed", body: legacyMixedReview, sha: headSHA, state: "DISMISSED", wantReview: true},
		{name: "other type's legacy review on this commit", body: legacyInvisibleReview, sha: headSHA, wantReview: true},
		{name: "other type's legacy review on an older commit", body: legacyInvisibleReview, sha: oldSHA, wantReview: true},
		{name: "unattributable legacy review on this commit", body: legacyMarker, sha: headSHA, wantReview: true},
		{name: "unattributable legacy review on an older commit", body: legacyMarker + "\n\nedited", sha: oldSHA, wantReview: true},
		{
			name: "legacy review without findings",
			body: legacyMarker + "\n\n### :white_check_mark: No Mixed Scripts Detected.", sha: headSHA, wantReview: true,
		},
		{name: "person quoting a legacy review", body: "> " + legacyMixedReview, sha: headSHA, wantReview: true},
		{
			name: "person quoting a review",
			body: "> " + mixedScriptsMarker + "\n\nIs this a false positive?", sha: headSHA, wantReview: true,
		},
		{name: "person's review", body: "LGTM", sha: headSHA, wantReview: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			client := &fakeReviews{}
			state := tt.state
			if state == "" {
				state = "COMMENTED"
			}
			client.add(tt.body, tt.sha, state)

			homoglyphsType, want := mixedScript, mixedFinding
			if tt.homoglyphsType == invisibleCharacters {
				homoglyphsType, want = invisibleCharacters, invisibleFinding
			}
			err := evalHomoglyphs(t, client, homoglyphsType, mixedScriptsLine, invisibleLine)
			require.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
			require.Equal(t, tt.body, client.reviews[0].GetBody())

			if tt.wantReview {
				requireFindings(t, []finding{want}, client.findings())
			} else {
				require.Empty(t, client.created)
			}
			if tt.wantDismissed {
				require.Equal(t, []int64{1}, client.dismissed)
			} else {
				require.Empty(t, client.dismissed)
			}
		})
	}
}

// After a push, each type replaces its own review and leaves the other's alone.
func TestHomoglyphsTypesReviewNewCommit(t *testing.T) {
	t.Parallel()

	types := []string{invisibleCharacters, mixedScript}
	for i, homoglyphsType := range types {
		t.Run(homoglyphsType, func(t *testing.T) {
			t.Parallel()

			client := &fakeReviews{}
			for _, previous := range types {
				require.Error(t, evalHomoglyphs(t, client, previous, mixedScriptsLine, invisibleLine))
			}
			require.Len(t, client.reviews, len(types))
			for _, r := range client.reviews {
				r.CommitID = github.String(oldSHA)
			}

			require.Error(t, evalHomoglyphs(t, client, homoglyphsType, mixedScriptsLine, invisibleLine))
			require.Equal(t, []int64{client.reviews[i].GetID()}, client.dismissed)
			require.Len(t, client.created, len(types)+1)
		})
	}
}

func TestHomoglyphsListReviewsError(t *testing.T) {
	t.Parallel()

	client := &fakeReviews{listErr: errors.New("list failed")}
	err := evalHomoglyphs(t, client, mixedScript, mixedScriptsLine, invisibleLine)
	require.ErrorIs(t, err, client.listErr)
	require.Empty(t, client.created)
}
