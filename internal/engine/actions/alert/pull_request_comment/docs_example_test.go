// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request_comment_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions/alert/pull_request_comment"
	"github.com/mindersec/minder/internal/engine/eval/rego"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	pbinternal "github.com/mindersec/minder/internal/proto"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
	mock_provifv1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

// licenseHeaderRego must match the pr_license_header example rule in
// docs/docs/how-to/custom-rules.md.
const licenseHeaderRego = `package minder

import rego.v1

# Files that need the header, and how a comment starts in each.
comment_prefixes := {".go": "//", ".yaml": "#", ".yml": "#"}

license := object.get(input.profile, "license", "Apache-2.0")

year := time.date(time.now_ns())[0]

# Added first lines, in files that need the header, that aren't the header.
missing_header contains [file.name, prefix, first_line] if {
  some file in input.ingested.files
  some ext, prefix in comment_prefixes
  endswith(file.name, ext)
  some line in file.patch_lines
  line.line_number == 1
  first_line := object.get(line, "content", "")
  not startswith(first_line, sprintf("%s SPDX-FileCopyrightText:", [prefix]))
}

violations contains {"msg": sprintf("%s has no license header", [name])} if {
  some [name, _, _] in missing_header
}

output := {"comments": [comment |
  some [name, prefix, first_line] in missing_header
  comment := {
    "file": name,
    "line": 1,
    "message": "Add the license header at the top of this file.",
    "suggestion": concat("\n", [
      sprintf("%s SPDX-FileCopyrightText: Copyright %d %s", [prefix, year, input.profile.copyright]),
      sprintf("%s SPDX-License-Identifier: %s", [prefix, license]),
      "",
      first_line,
    ]),
  }
]}
`

// TestLicenseHeaderExample runs the docs example rule against a pull request
// diff and checks the review that the pull_request_comment alert creates.
func TestLicenseHeaderExample(t *testing.T) {
	t.Parallel()

	evaluator, err := rego.NewRegoEvaluator(&pb.RuleType_Definition_Eval_Rego{
		Type: rego.ConstraintsEvaluationType.String(),
		Def:  licenseHeaderRego,
	})
	require.NoError(t, err)

	diff := &pbinternal.PrContents{Files: []*pbinternal.PrContents_File{
		{Name: "cmd/new.go", PatchLines: []*pbinternal.PrContents_File_Line{
			{LineNumber: 1, Content: "package main"},
			{LineNumber: 2},
		}},
		{Name: "cmd/ok.go", PatchLines: []*pbinternal.PrContents_File_Line{
			{LineNumber: 1, Content: "// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors"},
		}},
		{Name: "deploy/new.yaml", PatchLines: []*pbinternal.PrContents_File_Line{
			{LineNumber: 1, Content: "---"},
		}},
		{Name: "cmd/edited.go", PatchLines: []*pbinternal.PrContents_File_Line{
			{LineNumber: 40, Content: "return nil"},
		}},
		{Name: "README.md", PatchLines: []*pbinternal.PrContents_File_Line{
			{LineNumber: 1, Content: "# Minder"},
		}},
	}}

	result, evalErr := evaluator.Eval(context.Background(), map[string]any{"copyright": "The Minder Authors"},
		nil, nil, &interfaces.Ingested{Object: diff})
	require.ErrorIs(t, evalErr, interfaces.ErrEvaluationFailed)

	year := time.Now().Year()
	goSuggestion := fmt.Sprintf("// SPDX-FileCopyrightText: Copyright %d The Minder Authors\n"+
		"// SPDX-License-Identifier: Apache-2.0\n\npackage main", year)
	yamlSuggestion := fmt.Sprintf("# SPDX-FileCopyrightText: Copyright %d The Minder Authors\n"+
		"# SPDX-License-Identifier: Apache-2.0\n\n---", year)
	message := "Add the license header at the top of this file."
	addedFile := func(name string) *github.CommitFile {
		return &github.CommitFile{
			Filename: github.String(name), Status: github.String("added"), Patch: github.String("@@ -0,0 +1,2 @@"),
		}
	}

	ctrl := gomock.NewController(t)
	gh := mock_provifv1.NewMockReviewPublisher(ctrl)
	gh.EXPECT().ListReviews(gomock.Any(), "owner", "repo", 7, gomock.Any()).Return(nil, nil)
	gh.EXPECT().ListFiles(gomock.Any(), "owner", "repo", 7, 100, 1).Return([]*github.CommitFile{
		addedFile("cmd/new.go"), addedFile("deploy/new.yaml"),
	}, &github.Response{}, nil)
	gh.EXPECT().CreateReview(gomock.Any(), "owner", "repo", 7, &github.PullRequestReviewRequest{
		CommitID: github.String("abc123"),
		Body: github.String("2 new file(s) don't start with the\nlicense header. Accept the suggestions below " +
			"to add it.\n\n\n<!-- minder-rule: license -->"),
		Event: github.String("COMMENT"),
		Comments: []*github.DraftReviewComment{
			{
				Path: github.String("cmd/new.go"),
				Body: github.String(message + "\n\n```suggestion\n" + goSuggestion + "\n```"),
				Line: github.Int(1),
				Side: github.String("RIGHT"),
			},
			{
				Path: github.String("deploy/new.yaml"),
				Body: github.String(message + "\n\n```suggestion\n" + yamlSuggestion + "\n```"),
				Line: github.Int(1),
				Side: github.String("RIGHT"),
			},
		},
	}).Return(&github.PullRequestReview{ID: github.Int64(1)}, nil)

	alert, err := pull_request_comment.NewPullRequestCommentAlert("alert",
		&pb.RuleType_Definition_Alert_AlertTypePRComment{
			ReviewMessage: "{{ len .EvalResultOutput.comments }} new file(s) don't start with the\n" +
				"license header. Accept the suggestions below to add it.\n",
			LineComments: &pb.RuleType_Definition_Alert_AlertTypePRComment_LineComments{
				FromOutput: "comments",
				Format:     github.String("minder"),
			},
		}, gh, models.ActionOptOn)
	require.NoError(t, err)

	params := &engif.EvalStatusParams{
		EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{},
		Profile:          &models.ProfileAggregate{},
		Rule:             &models.RuleInstance{Name: "license"},
	}
	params.SetEvalErr(evalErr)
	params.SetEvalResult(result)

	_, err = alert.Do(context.Background(), engif.ActionCmdOn,
		&pbinternal.PullRequest{RepoOwner: "owner", RepoName: "repo", Number: 7, CommitSha: "abc123"},
		params, nil)
	require.NoError(t, err)
}
