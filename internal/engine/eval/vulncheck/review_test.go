// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package vulncheck provides the vulnerability check evaluator
package vulncheck

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"

	pbinternal "github.com/mindersec/minder/internal/proto"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/github/clients"
	mock_ghclient "github.com/mindersec/minder/internal/providers/github/mock"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/telemetry"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

const (
	githubSubmitterID = 144222806
	githubMinderID    = 123456789

	minderReviewID  = 987654321
	minderReviewUrl = "https://github.com/repos/jakubtestorg/bad-npm/pulls/43#pullrequestreview-987654321"

	commitSHA        = "27d6810b861c81e8c61e09c651875f5a976781d1"
	anotherCommitSha = "27d6810b861c81e8c61e09c651875f5a976781d2"
)

func TestReviewPrHandlerNoVulnerabilities(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubSubmitterID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	report := createStatusReport(noVulsFoundText, commitSHA, 0)

	expBody, err := report.render()
	require.NoError(t, err)
	require.NotNil(t, expBody)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{}, nil)

	mockClient.EXPECT().
		CreateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(&github.IssueComment{ID: new(int64(123))}, nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerVulnerabilitiesDifferentIdentities(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte(`+    "mongodb": {
+      "version": "5.1.0",
+      }`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: server.URL,
		},
	}

	patchPackage := &packageJson{
		Name:    "mongodb",
		Version: "0.6.0",
		Dist: struct {
			Integrity string `json:"integrity"`
			Tarball   string `json:"tarball"`
		}{
			Integrity: "sha512-+1+2+3+4+5+6+7+8+9+0",
			Tarball:   "https://registry.npmjs.org/mongodb/-/mongodb-0.6.0.tgz",
		},
	}
	mockClient.EXPECT().
		NewRequest("GET", server.URL, nil).
		Return(http.NewRequest("GET", server.URL, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("mongodb", "0.5.0"),
		}, nil)

	vulnResp := VulnerabilityResponse{
		[]Vulnerability{
			{ID: "mongodb", Fixed: "0.6.0"},
		},
	}
	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, patchPackage)
	require.NoError(t, err)

	statusReport := createStatusReport(vulnsFoundText, commitSHA, 0, dependencyVulnerabilities{
		Dependency:      dep.Dep,
		Vulnerabilities: vulnResp.Vulns,
		PatchVersion:    "0.6.0",
	},
	)

	expStatusBody, err := statusReport.render()
	require.NoError(t, err)
	require.NotEmpty(t, expStatusBody)

	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), &github.PullRequestReviewRequest{
			CommitID: new(commitSHA),
			Event:    new("REQUEST_CHANGES"),
			Comments: []*github.DraftReviewComment{
				{
					Path:      dep.File.Name,
					StartLine: new(4),
					Line:      new(6),
					Body:      "```suggestion\n      \"version\": \"0.6.0\",\n      \"resolved\": \"https://registry.npmjs.org/mongodb/-/mongodb-0.6.0.tgz\",\n      \"integrity\": \"sha512-+1+2+3+4+5+6+7+8+9+0\",\n```\n",
				},
			},
		}).Return(&github.PullRequestReview{HTMLURL: new(minderReviewUrl)}, nil)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID: new(int64(12345)), User: &github.User{ID: new(int64(githubMinderID))}, Body: new(statusBodyMagicComment)},
		}, nil)

	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), expStatusBody).
		Return(nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerVulnerabilitiesErrLookUpPackage(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte(`+    "mongodb": {
+      "version": "5.1.0",
+      }`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: server.URL,
		},
	}

	patchPackage := &packageJson{
		formatterMeta: formatterMeta{
			pkgRegistryLookupError: ErrPkgNotFound,
		},
		Name:    "mongodb",
		Version: "0.6.0",
	}
	mockClient.EXPECT().
		NewRequest("GET", server.URL, nil).
		Return(http.NewRequest("GET", server.URL, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("mongodb", "0.5.0"),
		}, nil)

	vulnResp := VulnerabilityResponse{
		[]Vulnerability{
			{ID: "mongodb"},
		},
	}
	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, patchPackage)
	require.NoError(t, err)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{}, nil)

	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), &github.PullRequestReviewRequest{
			CommitID: new(commitSHA),
			Event:    new("REQUEST_CHANGES"),
			Comments: []*github.DraftReviewComment{
				{
					Path: dep.File.Name,
					Line: new(4),
					Body: pkgRepoInfoNotFound,
				},
			}}).Return(
		&github.PullRequestReview{
			HTMLURL: new(minderReviewUrl),
			ID:      new(int64(minderReviewID)),
		}, nil)

	mockClient.EXPECT().
		CreateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(&github.IssueComment{ID: new(int64(123))}, nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerVulnerabilitiesWithNoPatchVersion(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte(`+    "mongodb": {
+      "version": "5.1.0",
+      }`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: server.URL,
		},
	}

	patchPackage := &packageJson{Name: "mongodb"}
	mockClient.EXPECT().
		NewRequest("GET", server.URL, nil).
		Return(http.NewRequest("GET", server.URL, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("mongodb", "0.5.0"),
		}, nil)

	vulnResp := VulnerabilityResponse{
		[]Vulnerability{
			{ID: "mongodb"},
		},
	}
	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, patchPackage)
	require.NoError(t, err)

	statusReport := createStatusReport(vulnsFoundText, commitSHA, 0, dependencyVulnerabilities{
		Dependency:      dep.Dep,
		Vulnerabilities: vulnResp.Vulns,
		PatchVersion:    "",
	},
	)

	expStatusBody, err := statusReport.render()
	require.NoError(t, err)
	require.NotEmpty(t, expStatusBody)

	expCommentBody := fmt.Sprintf(vulnFoundWithNoPatchFmt, dep.Dep.Name)

	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), &github.PullRequestReviewRequest{
			CommitID: new(commitSHA),
			Event:    new("REQUEST_CHANGES"),
			Comments: []*github.DraftReviewComment{
				{
					Path: dep.File.Name,
					Line: new(4),
					Body: expCommentBody,
				},
			},
		}).Return(&github.PullRequestReview{HTMLURL: new(minderReviewUrl)}, nil)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID: new(int64(12345)), User: &github.User{ID: new(int64(githubMinderID))}, Body: new(statusBodyMagicComment)},
		}, nil)

	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), expStatusBody).
		Return(nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerVulnerabilitiesDismissReview(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(minderReviewID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	vulnResp := VulnerabilityResponse{
		[]Vulnerability{
			{ID: "mongodb"},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte(`+    "mongodb": {
+      "version": "5.1.0",
+      }`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: server.URL,
		},
	}

	patchPackage := &packageJson{Name: "mongodb"}
	mockClient.EXPECT().
		NewRequest("GET", server.URL, nil).
		Return(http.NewRequest("GET", server.URL, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("mongodb", "0.5.0"),
		}, nil)

	statusReport := createStatusReport(vulnsFoundText, commitSHA, minderReviewID, dependencyVulnerabilities{
		Dependency:      dep.GetDep(),
		Vulnerabilities: vulnResp.Vulns,
		PatchVersion:    "",
	})

	statusComment, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   minderReviewID,
	})
	require.NoError(t, err)

	expStatusBody, err := statusReport.render()
	require.NoError(t, err)
	require.NotEmpty(t, expStatusBody)

	mockClient.EXPECT().DismissReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), int64(minderReviewID),
		&github.PullRequestDismissReviewRequest{
			Message: reviewBodyDismissCommentText,
		})

	expCommentBody := fmt.Sprintf(vulnFoundWithNoPatchFmt, dep.Dep.Name)

	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), &github.PullRequestReviewRequest{
			CommitID: new(commitSHA),
			Event:    new("REQUEST_CHANGES"),
			Comments: []*github.DraftReviewComment{
				{
					Path: dep.File.Name,
					Line: new(4),
					Body: expCommentBody,
				},
			}}).Return(
		&github.PullRequestReview{
			HTMLURL: new(minderReviewUrl),
			ID:      new(int64(minderReviewID)),
		}, nil)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID: new(int64(12345)), User: &github.User{ID: new(int64(minderReviewID))}, Body: new(statusComment)},
		}, nil)

	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), expStatusBody).
		Return(nil)

	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, patchPackage)
	require.NoError(t, err)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestCommitStatusHandlerNoVulnerabilities(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubSubmitterID), nil)
	handler, err := newCommitStatusPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	report := createStatusReport(noVulsFoundText, commitSHA, 0)

	expBody, err := report.render()
	require.NoError(t, err)
	require.NotNil(t, expBody)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{}, nil)

	mockClient.EXPECT().
		CreateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), expBody).
		Return(&github.IssueComment{ID: new(int64(123))}, nil)

	mockClient.EXPECT().SetCommitStatus(gomock.Any(), pr.RepoOwner, pr.RepoName, commitSHA, &github.RepoStatus{
		State:       new("success"),
		Description: new(noVulsFoundText),
		Context:     new(commitStatusContext),
	})

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestCommitStatusPrHandlerWithVulnerabilities(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newCommitStatusPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte(`+    "mongodb": {
+      "version": "5.1.0",
+      }`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: server.URL,
		},
	}

	patchPackage := &packageJson{
		Name:    "mongodb",
		Version: "0.6.0",
		Dist: struct {
			Integrity string `json:"integrity"`
			Tarball   string `json:"tarball"`
		}{
			Integrity: "sha512-+1+2+3+4+5+6+7+8+9+0",
			Tarball:   "https://registry.npmjs.org/mongodb/-/mongodb-0.6.0.tgz",
		},
	}
	mockClient.EXPECT().
		NewRequest("GET", server.URL, nil).
		Return(http.NewRequest("GET", server.URL, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("mongodb", "0.5.0"),
		}, nil)

	vulnResp := VulnerabilityResponse{
		[]Vulnerability{
			{ID: "mongodb", Fixed: "0.6.0"},
		},
	}
	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, patchPackage)
	require.NoError(t, err)

	statusReport := createStatusReport(vulnsFoundText, commitSHA, 0, dependencyVulnerabilities{
		Dependency:      dep.GetDep(),
		Vulnerabilities: vulnResp.Vulns,
		PatchVersion:    "0.6.0",
	})

	expStatusBody, err := statusReport.render()
	require.NoError(t, err)
	require.NotEmpty(t, expStatusBody)

	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), &github.PullRequestReviewRequest{
			CommitID: new(commitSHA),
			Event:    new("COMMENT"),
			Comments: []*github.DraftReviewComment{
				{
					Path:      dep.File.Name,
					StartLine: new(4),
					Line:      new(6),
					Body: "```suggestion\n" +
						"      \"version\": \"0.6.0\",\n" +
						"      \"resolved\": \"https://registry.npmjs.org/mongodb/-/mongodb-0.6.0.tgz\",\n" +
						"      \"integrity\": \"sha512-+1+2+3+4+5+6+7+8+9+0\",\n" +
						"```\n",
				},
			},
		}).Return(&github.PullRequestReview{HTMLURL: new(minderReviewUrl)}, nil)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{}, nil)

	mockClient.EXPECT().
		CreateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), expStatusBody).
		Return(&github.IssueComment{ID: new(int64(123))}, nil)

	mockClient.EXPECT().SetCommitStatus(gomock.Any(), pr.RepoOwner, pr.RepoName, commitSHA, &github.RepoStatus{
		State:       new("failure"),
		Description: new(vulnsFoundTextShort),
		Context:     new(commitStatusContext),
	})

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerReviewPriorReview(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	mockClient.EXPECT().DismissReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), int64(minderReviewID),
		&github.PullRequestDismissReviewRequest{
			Message: reviewBodyDismissCommentText,
		})

	statusComment, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   minderReviewID,
	})
	require.NoError(t, err)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID: new(int64(12345)), User: &github.User{ID: new(int64(githubMinderID))}, Body: new(statusComment)},
		}, nil)

	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
		Return(nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
	//require.Equal(t, handler., latestReviewOnPR)
}

// GitHub lists issue comments oldest first. If a PR already has more than one
// Minder status comment, the newest one is used.
func TestReviewPrHandlerUsesLatestStatusComment(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	staleComment, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   111,
	})
	require.NoError(t, err)
	latestComment, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   minderReviewID,
	})
	require.NoError(t, err)

	minder := &github.User{ID: new(int64(githubMinderID))}
	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{
			{ID: new(int64(1)), User: minder, Body: new(staleComment)},
			{ID: new(int64(2)), User: &github.User{ID: new(int64(githubSubmitterID))}, Body: new("lgtm")},
			{ID: new(int64(3)), User: minder, Body: new(latestComment)},
		}, nil)

	mockClient.EXPECT().DismissReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), int64(minderReviewID),
		&github.PullRequestDismissReviewRequest{
			Message: reviewBodyDismissCommentText,
		})
	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(3), gomock.Any()).
		Return(nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerVulnerabilitiesAndNoPriorReview(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	// Create a single comment to pretend some vulns were found
	handler.comments = []*github.DraftReviewComment{{
		Body: "test",
	}}

	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(&github.PullRequestReview{HTMLURL: new(minderReviewUrl)}, nil)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID: new(int64(12345)), User: &github.User{ID: new(int64(githubMinderID))}, Body: new(statusBodyMagicComment)},
		}, nil)

	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
		Return(nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
}

func TestReviewPrHandlerReviewAlreadyExistsOnSHA(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)
	require.NotNil(t, handler)

	statusComment, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: commitSHA,
		ReviewID:   minderReviewID,
	})
	require.NoError(t, err)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID:   new(int64(12345)),
			User: &github.User{ID: new(int64(githubMinderID))},
			Body: new(statusComment),
		},
		}, nil)

	err = handler.submit(context.Background())
	require.NoError(t, err)
	require.Contains(t, handler.minderStatusReport.GetBody(), commitSHA)
}

//nolint:unparam
func createStatusReport(reviewText, sha string, reviewID int64, deps ...dependencyVulnerabilities) vulnerabilityReport {
	return &statusReport{
		StatusText:          reviewText,
		TrackedDependencies: deps,
		CommitSHA:           sha,
		ReviewID:            reviewID,
	}
}

// npmLockPatchBody returns a package-lock.json excerpt with an entry for the
// given package, as served from a PR file's patch URL. The package path is on
// line 3 and its "version" line on line 4.
func npmLockPatchBody(name, version string) io.ReadCloser {
	return io.NopCloser(strings.NewReader(fmt.Sprintf(`{
  "packages": {
    "node_modules/%s": {
      "version": "%s",
      "resolved": "https://registry.npmjs.org/%s/-/%s-%s.tgz",
      "integrity": "sha512-old",
`, name, version, name, name, version)))
}

func TestLocateDepInPr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int
		body       string
		wantLine   int
		wantIndent int
		wantErr    error
	}{
		{
			name:       "dependency found",
			statusCode: http.StatusOK,
			body:       "{\n  \"packages\": {\n    \"node_modules/mongodb\": {\n      \"version\": \"0.5.0\",\n",
			wantLine:   4,
			wantIndent: 4,
		},
		{
			name:       "dependency not in patch",
			statusCode: http.StatusOK,
			body:       "{\n  \"packages\": {\n    \"node_modules/express\": {\n      \"version\": \"4.0.0\",\n",
			wantErr:    errDepNotInPatch,
		},
		{
			name:       "other version of the dependency",
			statusCode: http.StatusOK,
			body:       "{\n  \"packages\": {\n    \"node_modules/mongodb\": {\n      \"version\": \"6.0.0\",\n",
			wantErr:    errDepNotInPatch,
		},
		{
			name:       "error response",
			statusCode: http.StatusNotFound,
			body:       "{\n  \"node_modules/mongodb\": {\n    \"version\": \"0.5.0\",\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mock_ghclient.NewMockGitHub(ctrl)
			mockClient.EXPECT().
				NewRequest("GET", "https://example.com/patch", nil).
				Return(http.NewRequest("GET", "https://example.com/patch", nil))
			mockClient.EXPECT().
				Do(gomock.Any(), gomock.Any()).
				Return(&http.Response{
					StatusCode: tt.statusCode,
					Body:       io.NopCloser(strings.NewReader(tt.body)),
				}, nil)

			dep := &pbinternal.PrDependencies_ContextualDependency{
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "mongodb",
					Version:   "0.5.0",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name:     "package-lock.json",
					PatchUrl: "https://example.com/patch",
				},
			}

			loc, err := locateDepInPr(context.Background(), mockClient, dep, &packageJson{Name: "mongodb"})
			switch {
			case tt.wantErr != nil:
				require.ErrorIs(t, err, tt.wantErr)
				require.Nil(t, loc)
			case tt.statusCode != http.StatusOK:
				require.ErrorContains(t, err, "unexpected status code")
				require.NotErrorIs(t, err, errDepNotInPatch)
				require.Nil(t, loc)
			default:
				require.NoError(t, err)
				assert.Equal(t, tt.wantLine, loc.lineToChange)
				assert.Equal(t, tt.wantIndent, loc.leadingWhitespace)
			}
		})
	}
}

// A vulnerable dependency that can't be located in the patch is still
// reported, but without a review comment on an unrelated line.
func TestReviewPrHandlerVulnerableDepNotInPatch(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newReviewPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: "https://example.com/patch",
		},
	}
	mockClient.EXPECT().
		NewRequest("GET", dep.File.PatchUrl, nil).
		Return(http.NewRequest("GET", dep.File.PatchUrl, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("express", "4.0.0"),
		}, nil)

	vulnResp := VulnerabilityResponse{[]Vulnerability{{ID: "mongodb", Fixed: "0.6.0"}}}
	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, &packageJson{Name: "mongodb", Version: "0.6.0"})
	require.NoError(t, err)
	assert.Empty(t, handler.comments, "no review comment should point at a line without the dependency")
	require.Len(t, handler.trackedDeps, 1)

	// The review still requests changes, with a body instead of inline comments.
	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(nil, nil)
	var review *github.PullRequestReviewRequest
	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int, r *github.PullRequestReviewRequest,
		) (*github.PullRequestReview, error) {
			review = r
			return &github.PullRequestReview{ID: new(int64(1))}, nil
		})
	mockClient.EXPECT().
		CreateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(&github.IssueComment{}, nil)

	require.NoError(t, handler.submit(context.Background()))
	require.NotNil(t, review)
	assert.Equal(t, "REQUEST_CHANGES", review.GetEvent())
	assert.Empty(t, review.Comments)
	assert.NotEmpty(t, review.GetBody(), "a review without inline comments needs a body")
}

func TestLocateDepInPrPrivateRepo(t *testing.T) {
	t.Parallel()

	const path = "/repos/o/r/contents/package-lock.json"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.URL.Query().Get("ref") != "abc" ||
			r.Header.Get("Authorization") != "Bearer token" ||
			r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(w, npmLockPatchBody("mongodb", "0.5.0"))
	}))
	t.Cleanup(srv.Close)

	client, err := clients.NewRestClient(
		&minderv1.GitHubProviderConfig{Endpoint: proto.String(srv.URL + "/")},
		nil, nil, nil,
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"o",
	)
	require.NoError(t, err)

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: srv.URL + path + "?ref=abc",
		},
	}

	loc, err := locateDepInPr(context.Background(), client, dep, &packageJson{Name: "mongodb"})
	require.NoError(t, err)
	assert.Equal(t, 4, loc.lineToChange)
}

func TestCommitStatusPrHandlerVulnerableDepNotInPatch(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	handler, err := newCommitStatusPrHandler(context.TODO(), pr, mockClient)
	require.NoError(t, err)

	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "mongodb",
			Version:   "0.5.0",
		},
		File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
			Name:     "package-lock.json",
			PatchUrl: "https://example.com/patch",
		},
	}
	mockClient.EXPECT().
		NewRequest("GET", dep.File.PatchUrl, nil).
		Return(http.NewRequest("GET", dep.File.PatchUrl, nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("express", "4.0.0"),
		}, nil)

	vulnResp := VulnerabilityResponse{[]Vulnerability{{ID: "mongodb", Fixed: "0.6.0"}}}
	err = handler.trackVulnerableDep(context.TODO(), dep, &vulnResp, &packageJson{Name: "mongodb", Version: "0.6.0"})
	require.NoError(t, err)

	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(nil, nil)
	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(&github.PullRequestReview{ID: new(int64(1))}, nil)
	mockClient.EXPECT().
		CreateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return(&github.IssueComment{}, nil)

	var status *github.RepoStatus
	mockClient.EXPECT().
		SetCommitStatus(gomock.Any(), pr.RepoOwner, pr.RepoName, commitSHA, gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _, _ string, s *github.RepoStatus) (*github.RepoStatus, error) {
			status = s
			return s, nil
		})

	require.NoError(t, handler.submit(context.Background()))
	require.NotNil(t, status)
	assert.Equal(t, "failure", status.GetState())
	assert.Equal(t, vulnsFoundTextShort, status.GetDescription())
}
