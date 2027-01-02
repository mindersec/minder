// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/engine/eval/templates"
	pbinternal "github.com/mindersec/minder/internal/proto"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	engerrs "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

func TestFormatEvalResult(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		res         *interfaces.EvaluationResult
		err         error
		wantSt      string
		wantMsg     string
		wantDetails string
		wantOut     any
		wantErr     string
	}{
		{
			name:    "pass on nil error with output",
			res:     &interfaces.EvaluationResult{Output: map[string]any{"foo": "bar"}},
			err:     nil,
			wantSt:  "pass",
			wantMsg: "",
			wantOut: map[string]any{"foo": "bar"},
		},
		{
			name:    "pass on nil error with json.Number output",
			res:     &interfaces.EvaluationResult{Output: map[string]any{"count": json.Number("2"), "ratio": json.Number("1.5")}},
			err:     nil,
			wantSt:  "pass",
			wantMsg: "",
			wantOut: map[string]any{"count": int64(2), "ratio": float64(1.5)},
		},
		{
			name:    "output that cannot be converted returns an error",
			res:     &interfaces.EvaluationResult{Output: map[string]any{"huge": json.Number("1e400")}},
			err:     nil,
			wantErr: "cannot convert rule output",
		},
		{
			name:    "pass on nil error",
			res:     nil,
			err:     nil,
			wantSt:  "pass",
			wantMsg: "",
		},
		{
			name:    "fail on ErrEvaluationFailed",
			err:     interfaces.ErrEvaluationFailed,
			wantSt:  "fail",
			wantMsg: interfaces.ErrEvaluationFailed.Error(),
		},
		{
			name: "fail on ErrEvaluationFailed with details",
			err: engerrs.NewDetailedErrEvaluationFailed(
				templates.RegoDenyByDefaultTemplate,
				map[string]any{
					"message":    "generated message",
					"entityName": "my-group/my-entity",
				},
				"denied"),
			wantSt:      "fail",
			wantMsg:     "evaluation failure: denied",
			wantDetails: "generated message for my-group/my-entity",
		},
		{
			name:    "skip on ErrEvaluationSkipped",
			err:     interfaces.ErrEvaluationSkipped,
			wantSt:  "skip",
			wantMsg: interfaces.ErrEvaluationSkipped.Error(),
		},
		{
			name:    "skip on ErrEvaluationSkipSilently",
			err:     engerrs.NewErrEvaluationSkipSilently("entity mismatch"),
			wantSt:  "skip",
			wantMsg: "evaluation skipped silently: entity mismatch",
		},
		{
			name:    "error on unknown error",
			err:     errors.New("some unexpected error"),
			wantSt:  "error",
			wantMsg: "some unexpected error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dict, err := formatEvalResult(tt.res, tt.err)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("formatEvalResult failed: %v", err)
			}

			result, err := dictToGoMap(dict)
			if err != nil {
				t.Fatalf("dictToGoMap failed: %v", err)
			}

			want := map[string]any{"status": tt.wantSt, "message": tt.wantMsg, "details": tt.wantDetails}
			if tt.wantOut != nil {
				want["output"] = tt.wantOut
			}

			diff := cmp.Diff(want, result)
			if diff != "" {
				t.Errorf("unexpected result (-want, +got): %s", diff)
			}
		})
	}
}

func TestBuiltinEval_InvalidArgs(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}

	tests := []struct {
		name    string
		args    starlark.Tuple
		kwargs  []starlark.Tuple
		wantErr string
	}{
		{
			name:    "missing rule param",
			args:    starlark.Tuple{},
			kwargs:  nil,
			wantErr: "missing argument for rule",
		},
		{
			name:    "rule not a string",
			args:    starlark.Tuple{starlark.MakeInt(1)},
			wantErr: "got int, want string",
		},
		{
			name:    "invalid entity type",
			args:    starlark.Tuple{starlark.String("rule.yaml")},
			kwargs:  []starlark.Tuple{{starlark.String("entity"), starlark.String("not a dict")}},
			wantErr: "got string, want dict",
		},
		{
			name: "invalid params type",
			args: starlark.Tuple{starlark.String("rule.yaml")},
			kwargs: []starlark.Tuple{
				{starlark.String("params"), starlark.String("not a dict")},
			},
			wantErr: "got string, want dict",
		},
		{
			name: "invalid mock_fs type",
			args: starlark.Tuple{starlark.String("fs_check")},
			kwargs: []starlark.Tuple{
				{starlark.String("mock_fs"), starlark.String("not a dict")},
			},
			wantErr: "got string, want dict",
		},
		{
			name: "mock_fs non-string keys",
			args: starlark.Tuple{starlark.String("fs_check")},
			kwargs: []starlark.Tuple{
				{
					starlark.String("mock_fs"),
					func() *starlark.Dict {
						d := starlark.NewDict(1)
						_ = d.SetKey(starlark.MakeInt(1), starlark.String("content"))
						return d
					}(),
				},
			},
			wantErr: "mock_fs keys and values must be strings",
		},
		{
			name: "invalid alert option",
			args: starlark.Tuple{starlark.String("rule.yaml")},
			kwargs: []starlark.Tuple{
				{starlark.String("alert"), starlark.String("invalid")},
			},
			wantErr: `invalid alert argument "invalid"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tr := &testCaseRunner{}
			_, err := tr.builtinEval(thread, starlark.NewBuiltin("eval", tr.builtinEval), tt.args, tt.kwargs)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain expected string %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestMapToProto_PullRequest(t *testing.T) {
	t.Parallel()

	got, err := mapToProto("pull_request", map[string]any{
		"repo_owner": "mindersec",
		"repo_name":  "minder",
		"number":     42,
		"author_id":  1234,
	})
	if err != nil {
		t.Fatalf("mapToProto() error = %v", err)
	}

	want := &pbinternal.PullRequest{
		RepoOwner: "mindersec",
		RepoName:  "minder",
		Number:    42,
		AuthorId:  1234,
	}
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("mapToProto() mismatch (-want +got):\n%s", diff)
	}
}

func TestBuiltinEval_Alert(t *testing.T) {
	t.Parallel()

	prEntityDict := func() *starlark.Dict {
		d := starlark.NewDict(4)
		_ = d.SetKey(starlark.String("repo_owner"), starlark.String("owner"))
		_ = d.SetKey(starlark.String("repo_name"), starlark.String("repo"))
		_ = d.SetKey(starlark.String("number"), starlark.MakeInt(7))
		_ = d.SetKey(starlark.String("commit_sha"), starlark.String("abc123"))
		return d
	}

	newPRRule := func(regoType, regoDef string, alertCfg *minderv1.RuleType_Definition_Alert, traits ...string) *minderv1.RuleType {
		proj := "00000000-0000-0000-0000-000000000000"
		return &minderv1.RuleType{
			Name:    "pr_test_rule",
			Context: &minderv1.Context{Project: &proj},
			Def: &minderv1.RuleType_Definition{
				InEntity:       "pull_request",
				ProviderTraits: traits,
				RuleSchema:     &structpb.Struct{},
				Ingest: &minderv1.RuleType_Definition_Ingest{
					Type: "diff",
					Diff: &minderv1.DiffType{Type: minderv1.DiffTypeFull},
				},
				Eval: &minderv1.RuleType_Definition_Eval{
					Type: "rego",
					Rego: &minderv1.RuleType_Definition_Eval_Rego{
						Type: regoType,
						Def:  regoDef,
					},
				},
				Alert: alertCfg,
			},
		}
	}

	denyRego := "package minder\nimport rego.v1\ndefault allow := false\n"
	allowRego := "package minder\nimport rego.v1\ndefault allow := true\n"
	skipRego := "package minder\nimport rego.v1\nskip := true\ndefault allow := false\n"
	prCommentAlert := &minderv1.RuleType_Definition_Alert{
		Type: "pull_request_comment",
		PullRequestComment: &minderv1.RuleType_Definition_Alert_AlertTypePRComment{
			ReviewMessage: "test review message",
		},
	}
	filesResp := &MockResponse{StatusCode: http.StatusOK, Body: "[]"}

	runEval := func(t *testing.T, rt *minderv1.RuleType, mockHTTP *starlark.Dict, extraKwargs ...starlark.Tuple) (map[string]any, error) {
		t.Helper()
		tr := &testCaseRunner{
			ruleTypes: map[string]*minderv1.RuleType{rt.Name: rt},
			usedRules: make(map[string]struct{}),
		}
		kwargs := []starlark.Tuple{
			{starlark.String("rule"), starlark.String(rt.Name)},
			{starlark.String("entity"), prEntityDict()},
			{starlark.String("mock_http"), mockHTTP},
		}
		kwargs = append(kwargs, extraKwargs...)
		val, err := tr.builtinEval(&starlark.Thread{Name: t.Name()}, starlark.NewBuiltin("eval", tr.builtinEval), nil, kwargs)
		if err != nil {
			return nil, err
		}
		dict, ok := val.(*starlark.Dict)
		require.True(t, ok, "expected *starlark.Dict, got %T", val)
		return dictToGoMap(dict)
	}

	t.Run("alert omitted or off preserves return structure", func(t *testing.T) {
		t.Parallel()
		for _, extra := range [][]starlark.Tuple{nil, {{starlark.String("alert"), starlark.String("off")}}} {
			mockHTTP := starlark.NewDict(1)
			require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))

			got, err := runEval(t, newPRRule("deny-by-default", denyRego, prCommentAlert), mockHTTP, extra...)
			require.NoError(t, err)
			assert.Equal(t, "fail", got["status"])
			assert.NotContains(t, got, "alert")
			assert.NotContains(t, got, "requests")
		}
	})

	t.Run("failed evaluation with alert on invokes action and returns metadata and requests", func(t *testing.T) {
		t.Parallel()
		mockHTTP := starlark.NewDict(3)
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/reviews"),
			&MockResponse{StatusCode: http.StatusOK, Body: "[]"}))
		require.NoError(t, mockHTTP.SetKey(starlark.String("POST /repos/owner/repo/pulls/7/reviews"),
			&MockResponse{StatusCode: http.StatusCreated, Body: `{"id":42,"html_url":"https://github.com/owner/repo/pull/7#pullrequestreview-42"}`}))

		got, err := runEval(t, newPRRule("deny-by-default", denyRego, prCommentAlert), mockHTTP,
			starlark.Tuple{starlark.String("alert"), starlark.String("on")})
		require.NoError(t, err)
		assert.Equal(t, "fail", got["status"])

		alertMap, ok := got["alert"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "on", alertMap["mode"])
		assert.Equal(t, "on", alertMap["status"])

		meta, ok := alertMap["metadata"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "42", meta["review_id"])
		assert.Equal(t, "https://github.com/owner/repo/pull/7#pullrequestreview-42", meta["pull_request_url"])

		reqs, ok := got["requests"].([]any)
		require.True(t, ok)
		require.Len(t, reqs, 3)
		postReq := reqs[2].(map[string]any)
		assert.Equal(t, http.MethodPost, postReq["method"])
		assert.Equal(t, "/repos/owner/repo/pulls/7/reviews", postReq["path"])
		assert.Contains(t, postReq["body"], "test review message")
	})

	t.Run("unexpected evaluation error with alert on invokes action", func(t *testing.T) {
		t.Parallel()
		mockHTTP := starlark.NewDict(3)
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), &MockResponse{
			StatusCode: http.StatusInternalServerError,
			Body:       `{"message":"boom"}`,
		}))
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/reviews"),
			&MockResponse{StatusCode: http.StatusOK, Body: "[]"}))
		require.NoError(t, mockHTTP.SetKey(starlark.String("POST /repos/owner/repo/pulls/7/reviews"),
			&MockResponse{StatusCode: http.StatusCreated, Body: `{"id":42,"html_url":"https://github.com/owner/repo/pull/7#pullrequestreview-42"}`}))

		got, err := runEval(t, newPRRule("deny-by-default", denyRego, prCommentAlert), mockHTTP,
			starlark.Tuple{starlark.String("alert"), starlark.String("on")})
		require.NoError(t, err)
		assert.Equal(t, "error", got["status"])

		alertMap, ok := got["alert"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "on", alertMap["mode"])
		assert.Equal(t, "on", alertMap["status"])

		meta, ok := alertMap["metadata"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "42", meta["review_id"])

		reqs, ok := got["requests"].([]any)
		require.True(t, ok)
		require.Len(t, reqs, 3)
		postReq := reqs[2].(map[string]any)
		assert.Equal(t, http.MethodPost, postReq["method"])
		assert.Equal(t, "/repos/owner/repo/pulls/7/reviews", postReq["path"])
		assert.Contains(t, postReq["body"], "test review message")
	})

	t.Run("passing evaluation with alert on turns alert off and dismisses existing review", func(t *testing.T) {
		t.Parallel()
		t.Run("no existing review", func(t *testing.T) {
			t.Parallel()
			mockHTTP := starlark.NewDict(2)
			require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))
			require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/reviews"),
				&MockResponse{StatusCode: http.StatusOK, Body: "[]"}))

			got, err := runEval(t, newPRRule("deny-by-default", allowRego, prCommentAlert), mockHTTP,
				starlark.Tuple{starlark.String("alert"), starlark.String("on")})
			require.NoError(t, err)
			assert.Equal(t, "pass", got["status"])
			assert.Equal(t, map[string]any{"mode": "on", "status": "off", "metadata": nil}, got["alert"])
			reqs, ok := got["requests"].([]any)
			require.True(t, ok)
			require.Len(t, reqs, 2)
			assert.Equal(t, "/repos/owner/repo/pulls/7/reviews", reqs[1].(map[string]any)["path"])
		})

		t.Run("existing review dismissed", func(t *testing.T) {
			t.Parallel()
			mockHTTP := starlark.NewDict(4)
			require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))
			require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/reviews"), &MockResponse{
				StatusCode: http.StatusOK,
				Body: `[{"id": 99, "state": "COMMENTED", "user": {"id": 42},
					"body": "old\n\n<!-- minder-rule: pr_test_rule -->"}]`,
			}))
			require.NoError(t, mockHTTP.SetKey(starlark.String("GET /user"),
				&MockResponse{StatusCode: http.StatusOK, Body: `{"id": 42}`}))
			require.NoError(t, mockHTTP.SetKey(starlark.String("PUT /repos/owner/repo/pulls/7/reviews/99/dismissals"), &MockResponse{
				StatusCode: http.StatusOK,
				Body:       `{"id": 99, "state": "DISMISSED"}`,
			}))

			got, err := runEval(t, newPRRule("deny-by-default", allowRego, prCommentAlert), mockHTTP,
				starlark.Tuple{starlark.String("alert"), starlark.String("on")})
			require.NoError(t, err)
			assert.Equal(t, "pass", got["status"])
			assert.Equal(t, map[string]any{"mode": "on", "status": "off", "metadata": nil}, got["alert"])
			reqs, ok := got["requests"].([]any)
			require.True(t, ok)
			require.Len(t, reqs, 4)
			dismissReq := reqs[3].(map[string]any)
			assert.Equal(t, http.MethodPut, dismissReq["method"])
			assert.Equal(t, "/repos/owner/repo/pulls/7/reviews/99/dismissals", dismissReq["path"])
			var dismissBody map[string]any
			require.NoError(t, json.Unmarshal([]byte(dismissReq["body"].(string)), &dismissBody))
			assert.Equal(t, "Dismissed due to alert being turned off", dismissBody["message"])
		})
	})

	t.Run("skipped evaluations skip alert", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name       string
			rego       string
			wantStatus string
			wantReqs   int
			traits     []string
			extra      []starlark.Tuple
		}{
			{name: "ErrEvaluationSkipped", rego: skipRego, wantStatus: "skip", wantReqs: 1},
			{
				name:       "provider trait mismatch",
				rego:       denyRego,
				wantStatus: "skip",
				wantReqs:   0,
				traits:     []string{"github"},
				extra: []starlark.Tuple{
					{starlark.String("provider_traits_present"), starlark.NewList([]starlark.Value{starlark.String("git")})},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				mockHTTP := starlark.NewDict(1)
				require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))

				args := append([]starlark.Tuple{{starlark.String("alert"), starlark.String("on")}}, tc.extra...)
				got, err := runEval(t, newPRRule("deny-by-default", tc.rego, prCommentAlert, tc.traits...), mockHTTP, args...)
				require.NoError(t, err)
				assert.Equal(t, tc.wantStatus, got["status"])
				assert.Equal(t, map[string]any{"mode": "on", "status": "skipped", "metadata": nil}, got["alert"])
				reqs, ok := got["requests"].([]any)
				require.True(t, ok)
				assert.Len(t, reqs, tc.wantReqs)
			})
		}
	})

	t.Run("ErrEvaluationSkipSilently skips alert", func(t *testing.T) {
		t.Parallel()
		proj := "00000000-0000-0000-0000-000000000000"
		rt := &minderv1.RuleType{
			Name:    "pr_builtin_skip",
			Context: &minderv1.Context{Project: &proj},
			Def: &minderv1.RuleType_Definition{
				InEntity:   "pull_request",
				RuleSchema: &structpb.Struct{},
				Ingest:     &minderv1.RuleType_Definition_Ingest{Type: "builtin", Builtin: &minderv1.BuiltinType{Method: "Passthrough"}},
				Eval:       &minderv1.RuleType_Definition_Eval{Type: "rego", Rego: &minderv1.RuleType_Definition_Eval_Rego{Type: "deny-by-default", Def: denyRego}},
				Alert:      prCommentAlert,
			},
		}
		paramsDict := starlark.NewDict(1)
		_ = paramsDict.SetKey(starlark.String("repo_owner"), starlark.String("other-owner"))

		got, err := runEval(t, rt, starlark.NewDict(0),
			starlark.Tuple{starlark.String("params"), paramsDict},
			starlark.Tuple{starlark.String("alert"), starlark.String("on")})
		require.NoError(t, err)
		assert.Equal(t, "skip", got["status"])
		assert.Equal(t, map[string]any{"mode": "on", "status": "skipped", "metadata": nil}, got["alert"])
		reqs, ok := got["requests"].([]any)
		require.True(t, ok)
		assert.Empty(t, reqs)
	})

	t.Run("dry_run executes dry-run path without review HTTP requests", func(t *testing.T) {
		t.Parallel()
		mockHTTP := starlark.NewDict(1)
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))

		got, err := runEval(t, newPRRule("deny-by-default", denyRego, prCommentAlert), mockHTTP,
			starlark.Tuple{starlark.String("alert"), starlark.String("dry_run")})
		require.NoError(t, err)
		assert.Equal(t, "fail", got["status"])
		assert.Equal(t, map[string]any{"mode": "dry_run", "status": "on", "metadata": nil}, got["alert"])
		reqs, ok := got["requests"].([]any)
		require.True(t, ok)
		require.Len(t, reqs, 1)
	})

	t.Run("rule without alert configuration skips alert", func(t *testing.T) {
		t.Parallel()
		mockHTTP := starlark.NewDict(1)
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))

		got, err := runEval(t, newPRRule("deny-by-default", denyRego, nil), mockHTTP,
			starlark.Tuple{starlark.String("alert"), starlark.String("on")})
		require.NoError(t, err)
		assert.Equal(t, "fail", got["status"])
		assert.Equal(t, map[string]any{"mode": "on", "status": "skipped", "metadata": nil}, got["alert"])
		reqs, ok := got["requests"].([]any)
		require.True(t, ok)
		require.Len(t, reqs, 1)
	})

	t.Run("failed alert action returns error status and preserves eval result and requests", func(t *testing.T) {
		t.Parallel()
		mockHTTP := starlark.NewDict(3)
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/reviews"),
			&MockResponse{StatusCode: http.StatusOK, Body: "[]"}))
		require.NoError(t, mockHTTP.SetKey(starlark.String("POST /repos/owner/repo/pulls/7/reviews"),
			&MockResponse{StatusCode: http.StatusInternalServerError, Body: `{"message":"boom"}`}))

		got, err := runEval(t, newPRRule("deny-by-default", denyRego, prCommentAlert), mockHTTP,
			starlark.Tuple{starlark.String("alert"), starlark.String("on")})
		require.NoError(t, err)
		assert.Equal(t, "fail", got["status"])
		assert.Equal(t, "evaluation failure: denied", got["message"])
		assert.Contains(t, got, "details")

		alertMap, ok := got["alert"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "on", alertMap["mode"])
		assert.Equal(t, "error", alertMap["status"])
		assert.Nil(t, alertMap["metadata"])
		assert.Contains(t, alertMap["message"], "error creating PR review")
		assert.Contains(t, alertMap["message"], "500")

		reqs, ok := got["requests"].([]any)
		require.True(t, ok)
		require.Len(t, reqs, 3)
		assert.Equal(t, http.MethodGet, reqs[0].(map[string]any)["method"])
		assert.Equal(t, "/repos/owner/repo/pulls/7/files", reqs[0].(map[string]any)["path"])
		assert.Equal(t, http.MethodGet, reqs[1].(map[string]any)["method"])
		assert.Equal(t, "/repos/owner/repo/pulls/7/reviews", reqs[1].(map[string]any)["path"])
		assert.Equal(t, http.MethodPost, reqs[2].(map[string]any)["method"])
		assert.Equal(t, "/repos/owner/repo/pulls/7/reviews", reqs[2].(map[string]any)["path"])
	})

	t.Run("alert construction error returns Go error", func(t *testing.T) {
		t.Parallel()
		mockHTTP := starlark.NewDict(1)
		require.NoError(t, mockHTTP.SetKey(starlark.String("GET /repos/owner/repo/pulls/7/files"), filesResp))

		badAlert := &minderv1.RuleType_Definition_Alert{Type: "unknown_alert"}
		_, err := runEval(t, newPRRule("deny-by-default", denyRego, badAlert), mockHTTP,
			starlark.Tuple{starlark.String("alert"), starlark.String("on")})
		require.ErrorContains(t, err, "create alert action")
		require.ErrorContains(t, err, "unknown alert type")
	})
}

func TestBuiltinEval_RegoVersion(t *testing.T) {
	t.Parallel()

	const ruleType = `version: v1
type: rule-type
name: version_rule
context:
  project: 00000000-0000-0000-0000-000000000000
def:
  in_entity: repository
  rule_schema: {}
  ingest:
    type: rest
    rest:
      endpoint: /status
      parse: json
  eval:
    type: rego
    rego:
      type: deny-by-default
      def: |
        package minder
`
	const test = `def test_version():
    for ok, status in [("true", "pass"), ("false", "fail")]:
        res = eval(
            rule="version_rule",
            entity={"owner": "o", "name": "r"},
            mock_http={"/status": body('{"ok": ' + ok + '}')},
        )
        assert.eq(res["status"], status)
`
	for name, policy := range map[string]string{
		"V1 without import": "        default allow := false\n        allow if input.ingested.ok\n",
		"V0 only":           "        default allow = false\n        allow { input.ingested.ok }\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "version_rule.yaml"), []byte(ruleType+policy), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "version_test.star"), []byte(test), 0o600))

			runs, err := NewRunner().RunPaths([]string{dir})
			require.NoError(t, err)
			require.Len(t, runs, 1)
			require.Len(t, runs[0].Results, 1)
			require.Empty(t, runs[0].Results[0].Failures)
			require.Empty(t, runs[0].Results[0].Errors)
		})
	}
}
