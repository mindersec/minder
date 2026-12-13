// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/protobom/protobom/pkg/sbom"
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

func newTestDepsRuleType() *minderv1.RuleType {
	return &minderv1.RuleType{
		Name: "pr_deps_rule",
		Context: &minderv1.Context{
			Provider: new("github"),
			Project:  new("00000000-0000-0000-0000-000000000000"),
		},
		Def: &minderv1.RuleType_Definition{
			InEntity: "pull_request",
			Ingest: &minderv1.RuleType_Definition_Ingest{
				Type: "deps",
				Deps: &minderv1.DepsType{},
			},
			RuleSchema: &structpb.Struct{},
			Eval: &minderv1.RuleType_Definition_Eval{
				Type: "rego",
				Rego: &minderv1.RuleType_Definition_Eval_Rego{
					Type: "deny-by-default",
					Def: `package minder
import rego.v1
default allow := false
allow if {
  count(object.get(input.ingested.node_list, "nodes", [])) == 0
}`,
				},
			},
		},
	}
}

func makeStarlarkDict(t *testing.T, entries map[string]starlark.Value) *starlark.Dict {
	t.Helper()
	d := starlark.NewDict(len(entries))
	for k, v := range entries {
		if err := d.SetKey(starlark.String(k), v); err != nil {
			t.Fatalf("SetKey(%q): %v", k, err)
		}
	}
	return d
}

func TestBuiltinEval_InvalidIngestedArg(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	depsRule := newTestDepsRuleType()

	tests := []struct {
		name    string
		kwargs  func(t *testing.T) []starlark.Tuple
		wantErr string
	}{
		{
			name: "non-string key in ingested dict",
			kwargs: func(t *testing.T) []starlark.Tuple {
				bad := starlark.NewDict(1)
				if err := bad.SetKey(starlark.MakeInt(42), starlark.String("v")); err != nil {
					t.Fatalf("SetKey: %v", err)
				}
				return []starlark.Tuple{{starlark.String("ingested"), bad}}
			},
			wantErr: "invalid ingested argument",
		},
		{
			name: "ingested and mock_fs are mutually exclusive",
			kwargs: func(t *testing.T) []starlark.Tuple {
				return []starlark.Tuple{
					{starlark.String("ingested"), makeStarlarkDict(t, nil)},
					{starlark.String("mock_fs"), makeStarlarkDict(t, nil)},
				}
			},
			wantErr: "ingested and mock_fs are mutually exclusive",
		},
		{
			name: "typo in top-level node_list key",
			kwargs: func(t *testing.T) []starlark.Tuple {
				return []starlark.Tuple{
					{starlark.String("ingested"), makeStarlarkDict(t, map[string]starlark.Value{
						"nodelist": makeStarlarkDict(t, map[string]starlark.Value{
							"nodes": starlark.NewList(nil),
						}),
					})},
				}
			},
			wantErr: `unknown field "nodelist"`,
		},
		{
			name: "unknown field in node_list node",
			kwargs: func(t *testing.T) []starlark.Tuple {
				badNode := makeStarlarkDict(t, map[string]starlark.Value{
					"name":    starlark.String("lodash"),
					"versoin": starlark.String("4.17.4"),
				})
				return []starlark.Tuple{
					{starlark.String("ingested"), makeStarlarkDict(t, map[string]starlark.Value{
						"node_list": makeStarlarkDict(t, map[string]starlark.Value{
							"nodes": starlark.NewList([]starlark.Value{badNode}),
						}),
					})},
				}
			},
			wantErr: "invalid ingested node_list for deps rule",
		},
		{
			name: "null node_list",
			kwargs: func(t *testing.T) []starlark.Tuple {
				return []starlark.Tuple{
					{starlark.String("ingested"), makeStarlarkDict(t, map[string]starlark.Value{
						"node_list": starlark.None,
					})},
				}
			},
			wantErr: "invalid ingested node_list",
		},
		{
			name: "non-object node_list",
			kwargs: func(t *testing.T) []starlark.Tuple {
				return []starlark.Tuple{
					{starlark.String("ingested"), makeStarlarkDict(t, map[string]starlark.Value{
						"node_list": starlark.NewList(nil),
					})},
				}
			},
			wantErr: "invalid ingested node_list for deps rule",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tr := &testCaseRunner{
				ruleTypes: map[string]*minderv1.RuleType{
					"pr_deps_rule": depsRule,
				},
				usedRules: make(map[string]struct{}),
			}
			_, err := tr.builtinEval(thread, starlark.NewBuiltin("eval", tr.builtinEval),
				starlark.Tuple{starlark.String("pr_deps_rule")},
				tt.kwargs(t),
			)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain expected string %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestBuiltinEval_ValidDepsIngested(t *testing.T) {
	t.Parallel()

	depsRule := newTestDepsRuleType()

	// Verify validateIngestedData produces a typed *sbom.NodeList.
	validated, err := validateIngestedData(depsRule, map[string]any{
		"node_list": map[string]any{
			"nodes": []any{
				map[string]any{
					"id":      "pkg:npm/lodash@4.17.4",
					"name":    "lodash",
					"version": "4.17.4",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("validateIngestedData() unexpected error: %v", err)
	}
	wantNodeList := &sbom.NodeList{
		Nodes: []*sbom.Node{
			{
				Id:      "pkg:npm/lodash@4.17.4",
				Name:    "lodash",
				Version: "4.17.4",
			},
		},
	}
	gotNodeList, ok := validated["node_list"].(*sbom.NodeList)
	if !ok {
		t.Fatalf("expected *sbom.NodeList, got %T", validated["node_list"])
	}
	if diff := cmp.Diff(wantNodeList, gotNodeList, protocmp.Transform()); diff != "" {
		t.Fatalf("node_list mismatch (-want +got):\n%s", diff)
	}

	// Verify end-to-end builtinEval with valid deps ingested= data.
	thread := &starlark.Thread{Name: "test"}
	tr := &testCaseRunner{
		ruleTypes: map[string]*minderv1.RuleType{
			"pr_deps_rule": depsRule,
		},
		usedRules: make(map[string]struct{}),
	}
	entity := makeStarlarkDict(t, map[string]starlark.Value{
		"number":     starlark.MakeInt(1),
		"repo_owner": starlark.String("test"),
		"repo_name":  starlark.String("repo"),
	})
	ingested := makeStarlarkDict(t, map[string]starlark.Value{
		"node_list": makeStarlarkDict(t, map[string]starlark.Value{
			"nodes": starlark.NewList(nil),
		}),
	})

	val, err := tr.builtinEval(thread, starlark.NewBuiltin("eval", tr.builtinEval),
		starlark.Tuple{starlark.String("pr_deps_rule")},
		[]starlark.Tuple{
			{starlark.String("entity"), entity},
			{starlark.String("ingested"), ingested},
		},
	)
	if err != nil {
		t.Fatalf("builtinEval() unexpected error: %v", err)
	}
	resDict, ok := val.(*starlark.Dict)
	if !ok {
		t.Fatalf("expected *starlark.Dict, got %T", val)
	}
	resMap, err := dictToGoMap(resDict)
	if err != nil {
		t.Fatalf("dictToGoMap: %v", err)
	}
	if resMap["status"] != "pass" {
		t.Errorf("expected status pass, got %v (message=%v)", resMap["status"], resMap["message"])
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
