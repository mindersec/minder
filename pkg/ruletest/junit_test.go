// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestAsJUnitUncoveredRulesInDifferentDirectories(t *testing.T) {
	t.Parallel()

	runs := []TestRun{
		{BaseDir: "one", LoadedRules: []string{"shared"}},
		{BaseDir: "two", LoadedRules: []string{"shared"}},
	}
	report := AsJUnit(runs)
	if len(report.TestSuites) != 2 {
		t.Fatalf("expected two uncovered suites, got %d: %+v", len(report.TestSuites), report.TestSuites)
	}
	for i, dir := range []string{"one", "two"} {
		suite := report.TestSuites[i]
		if suite.Name != "no-tests:shared" || suite.File != dir+string(filepath.Separator) {
			t.Errorf("unexpected suite for %s: %+v", dir, suite)
		}
		if suite.Tests != 0 || suite.Properties == nil || len(*suite.Properties) != 1 || (*suite.Properties)[0].Value != "0" {
			t.Errorf("unexpected coverage for %s: %+v", dir, suite)
		}
	}
}

func TestAsJUnit_PassingResultsMultipleSuites(t *testing.T) {
	t.Parallel()

	coverage100 := []Property{{
		Name:  "coverage.statements.pct",
		Value: "100",
	}}

	tests := []struct {
		name     string
		results  []TestRun
		expected JUnitTestSuites
	}{{
		name: "passing results multiple suites",
		results: []TestRun{
			{
				BaseDir:     "foo",
				LoadedRules: []string{"rule_a", "rule_b"},
				Results: []TestResult{
					{Filename: "file_a.star", Name: "test_one", EvaluatedRules: map[string]struct{}{"rule_a": {}}},
					{Filename: "file_a.star", Name: "test_two", EvaluatedRules: map[string]struct{}{"rule_a": {}}},
					{Filename: "file_b.star", Name: "test_three", EvaluatedRules: map[string]struct{}{"rule_b": {}}},
				},
			},
			{
				BaseDir:     "bar",
				LoadedRules: []string{"rule_c", "rule_d"},
				Results: []TestResult{
					{Filename: "file_b.star", Name: "test_one", EvaluatedRules: map[string]struct{}{"rule_c": {}}},
				},
			},
		},
		expected: JUnitTestSuites{
			Tests: 4,
			TestSuites: []JUnitTestSuite{
				{
					File: "bar/",
					Name: "no-tests:rule_d",
					Properties: &[]Property{{
						Name:  "coverage.statements.pct",
						Value: "0",
					}},
				},
				{
					File:       "bar/file_b.star",
					Name:       "file_b.star",
					Tests:      1,
					Properties: &coverage100,
					TestCases:  []JUnitTestCase{{Name: "test_one", ClassName: "file_b.star"}},
				},
				{
					File:       "foo/file_a.star",
					Name:       "file_a.star",
					Tests:      2,
					Properties: &coverage100,
					TestCases: []JUnitTestCase{
						{Name: "test_one", ClassName: "file_a.star"},
						{Name: "test_two", ClassName: "file_a.star"},
					},
				},
				{
					File:       "foo/file_b.star",
					Name:       "file_b.star",
					Tests:      1,
					Properties: &coverage100,
					TestCases:  []JUnitTestCase{{Name: "test_three", ClassName: "file_b.star"}},
				},
			},
		},
	}, {
		name: "failure aggregation",
		results: []TestRun{
			{
				BaseDir:     "suite",
				LoadedRules: []string{},
				Results: []TestResult{
					{Filename: "suite.star", Name: "test_fail_one", Failures: []string{"err1", "err2"}},
					{Filename: "suite.star", Name: "test_fail_two", Failures: []string{"err3"}},
					{Filename: "suite.star", Name: "test_pass"},
					{Filename: "other.star", Name: "test_other", Errors: []string{"err4"}},
				},
			},
		},
		expected: JUnitTestSuites{
			Tests:    4,
			Failures: 2,
			Errors:   1,
			TestSuites: []JUnitTestSuite{
				{
					File:       "suite/other.star",
					Name:       "other.star",
					Tests:      1,
					Errors:     1,
					Properties: &coverage100,
					TestCases: []JUnitTestCase{
						{
							Name: "test_other", ClassName: "other.star",
							Error: &JUnitFailure{Message: "Test error", Body: "err4"},
						},
					},
				},
				{
					File:       "suite/suite.star",
					Name:       "suite.star",
					Tests:      3,
					Failures:   2,
					Properties: &coverage100,
					TestCases: []JUnitTestCase{
						{
							Name: "test_fail_one", ClassName: "suite.star",
							Failure: &JUnitFailure{Message: "Test failed", Body: "err1\nerr2"},
						},
						{
							Name: "test_fail_two", ClassName: "suite.star",
							Failure: &JUnitFailure{Message: "Test failed", Body: "err3"},
						},
						{Name: "test_pass", ClassName: "suite.star"},
					},
				},
			},
		},
	}, {
		name:     "empty input",
		results:  nil,
		expected: JUnitTestSuites{},
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			suites := AsJUnit(tt.results)

			if diff := cmp.Diff(tt.expected, suites); diff != "" {
				t.Errorf("mismatch (-expected +got):\n%s", diff)
			}
		})
	}
}
