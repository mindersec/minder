// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTestDir(t *testing.T) {
	t.Parallel()
	r := NewRunner()
	testDir(t, r, "testdata")
}

// testDir discovers and executes all *.star test files under the given
// directory, reporting results through t. It also loads *.yaml rules.
func testDir(t *testing.T, r *Runner, dir string) {
	t.Helper()

	results, err := r.RunPaths([]string{dir})
	if err != nil {
		t.Fatalf("running tests in %s: %v", dir, err)
	}

	if len(results) == 0 {
		t.Logf("no *.star test files found in %s", dir)
		return
	}

	for _, run := range results {
		for _, result := range run.Results {
			name := result.Filename + "/" + result.Name
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				if strings.HasPrefix(result.Name, "test_fail_") {
					if result.Passed() {
						t.Errorf("expected test %s to fail, but it passed", result.Name)
					}
					return
				}
				for _, msg := range result.Failures {
					t.Error(msg)
				}
				for _, msg := range result.Errors {
					t.Error(msg)
				}
			})
		}
	}
}

func TestLoadRulesFromDir(t *testing.T) {
	t.Parallel()

	sample, err := os.ReadFile("testdata/rule_type_sample.yaml")
	require.NoError(t, err)
	ymlRule := strings.Replace(string(sample), "name: branch_protection_reviews", "name: yml_rule", 1)
	dataSource, err := os.ReadFile("testdata/mock_datasource_def.yaml")
	require.NoError(t, err)
	broken := strings.Replace(string(sample), "name: branch_protection_reviews", "name: broken_rule", 1) +
		"remediate:\n  type: rest\n"

	dir := t.TempDir()
	files := map[string]string{
		"valid_rule.yaml":  string(sample),
		"valid_rule.yml":   ymlRule,
		"data_source.yaml": string(dataSource),
		"compose.yaml":     "type: service\nimage: nginx\n",
		"no_type.yaml":     "name: something\nversion: v1\n",
		"empty.yaml":       "",
		"broken_rule.yaml": broken,
	}
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}

	ruleTypes, err := loadRulesFromDir(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken_rule.yaml")
	assert.Contains(t, err.Error(), `unknown field "remediate"`)
	for _, skipped := range []string{"data_source.yaml", "compose.yaml", "no_type.yaml", "empty.yaml"} {
		assert.NotContains(t, err.Error(), skipped)
	}
	assert.Contains(t, ruleTypes, "branch_protection_reviews")
	assert.Contains(t, ruleTypes, "yml_rule")
	assert.NotContains(t, ruleTypes, "broken_rule")
}

func TestLoadRulesFromDirEmptyRego(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.rego"), nil, 0o600))

	_, err := loadRulesFromDir(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty.rego")
}

func TestPrintOutputCaptured(t *testing.T) {
	t.Parallel()
	r := NewRunner()
	results, err := r.RunFile("testdata/builtins_test.star", nil, nil)
	require.NoError(t, err)

	var printTest *TestResult
	for i := range results {
		if results[i].Name == "test_print_output_captured" {
			printTest = &results[i]
			break
		}
	}
	require.NotNil(t, printTest, "test_print_output_captured not found")
	assert.True(t, printTest.Passed())
	assert.Equal(t, []string{"hello from starlark", "second line"}, printTest.Output)
}

func TestPrintOutputIsolatedBetweenTests(t *testing.T) {
	t.Parallel()
	r := NewRunner()
	results, err := r.RunFile("testdata/builtins_test.star", nil, nil)
	require.NoError(t, err)

	outputs := make(map[string][]string)
	for _, res := range results {
		outputs[res.Name] = res.Output
	}

	assert.Equal(t, []string{"hello from starlark", "second line"}, outputs["test_print_output_captured"])
	assert.Equal(t, []string{"only in this test"}, outputs["test_print_other"])
}

func TestRegoPrintOutputCaptured(t *testing.T) {
	t.Parallel()
	r := NewRunner()

	ruleTypes, err := loadRulesFromDir("testdata")
	require.NoError(t, err)

	results, err := r.RunFile("testdata/print_test.star", nil, ruleTypes)
	require.NoError(t, err)

	var regoTest *TestResult
	for i := range results {
		if results[i].Name == "test_rego_print_captured" {
			regoTest = &results[i]
			break
		}
	}
	require.NotNil(t, regoTest, "test_rego_print_captured not found")
	assert.Contains(t, regoTest.Output, "hello from rego")
}

func TestEvaluatedRulesTrackedCorrectly(t *testing.T) {
	t.Parallel()
	r := NewRunner()

	ruleTypes, err := loadRulesFromDir("testdata")
	require.NoError(t, err)

	results, err := r.RunFile("testdata/print_test.star", nil, ruleTypes)
	require.NoError(t, err)

	var regoTest *TestResult
	for i := range results {
		if results[i].Name == "test_rego_print_captured" {
			regoTest = &results[i]
			break
		}
	}
	require.NotNil(t, regoTest, "test_rego_print_captured not found")
	assert.Contains(t, regoTest.EvaluatedRules, "print_rule",
		"EvaluatedRules should contain print_rule after eval() call")

	run := TestRun{
		LoadedRules: []string{"print_rule"},
		Results:     results,
	}
	assert.Empty(t, run.UncoveredRules(), "print_rule should not appear as uncovered")
}

func TestLoadRulesFromDirCaseInsensitive(t *testing.T) {
	t.Parallel()

	sample, err := os.ReadFile("testdata/rule_type_sample.yaml")
	require.NoError(t, err)
	yamlRule := strings.Replace(string(sample), "name: branch_protection_reviews", "name: upper_yaml_rule", 1)
	ymlRule := strings.Replace(string(sample), "name: branch_protection_reviews", "name: mixed_yml_rule", 1)

	regoSample, err := os.ReadFile("testdata/mock_datasource_rule.rego")
	require.NoError(t, err)

	dir := t.TempDir()
	files := map[string]string{
		"upper_yaml.YAML": yamlRule,
		"mixed_yml.Yml":   ymlRule,
		"upper_rego.REGO": string(regoSample),
	}
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}

	ruleTypes, err := loadRulesFromDir(dir)
	require.NoError(t, err)
	assert.Contains(t, ruleTypes, "upper_yaml_rule")
	assert.Contains(t, ruleTypes, "mixed_yml_rule")
	assert.Contains(t, ruleTypes, "upper_rego")
}

func TestLoadRulesFromDirUppercaseEmptyRego(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.REGO"), nil, 0o600))

	_, err := loadRulesFromDir(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty.REGO")
}

func TestRunPathsCaseInsensitiveStar(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	ruleContent, err := os.ReadFile("testdata/print_rule.yaml")
	require.NoError(t, err)
	starContent, err := os.ReadFile("testdata/print_test.star")
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "print_rule.YAML"), ruleContent, 0o600))
	starPath := filepath.Join(dir, "print_test.STAR")
	require.NoError(t, os.WriteFile(starPath, starContent, 0o600))

	r := NewRunner()
	for _, target := range []string{dir, starPath} {
		runs, err := r.RunPaths([]string{target})
		require.NoError(t, err)
		require.Len(t, runs, 1)
		require.Len(t, runs[0].Results, 1)
		assert.True(t, runs[0].Results[0].Passed())
		assert.Equal(t, []string{"print_rule"}, runs[0].LoadedRules)
	}
}
