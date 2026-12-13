// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.starlark.net/starlark"
	"google.golang.org/protobuf/testing/protocmp"

	"github.com/mindersec/minder/internal/engine/eval/templates"
	pbinternal "github.com/mindersec/minder/internal/proto"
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

func TestBuiltinEval_InvalidIngestedArg(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	tr := &testCaseRunner{}

	badIngested := starlark.NewDict(1)
	_ = badIngested.SetKey(starlark.MakeInt(42), starlark.String("v"))

	_, err := tr.builtinEval(thread, starlark.NewBuiltin("eval", tr.builtinEval),
		starlark.Tuple{starlark.String("rule_name")},
		[]starlark.Tuple{{starlark.String("ingested"), badIngested}},
	)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "invalid ingested argument") {
		t.Errorf("unexpected error: %v", err)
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
