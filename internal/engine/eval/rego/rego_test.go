// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rego_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/engine/options"
	"github.com/mindersec/minder/internal/util/ptr"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	v1datasources "github.com/mindersec/minder/pkg/datasources/v1"
	v1mockds "github.com/mindersec/minder/pkg/datasources/v1/mock"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

func TestEvalNoDef(t *testing.T) {
	t.Parallel()

	_, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
		},
	)

	assert.ErrorContains(t, err, "could not parse rego config:")
}

func TestEvalDefEmpty(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def:  ` `,
		},
	)

	require.NoError(t, err, "expected successful creation of evaluator")

	emptyPol := map[string]any{}
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorContains(t, err, "rego_parse_error: empty module")
}

func TestEvalDefWrongPackage(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def:  "package badday\n\nallow := true",
		},
	)

	require.NoError(t, err, "expected successful creation of evaluator")

	emptyPol := map[string]any{}
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorContains(t, err, "evaluation failure: no results from Rego eval")
}

func TestEvalDefNoOutput(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def:  "package minder\n#Does not define allow",
		},
	)

	require.NoError(t, err, "expected successful creation of evaluator")

	emptyPol := map[string]any{}
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorContains(t, err, "evaluation failure: unable to get allow result")
}

// Evaluates a simple query against a simple profile
// In this case, the profile is a simple "allow" rule.
// The given profile map is empty since all the profile
// needed in ths test case is contained in the rego
// definition.
func TestEvaluatorDenyByDefaultEvalSimple(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.data == "foo"
}

message := "By the pricking of my thumbs..."
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Matches
	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "foo",
		},
	})
	assert.NoError(t, err, "could not evaluate")
	assert.Equal(t, &interfaces.EvaluationResult{}, res)

	// Doesn't match
	res, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
	assert.Equal(t, &interfaces.EvaluationResult{
		Output: "By the pricking of my thumbs...",
	}, res)
}

func TestEvaluatorDenyByDefaultEvalWrongType(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

allow := "false"
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
	assert.ErrorContains(t, err, "evaluation failure: allow result is not a bool")
}

func TestEvaluatorDenyByDefaultSkip(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.data == "foo"
}

skip := true
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Doesn't match
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationSkipped, "should have been skipped, %+v", err)
}

func TestEvaluatorDenyByDefaultSkipWrongType(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

allow := true

skip := "true"
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}
	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorContains(t, err, "evaluation failure: skip result is not a bool")
	assert.Nil(t, res)
}

func TestEvaluatorDenyByDefaultJSONOutput(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type:            rego.DenyByDefaultEvaluationType.String(),
			ViolationFormat: ptr.Ptr(rego.OutputJSON.String()),
			Def: `package minder

import rego.v1

allow := false

message := "always fail"
output := [1, 2, 3]
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}
	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "expected evaulation failed, got %+v", err)
	assert.ErrorContains(t, err, "evaluation failure: denied")
	assert.Equal(t, err.(*engerrors.EvaluationError).Details(), "always fail")
	assert.Equal(t, &interfaces.EvaluationResult{
		Output: []any{json.Number("1"), json.Number("2"), json.Number("3")},
	}, res)
}

func TestEvaluatorDenyByDefaultJSONOutputFromMessage(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			// ViolationFormat is not used for deny_by_default
			ViolationFormat: ptr.Ptr(rego.OutputJSON.String()),
			Def: `package minder

import rego.v1

allow := false

message := "[1, 2, 3]"
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}
	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "expected evaulation failed, got %+v", err)
	assert.Equal(t, &interfaces.EvaluationResult{
		// Output is just a string when promoted from message.
		Output: "[1, 2, 3]",
	}, res)
}

func TestEvaluatorDenyByConstraintsEvalSimple(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains {"msg": msg} if {
	input.ingested.data != "foo"
	msg := "data did not contain foo"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Matches
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "foo",
		},
	})
	require.NoError(t, err)

	// Doesn't match
	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	assert.ErrorContains(t, err, "data did not contain foo")
	assert.Equal(t, []any{"data did not contain foo"}, res.Output)
}

func TestEvaluatorConstraintWithOutput(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

messages := ["one", "two"]
violations contains {"msg": msg} if {
	msg := messages[_]
}

output := {"messages_len": 2, "messages": messages}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "foo"},
	})

	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	assert.ErrorContains(t, err, "evaluation failure: Evaluation failures: \n - one\n - two")
	assert.Equal(t,
		map[string]any{"messages_len": json.Number("2"), "messages": []any{"one", "two"}},
		res.Output)
}

func TestEvaluatorDenyByConstraintsEvalMultiple(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains {"msg": msg} if {
	input.ingested.data == "foo"
	msg := "data should not contain foo"
}

violations contains {"msg": msg} if {
	input.ingested.datum == "bar"
	msg := "datum should not contain bar"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data":  "foo",
			"datum": "bar",
		},
	})
	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
	assert.ErrorContains(t, err, "- data should not contain foo\n")
	assert.ErrorContains(t, err, "- datum should not contain bar")
	assert.Equal(t, []any{"data should not contain foo", "datum should not contain bar"}, res.Output)
}

func TestEvaluatorConstraintWrongType(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations := {"msg": "I forgot the list"}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "foo"},
	})

	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	assert.ErrorContains(t, err, "evaluation failure: unable to get violations array, found map[string]interface {}")
}

func TestEvaluatorConstraintWrongTypeInArray(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains msg if {
	msg := "I forgot the list"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "foo"},
	})

	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	assert.ErrorContains(t, err, "wrong type for violation: string")
}

func TestEvaluatorConstraintWrongKeyInMap(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains {"problem": msg} if {
	msg := "this is the wrong key!"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "foo"},
	})

	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	assert.ErrorContains(t, err, "missing msg in details")
}

func TestEvaluatorConstraintWrongTypeInObject(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains {"msg": msg} if {
	msg := {"detail": "this is the wrong key!"}
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "foo"},
	})

	assert.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	assert.ErrorContains(t, err, "msg is not a string")
}

// Evaluates a simple query against a simple profile
// In this case, the profile is a simple "allow" rule.
// The given profile map has a value for the "data" key
// which is used in the rego definition. The ingested
// data has to match the profile data.
func TestDenyByDefaultEvaluationWithProfile(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	input.profile.data == input.ingested.data
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	pol := map[string]any{
		"data": "foo",
	}

	// Matches
	_, err = e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "foo",
		},
	})
	require.NoError(t, err, "could not evaluate")

	// Doesn't match
	_, err = e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
}

func TestConstrainedEvaluationWithProfile(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains {"msg": msg} if {
	input.profile.data != input.ingested.data
	msg := sprintf("data did not match profile: %s", [input.profile.data])
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	pol := map[string]any{
		"data": "foo",
	}

	// Matches
	_, err = e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "foo",
		},
	})
	require.NoError(t, err, "could not evaluate")

	// Doesn't match
	res, err := e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
	assert.ErrorContains(t, err, "data did not match profile: foo", "should have failed the evaluation")
	assert.Equal(t, []any{"data did not match profile: foo"}, res.Output)
}

const (
	jsonPolicyDef = `package minder

import rego.v1

violations contains {"msg": msg} if {
	expected_set := {x | x := input.profile.data[_]}
	input_set := {x | x := input.ingested.data[_]}

	intersection := expected_set & input_set
	not count(intersection) == count(input.ingested.data)

	difference := [x | x := input.ingested.data[_]; not intersection[x]]

	msg = format_message(difference, input.output_format)
}

format_message(difference, format) := msg if {
	format == "json"
	json_body := {"actions_not_allowed": difference}
	msg := json.marshal(json_body)
}

format_message(difference, format) := msg if {
	not format == "json"
	msg := sprintf("extra actions found in workflows but not allowed in the profile: %v", [difference])
}
`
)

func TestConstraintsJSONOutput(t *testing.T) {
	t.Parallel()

	violationFormat := rego.OutputJSON.String()
	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type:            rego.ConstraintsEvaluationType.String(),
			ViolationFormat: &violationFormat,
			Def:             jsonPolicyDef,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	pol := map[string]any{
		"data": []string{"foo", "bar"},
	}

	evalResult, err := e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": []string{"foo", "bar", "baz"},
		},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")

	// check that the error payload msg is JSON in the expected format
	errmsg := dbadapter.ErrorAsEvalDetails(err)
	var errDetails []struct {
		ActionsNotAllowed []string `json:"actions_not_allowed"`
	}
	err = json.Unmarshal([]byte(errmsg), &errDetails)
	require.NoError(t, err, "could not unmarshal error JSON")
	assert.Len(t, errDetails, 1, "should have one result")
	assert.Contains(t, errDetails[0].ActionsNotAllowed, "baz", "should have baz in the result")

	// check that result is a list with a single element
	outputList, ok := evalResult.Output.([]any)
	require.True(t, ok, "evaluation result output should be a list, got %+T", evalResult.Output)

	assert.Len(t, outputList, 1, "evaluation result should have one element")

	assert.Contains(t, outputList[0], "actions_not_allowed", "evaluation result should contain actions_not_allowed key")
	assert.Contains(t, outputList[0].(map[string]any)["actions_not_allowed"], "baz", "evaluation result should contain baz")
}

func TestConstraintsJSONFalback(t *testing.T) {
	t.Parallel()

	violationFormat := rego.OutputJSON.String()
	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type:            rego.ConstraintsEvaluationType.String(),
			ViolationFormat: &violationFormat,
			Def: `package minder

import rego.v1

violations contains {"msg": msg} if {
	input.profile.data != input.ingested.data
	msg := sprintf("data did not match profile: %s", [input.profile.data])
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	pol := map[string]any{
		"data": "foo",
	}

	evalResult, err := e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")

	// check that the error payload msg is JSON in the expected format
	errmsg := dbadapter.ErrorAsEvalDetails(err)
	var errDetails []struct {
		Msg string `json:"msg"`
	}
	err = json.Unmarshal([]byte(errmsg), &errDetails)
	require.NoError(t, err, "could not unmarshal error JSON")
	assert.Len(t, errDetails, 1, "error details should have one element")

	// check that result is a list with a single element
	assert.Len(t, evalResult.Output, 1, "evaluation result should have one element")
	assert.Equal(t, []any{map[string]any{"msg": "data did not match profile: foo"}}, evalResult.Output)
}

func TestOutputTypePassedIntoRule(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def:  jsonPolicyDef,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	pol := map[string]any{
		"data": []string{"one", "two"},
	}

	res, err := e.Eval(context.Background(), pol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": []string{"two", "three"},
		},
	})
	require.Error(t, err, "should have failed the evaluation")
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")

	errmsg := dbadapter.ErrorAsEvalDetails(err)
	assert.Contains(t, errmsg, "extra actions found in workflows but not allowed in the profile", "should have the expected error message")
	assert.Contains(t, errmsg, "three", "should have the expected content")
	assert.Equal(t, []any{`extra actions found in workflows but not allowed in the profile: ["three"]`}, res.Output)
}

func TestCantCreateEvaluatorWithInvalidConfig(t *testing.T) {
	t.Parallel()

	t.Run("nil", func(t *testing.T) {
		t.Parallel()

		_, err := rego.NewRegoEvaluator(nil)
		require.Error(t, err, "should have failed to create evaluator")
	})

	t.Run("empty", func(t *testing.T) {
		t.Parallel()

		_, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{})
		require.Error(t, err, "should have failed to create evaluator")
	})

	t.Run("invalid type", func(t *testing.T) {
		t.Parallel()

		_, err := rego.NewRegoEvaluator(
			&minderv1.RuleType_Definition_Eval_Rego{
				Type: "invalid",
			},
		)
		require.Error(t, err, "should have failed to create evaluator")
	})

	t.Run("invalid violation format", func(t *testing.T) {
		t.Parallel()

		_, err := rego.NewRegoEvaluator(
			&minderv1.RuleType_Definition_Eval_Rego{
				Type:            rego.ConstraintsEvaluationType.String(),
				Def:             "package minder\nimport rego.v1\nviolations := set()",
				ViolationFormat: ptr.Ptr("yaml"),
			},
		)
		require.ErrorContains(t, err, `unknown violation format "yaml"`)
		require.ErrorContains(t, err, `"text"`)
		require.ErrorContains(t, err, `"json"`)
	})

	t.Run("empty violation format", func(t *testing.T) {
		t.Parallel()

		_, err := rego.NewRegoEvaluator(
			&minderv1.RuleType_Definition_Eval_Rego{
				Type:            rego.ConstraintsEvaluationType.String(),
				Def:             "package minder\nimport rego.v1\nviolations := set()",
				ViolationFormat: ptr.Ptr(""),
			},
		)
		require.ErrorContains(t, err, `unknown violation format ""`)
		require.ErrorContains(t, err, `"text"`)
		require.ErrorContains(t, err, `"json"`)
	})

	t.Run("deny-by-default ignores unsupported violation format", func(t *testing.T) {
		t.Parallel()

		_, err := rego.NewRegoEvaluator(
			&minderv1.RuleType_Definition_Eval_Rego{
				Type:            rego.DenyByDefaultEvaluationType.String(),
				Def:             "package minder\nimport rego.v1\ndefault allow := false",
				ViolationFormat: ptr.Ptr("yaml"),
			},
		)
		require.NoError(t, err)
	})
}

// This test case reflects the scenario where the user provided
// a rego profile definition that has a syntax error.
func TestCantEvaluateWithInvalidProfile(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `
package minder

import rego.v1

violations contains {"msg": msg} if {`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	_, err = e.Eval(context.Background(), map[string]any{}, nil, nil,
		&interfaces.Ingested{Object: map[string]any{}})
	assert.Error(t, err, "should have failed to evaluate")
}

func TestCantEvaluateWithCompilerError(t *testing.T) {
	t.Parallel()

	// This profile is using a variable that is restricted
	// in OPA's strict mode.
	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `
package minder

import rego.v1

violations contains {"msg": msg} if {
	input := 12345
	msg := "data did not contain foo"
}`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	_, err = e.Eval(context.Background(), map[string]any{}, nil, nil,
		&interfaces.Ingested{Object: map[string]any{}})
	assert.Error(t, err, "should have failed to evaluate")
	assert.ErrorContains(t, err, "rego_compile_error: variables must not shadow input (use a different variable name)")
}

func TestCustomDatasourceRegister(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)

	fds := v1mockds.NewMockDataSource(ctrl)
	fdsf := v1mockds.NewMockDataSourceFuncDef(ctrl)

	fds.EXPECT().GetFuncs().Return(map[v1datasources.DataSourceFuncKey]v1datasources.DataSourceFuncDef{
		"source": fdsf,
	}).AnyTimes()

	fdsf.EXPECT().ValidateArgs(gomock.Any()).Return(nil).AnyTimes()

	fdsr := v1datasources.NewDataSourceRegistry()

	err := fdsr.RegisterDataSource("fake", fds)
	require.NoError(t, err, "could not register data source")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	minder.datasource.fake.source({"datasourcetest": input.ingested.data}) == "foo"
}
`,
		},
		options.WithDataSources(fdsr),
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Matches
	fdsf.EXPECT().Call(gomock.Any(), gomock.Any(), gomock.Any()).Return("foo", nil)
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "foo",
		},
	})
	require.NoError(t, err, "could not evaluate")

	// Doesn't match
	fdsf.EXPECT().Call(gomock.Any(), gomock.Any(), gomock.Any()).Return("bar", nil)
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
}

func TestDenyByDefaultWithShortFailureMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		shortFailureMessage string
		regoDef             string
		expectedMessage     string
		expectedDetails     string
	}{
		{
			name:                "uses custom message when provided in rego",
			shortFailureMessage: "Repository does not meet security requirements",
			regoDef: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.secure == true
}

message := "Custom rego message: security check failed"
`,
			expectedMessage: "Custom rego message: security check failed",
			expectedDetails: "Custom rego message: security check failed",
		},
		{
			name:                "falls back to short_failure_message when no custom message",
			shortFailureMessage: "Repository does not meet security requirements",
			regoDef: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.secure == true
}
`,
			expectedMessage: "Repository does not meet security requirements",
			expectedDetails: "Repository does not meet security requirements",
		},
		{
			name:                "falls back to denied when neither message is provided",
			shortFailureMessage: "",
			regoDef: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.secure == true
}
`,
			expectedMessage: "denied",
			expectedDetails: "denied",
		},
		{
			name:                "empty custom message falls back to short_failure_message",
			shortFailureMessage: "Short failure message used",
			regoDef: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.secure == true
}

message := ""
`,
			expectedMessage: "Short failure message used",
			expectedDetails: "Short failure message used",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def:  tt.regoDef,
				},
				rego.WithShortFailureMessage(tt.shortFailureMessage),
			)
			require.NoError(t, err, "could not create evaluator")

			emptyPol := map[string]any{}

			// Test failure case - ingested data does not match
			res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
				Object: map[string]any{
					"secure": false,
				},
			})

			require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")

			// Check the error details
			evalErr, ok := err.(*engerrors.EvaluationError)
			require.True(t, ok, "error should be an EvaluationError")
			assert.Contains(t, evalErr.Details(), tt.expectedDetails, "error details should contain expected message")

			// Check the output matches the message
			assert.Equal(t, tt.expectedMessage, res.Output, "output should match expected message")
		})
	}
}

func TestDenyByDefaultShortFailureMessageOnlyAppliedToDenyByDefault(t *testing.T) {
	t.Parallel()

	// Test that WithShortFailureMessage is silently ignored for constraints evaluator
	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

violations contains {"msg": msg} if {
	input.ingested.data != "foo"
	msg := "data did not contain foo"
}
`,
		},
		rego.WithShortFailureMessage("This should be ignored"),
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	res, err := e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: map[string]any{
			"data": "bar",
		},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
	assert.ErrorContains(t, err, "data did not contain foo", "should use constraints message, not short_failure_message")
	assert.Equal(t, []any{"data did not contain foo"}, res.Output)
}

func TestDenyByDefaultShortFailureMessageWithEntityName(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	input.ingested.compliant == true
}
`,
		},
		rego.WithShortFailureMessage("Repository is not compliant"),
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Create a repository entity to test entity name inclusion
	repo := &minderv1.Repository{
		Owner: "testorg",
		Name:  "testrepo",
	}

	res, err := e.Eval(context.Background(), emptyPol, nil, repo, &interfaces.Ingested{
		Object: map[string]any{
			"compliant": false,
		},
	})

	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")

	evalErr, ok := err.(*engerrors.EvaluationError)
	require.True(t, ok, "error should be an EvaluationError")

	// Check that details include both the message and entity name
	details := evalErr.Details()
	assert.Contains(t, details, "Repository is not compliant", "details should contain short failure message")
	assert.Contains(t, details, "testorg/testrepo", "details should contain entity name")

	assert.Equal(t, "Repository is not compliant", res.Output, "output should be the short failure message")
}

// The rule's params are available to Rego as input.params, alongside the
// rule's def as input.profile.
func TestDenyByDefaultEvaluationWithParams(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	input.params.data == input.ingested.data
	input.profile.other == "def"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	pol := map[string]any{"other": "def"}
	params := map[string]any{"data": "foo"}

	// Matches
	_, err = e.Eval(context.Background(), pol, params, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "foo"},
	})
	require.NoError(t, err, "could not evaluate")

	// Doesn't match
	_, err = e.Eval(context.Background(), pol, params, nil, &interfaces.Ingested{
		Object: map[string]any{"data": "bar"},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "should have failed the evaluation")
}

// When no params are set, input.params is an empty object rather than null,
// so rules can fall back to defaults with object.get.
func TestEvaluationWithoutParamsUsesEmptyObject(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	object.get(input.params, "data", "fallback") == input.ingested.data
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	ingested := &interfaces.Ingested{Object: map[string]any{"data": "fallback"}}

	_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, ingested)
	require.NoError(t, err, "Eval with nil params should see an empty input.params")

	_, err = e.Eval(context.Background(), map[string]any{}, map[string]any{}, nil, ingested)
	require.NoError(t, err, "Eval with empty params should see an empty input.params")
}

func TestConstraintBuiltinErrors(t *testing.T) {
	t.Parallel()

	const rule = `package minder
violations[{"msg": "found"}] { parse_yaml(input.ingested).key }
`
	// Parallel calls on the same evaluator must not share built-in errors.
	e, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{
		Type: rego.ConstraintsEvaluationType.String(),
		Def:  rule,
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name        string
		input       string
		status      db.EvalStatusTypes
		wantResult  *interfaces.EvaluationResult
		wantDetails string
	}{
		{
			name: "true", input: "key: true", status: db.EvalStatusTypesFailure,
			wantResult:  &interfaces.EvaluationResult{Output: []any{"found"}},
			wantDetails: "found\n",
		},
		{
			name: "false", input: "key: false", status: db.EvalStatusTypesSuccess,
			wantResult: &interfaces.EvaluationResult{},
		},
		{
			name: "absent field", input: "{}", status: db.EvalStatusTypesSuccess,
			wantResult: &interfaces.EvaluationResult{},
		},
		{
			name: "malformed YAML", input: "key: [", status: db.EvalStatusTypesError,
			wantDetails: "Incomplete constraint evaluation\nminder.rego:2: built-in parse_yaml failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			result, err := e.Eval(t.Context(), nil, nil, &minderv1.Repository{}, &interfaces.Ingested{Object: tc.input})
			details := dbadapter.ErrorAsEvalDetails(err)
			require.Equal(t, tc.status, dbadapter.ErrorAsEvalStatus(err))
			require.Equal(t, tc.wantResult, result)
			require.Equal(t, tc.wantDetails, details)
		})
	}
}

func TestConstraintMixedResults(t *testing.T) {
	t.Parallel()

	const rule = `package minder
violations[{"msg": "missing"}] { true }
violations[{"msg": "key is true"}] { parse_yaml("key: [").key }`
	for _, format := range []rego.EvalOutputFormat{rego.OutputText, rego.OutputJSON} {
		t.Run(format.String(), func(t *testing.T) {
			t.Parallel()
			e, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{
				Type:            rego.ConstraintsEvaluationType.String(),
				Def:             rule,
				ViolationFormat: ptr.Ptr(format.String()),
			})
			require.NoError(t, err)
			result, err := e.Eval(t.Context(), nil, nil, nil, &interfaces.Ingested{})
			require.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
			details := dbadapter.ErrorAsEvalDetails(err)
			require.NotContains(t, details, "key is true")
			if format == rego.OutputJSON {
				var entries []map[string]string
				require.NoError(t, json.Unmarshal([]byte(details), &entries))
				require.Len(t, entries, 2)
				require.Equal(t, "missing", entries[0]["msg"])
				require.Contains(t, entries[1]["evaluation_error"], "parse_yaml")
				require.Equal(t, []any{map[string]any{"msg": "missing"}}, result.Output)
			} else {
				require.Contains(t, details, "missing")
				require.Contains(t, details, "parse_yaml")
				require.Equal(t, []any{"missing"}, result.Output)
			}
		})
	}
}

func TestConstraintBuiltinErrorsRegoV1(t *testing.T) {
	t.Parallel()

	const rule = `package minder
skip := input.profile.skip
violations contains {"msg": "yaml"} if { parse_yaml("key: [").key }
violations contains {"msg": "json"} if { json.unmarshal("{").key }`
	e, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{
		Type: rego.ConstraintsEvaluationType.String(),
		Def:  rule,
	}, rego.WithRegoVersion(rego.VersionFromString("v1")))
	require.NoError(t, err)
	_, err = e.Eval(t.Context(), map[string]any{"skip": true}, nil, nil, &interfaces.Ingested{})
	require.ErrorIs(t, err, interfaces.ErrEvaluationSkipped)

	_, err = e.Eval(t.Context(), map[string]any{"skip": false}, nil, nil, &interfaces.Ingested{})
	require.Equal(t, db.EvalStatusTypesError, dbadapter.ErrorAsEvalStatus(err))
	require.ErrorContains(t, err, "parse_yaml")
	require.ErrorContains(t, err, "json.unmarshal")
}

func TestConstraintBuiltinErrorDetails(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{
		Type: rego.ConstraintsEvaluationType.String(),
		Def: `package minder
output := {"action": "review"}
violations[{"msg": "missing"}] { true }
violations[{"msg": "expired"}] { time.parse_rfc3339_ns(input.ingested[_]) < 0 }`,
	})
	require.NoError(t, err)
	result, err := e.Eval(t.Context(), nil, nil, nil, &interfaces.Ingested{
		Object: []string{"private-1", "private-2", "private-3", "private-4", "private-5", "private-6", "private-7"},
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
	require.Equal(t, map[string]any{"action": "review"}, result.Output)
	details := dbadapter.ErrorAsEvalDetails(err)
	require.NotContains(t, details, "private-")
	require.NotContains(t, err.Error(), "private-")
	require.Contains(t, details, "time.parse_rfc3339_ns")
	require.Contains(t, details, "2 more built-in errors")
}

func TestRegoVersionSelection(t *testing.T) {
	t.Parallel()

	const (
		v1Rule = "package minder\ndefault allow := false\nallow if input.ingested.ok\n"
		v0Rule = "package minder\ndefault allow = false\nallow { input.ingested.ok }\n"
	)
	tests := []struct {
		name    string
		def     string
		opts    []interfaces.Option
		wantErr string
	}{
		{name: "V1 rule without import or version", def: v1Rule},
		{name: "V0-only rule without version", def: v0Rule},
		{
			name:    "explicit V0 is not overridden by detection",
			def:     v1Rule,
			opts:    []interfaces.Option{rego.WithRegoVersion(ast.RegoV0)},
			wantErr: "rego_parse_error",
		},
		{
			name:    "explicit V1 is not overridden by detection",
			def:     v0Rule,
			opts:    []interfaces.Option{rego.WithRegoVersion(ast.RegoV1)},
			wantErr: "rego_parse_error",
		},
		{
			name:    "invalid in both versions",
			def:     "package minder\nallow := {\n",
			wantErr: "rego_parse_error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{
				Type: rego.DenyByDefaultEvaluationType.String(),
				Def:  tt.def,
			}, tt.opts...)
			require.NoError(t, err)

			eval := func(ok bool) error {
				_, err := e.Eval(t.Context(), nil, nil, nil, &interfaces.Ingested{Object: map[string]any{"ok": ok}})
				return err
			}
			if tt.wantErr != "" {
				require.ErrorContains(t, eval(true), tt.wantErr)
				return
			}
			require.NoError(t, eval(true))
			require.ErrorIs(t, eval(false), interfaces.ErrEvaluationFailed)
		})
	}
}
