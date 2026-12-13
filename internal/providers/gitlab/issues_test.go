// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// issueJSON is a GitLab issue as the issues API returns it.
func issueJSON(iid int, state string) string {
	return fmt.Sprintf(`{"id": 900, "iid": %d, "title": "Enable branch protection",
		"description": "body", "state": %q, "web_url": "https://gitlab.com/group/proj/-/issues/%d"}`,
		iid, state, iid)
}

type recordedRequest struct {
	method string
	path   string // escaped path, so a project ID like group%2Fproj stays visible
	query  string
	body   map[string]any
}

// issueServer answers each "METHOD escaped-path" with the given status and body
// and records every request it receives.
func issueServer(t *testing.T, routes map[string]func() (int, string)) (*httptest.Server, func() []recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var reqs []recordedRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recordedRequest{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.RawQuery}
		if r.ContentLength > 0 {
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&rec.body))
		}
		mu.Lock()
		reqs = append(reqs, rec)
		mu.Unlock()

		route, ok := routes[r.Method+" "+r.URL.EscapedPath()]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		status, body := route()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, err := fmt.Fprint(w, body)
		assert.NoError(t, err)
	}))
	t.Cleanup(ts.Close)
	return ts, func() []recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedRequest(nil), reqs...)
	}
}

func ok(body string) func() (int, string) {
	return func() (int, string) { return http.StatusOK, body }
}

func created(body string) func() (int, string) {
	return func() (int, string) { return http.StatusCreated, body }
}

func TestGitlabClient_ImplementsIssuePublisher(t *testing.T) {
	t.Parallel()

	_, err := provifv1.As[provifv1.IssuePublisher](newTestGitlabProvider("https://gitlab.example.com"))
	require.NoError(t, err)
}

func TestCreateIssue(t *testing.T) {
	t.Parallel()

	ts, requests := issueServer(t, map[string]func() (int, string){
		"GET /users":                         ok(`[{"id": 42, "username": "alice"}]`),
		"POST /projects/group%2Fproj/issues": created(issueJSON(7, "opened")),
	})

	issue, err := newTestGitlabProvider(ts.URL).CreateIssue(context.Background(),
		"group", "proj", "Enable branch protection", "body", []string{"security", "minder"}, []string{"alice"})
	require.NoError(t, err)

	// The issue number is the per-project iid, not the global id.
	assert.Equal(t, 7, issue.GetNumber())
	assert.Equal(t, "open", issue.GetState())
	assert.Equal(t, "Enable branch protection", issue.GetTitle())
	assert.Equal(t, "body", issue.GetBody())
	assert.Equal(t, "https://gitlab.com/group/proj/-/issues/7", issue.GetHTMLURL())

	reqs := requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "username=alice", reqs[0].query)
	assert.Equal(t, map[string]any{
		"title":        "Enable branch protection",
		"description":  "body",
		"labels":       "security,minder",
		"assignee_ids": []any{float64(42)},
	}, reqs[1].body)
}

func TestCreateIssue_NoLabelsOrAssignees(t *testing.T) {
	t.Parallel()

	ts, requests := issueServer(t, map[string]func() (int, string){
		"POST /projects/group%2Fproj/issues": created(issueJSON(1, "opened")),
	})

	_, err := newTestGitlabProvider(ts.URL).CreateIssue(context.Background(),
		"group", "proj", "Enable branch protection", "body", nil, nil)
	require.NoError(t, err)

	reqs := requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, map[string]any{"title": "Enable branch protection", "description": "body"}, reqs[0].body)
}

func TestCreateIssue_UnknownAssignee(t *testing.T) {
	t.Parallel()

	ts, requests := issueServer(t, map[string]func() (int, string){
		"GET /users": ok(`[]`),
	})

	_, err := newTestGitlabProvider(ts.URL).CreateIssue(context.Background(),
		"group", "proj", "t", "b", nil, []string{"ghost"})
	require.ErrorContains(t, err, `"ghost"`)

	// No issue is created when an assignee cannot be resolved.
	assert.Len(t, requests(), 1)
}

func TestCreateIssue_ServerError(t *testing.T) {
	t.Parallel()

	ts, _ := issueServer(t, map[string]func() (int, string){
		"POST /projects/group%2Fproj/issues": func() (int, string) {
			return http.StatusForbidden, `{"message":"403 Forbidden"}`
		},
	})

	_, err := newTestGitlabProvider(ts.URL).CreateIssue(context.Background(), "group", "proj", "t", "b", nil, nil)
	require.ErrorContains(t, err, "403")
}

func TestGetIssue(t *testing.T) {
	t.Parallel()

	ts, _ := issueServer(t, map[string]func() (int, string){
		"GET /projects/group%2Fproj/issues/7": ok(issueJSON(7, "closed")),
	})

	issue, err := newTestGitlabProvider(ts.URL).GetIssue(context.Background(), "group", "proj", 7)
	require.NoError(t, err)
	assert.Equal(t, 7, issue.GetNumber())
	assert.Equal(t, "closed", issue.GetState())
}

func TestGetIssue_NotFound(t *testing.T) {
	t.Parallel()

	ts, _ := issueServer(t, nil)

	_, err := newTestGitlabProvider(ts.URL).GetIssue(context.Background(), "group", "proj", 7)
	require.ErrorIs(t, err, provifv1.ErrEntityNotFound)
}

func TestCloseIssue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		comment   string
		wantNotes int
	}{
		{name: "with a comment posts a note first", comment: "Fixed, closing.", wantNotes: 1},
		{name: "without a comment only closes", comment: "", wantNotes: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ts, requests := issueServer(t, map[string]func() (int, string){
				"POST /projects/group%2Fproj/issues/7/notes": created(`{"id": 1, "body": "note"}`),
				"PUT /projects/group%2Fproj/issues/7":        ok(issueJSON(7, "closed")),
			})

			issue, err := newTestGitlabProvider(ts.URL).CloseIssue(context.Background(), "group", "proj", 7, tt.comment)
			require.NoError(t, err)
			assert.Equal(t, "closed", issue.GetState())

			reqs := requests()
			require.Len(t, reqs, tt.wantNotes+1)
			if tt.wantNotes == 1 {
				assert.Equal(t, "POST", reqs[0].method)
				assert.Equal(t, map[string]any{"body": tt.comment}, reqs[0].body)
			}
			last := reqs[len(reqs)-1]
			assert.Equal(t, "PUT", last.method)
			assert.Equal(t, map[string]any{"state_event": "close"}, last.body)
		})
	}
}

func TestCloseIssue_NoteFailureDoesNotClose(t *testing.T) {
	t.Parallel()

	ts, requests := issueServer(t, map[string]func() (int, string){
		"POST /projects/group%2Fproj/issues/7/notes": func() (int, string) { return http.StatusInternalServerError, `{}` },
		"PUT /projects/group%2Fproj/issues/7":        ok(issueJSON(7, "closed")),
	})

	_, err := newTestGitlabProvider(ts.URL).CloseIssue(context.Background(), "group", "proj", 7, "note")
	require.Error(t, err)
	assert.Len(t, requests(), 1)
}

func TestReopenIssue(t *testing.T) {
	t.Parallel()

	ts, requests := issueServer(t, map[string]func() (int, string){
		"PUT /projects/group%2Fproj/issues/7": ok(issueJSON(7, "opened")),
	})

	issue, err := newTestGitlabProvider(ts.URL).ReopenIssue(context.Background(), "group", "proj", 7)
	require.NoError(t, err)
	assert.Equal(t, "open", issue.GetState())

	reqs := requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, map[string]any{"state_event": "reopen"}, reqs[0].body)
}

func TestIssueProjectPath_SubgroupIsEscaped(t *testing.T) {
	t.Parallel()

	ts, _ := issueServer(t, map[string]func() (int, string){
		"GET /projects/group%2Fsub%2Fproj/issues/3": ok(issueJSON(3, "opened")),
	})

	_, err := newTestGitlabProvider(ts.URL).GetIssue(context.Background(), "group/sub", "proj", 3)
	require.NoError(t, err)
}
