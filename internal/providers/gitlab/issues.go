// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/go-github/v63/github"

	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

var _ provifv1.IssuePublisher = (*gitlabClient)(nil)

// glIssue holds the fields of a GitLab issue that IssuePublisher callers use.
type glIssue struct {
	IID         int    `json:"iid"`
	Title       string `json:"title"`
	Description string `json:"description"`
	State       string `json:"state"`
	WebURL      string `json:"web_url"`
}

// toGitHub converts a GitLab issue to the go-github type the IssuePublisher
// interface returns. The issue number is GitLab's per-project iid, which is
// the number in the issue's URL; the global id is not usable in project paths.
func (i *glIssue) toGitHub() *github.Issue {
	state := i.State
	if state == "opened" {
		state = "open"
	}
	return &github.Issue{
		Number:  github.Int(i.IID),
		Title:   github.String(i.Title),
		Body:    github.String(i.Description),
		State:   github.String(state),
		HTMLURL: github.String(i.WebURL),
	}
}

// issuesPath returns the issues API path for the project at owner/repo.
// GitLab accepts a URL-encoded "namespace/project" path wherever it takes a
// project ID, so subgroups ("group/sub") work too.
//
// shortcut: repository entities store the namespace's own path and the
// project's display name (see gitlabProjectToProperties), not its
// path_with_namespace, so this only finds top-level projects whose name equals
// their path. Upgrade once the issue remediation can pass the project ID.
func issuesPath(owner, repo string) string {
	return "projects/" + url.PathEscape(owner+"/"+repo) + "/issues"
}

// CreateIssue creates an issue in the given project.
func (c *gitlabClient) CreateIssue(
	ctx context.Context,
	owner, repo string,
	title string,
	body string,
	labels []string,
	assignees []string,
) (*github.Issue, error) {
	req := map[string]any{
		"title":       title,
		"description": body,
	}
	if len(labels) > 0 {
		req["labels"] = strings.Join(labels, ",")
	}
	if len(assignees) > 0 {
		// GitLab assigns by user ID, while rule types name assignees by username.
		ids := make([]int, 0, len(assignees))
		for _, username := range assignees {
			id, err := c.userID(ctx, username)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		req["assignee_ids"] = ids
	}

	issue, err := restSend[glIssue](ctx, c, http.MethodPost, issuesPath(owner, repo), req)
	if err != nil {
		return nil, fmt.Errorf("failed to create issue: %w", err)
	}
	return issue.toGitHub(), nil
}

// GetIssue gets the issue with the given iid.
func (c *gitlabClient) GetIssue(ctx context.Context, owner, repo string, number int) (*github.Issue, error) {
	issue, _, err := restGet[glIssue](ctx, c, fmt.Sprintf("%s/%d", issuesPath(owner, repo), number))
	if err != nil {
		return nil, fmt.Errorf("failed to get issue %d: %w", number, err)
	}
	return issue.toGitHub(), nil
}

// CloseIssue closes the issue with the given iid. If comment is non-empty, it
// is posted on the issue as a note before closing it.
func (c *gitlabClient) CloseIssue(
	ctx context.Context,
	owner, repo string,
	number int,
	comment string,
) (*github.Issue, error) {
	issuePath := fmt.Sprintf("%s/%d", issuesPath(owner, repo), number)
	if comment != "" {
		if _, err := restSend[json.RawMessage](ctx, c, http.MethodPost, issuePath+"/notes",
			map[string]any{"body": comment}); err != nil {
			return nil, fmt.Errorf("failed to add comment to issue %d: %w", number, err)
		}
	}
	return c.setIssueState(ctx, issuePath, number, "close")
}

// ReopenIssue reopens the issue with the given iid.
func (c *gitlabClient) ReopenIssue(ctx context.Context, owner, repo string, number int) (*github.Issue, error) {
	return c.setIssueState(ctx, fmt.Sprintf("%s/%d", issuesPath(owner, repo), number), number, "reopen")
}

func (c *gitlabClient) setIssueState(
	ctx context.Context, issuePath string, number int, event string,
) (*github.Issue, error) {
	issue, err := restSend[glIssue](ctx, c, http.MethodPut, issuePath, map[string]any{"state_event": event})
	if err != nil {
		return nil, fmt.Errorf("failed to %s issue %d: %w", event, number, err)
	}
	return issue.toGitHub(), nil
}

// userID returns the ID of the GitLab user with the given username.
func (c *gitlabClient) userID(ctx context.Context, username string) (int, error) {
	users, _, err := restGet[[]struct {
		ID int `json:"id"`
	}](ctx, c, "users?"+url.Values{"username": []string{username}}.Encode())
	if err != nil {
		return 0, fmt.Errorf("failed to look up GitLab user %q: %w", username, err)
	}
	if len(users) == 0 {
		return 0, fmt.Errorf("GitLab user %q not found", username)
	}
	return users[0].ID, nil
}
