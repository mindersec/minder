// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const regoRuleType = `# METADATA
# title: Rego rule type
# description: A rule type written in Rego
# custom:
#   def:
#     in_entity: repository
#     ingest:
#       type: git
package minder

import rego.v1

default allow := false

allow if input.allowed
`

func TestLintRegoRuleTypes(t *testing.T) {
	t.Parallel()

	helper := "package helpers\n\nimport rego.v1\n\nx := 1\n"
	annotatedHelper := "# METADATA\n# title: Shared helpers\n# custom:\n#   owner: platform\n" + helper

	tests := []struct {
		name    string
		files   map[string]string
		target  string
		wantErr string
		wantOut string
	}{
		{
			name:   "accepts a valid rego rule type",
			files:  map[string]string{"my_rule.rego": regoRuleType},
			target: "my_rule.rego",
		},
		{
			name:    "checks the name against the file name",
			files:   map[string]string{"other.rego": "# METADATA\n# name: my_rule\n" + regoRuleType[len("# METADATA\n"):]},
			target:  "other.rego",
			wantErr: "rule type name does not match file name: my_rule != other",
		},
		{
			name:    "fails on invalid rego",
			files:   map[string]string{"my_rule.rego": regoRuleType + "\nbroken {\n"},
			target:  "my_rule.rego",
			wantErr: "failed parsing rego rule",
		},
		{
			name:    "fails on a rego file without metadata when named directly",
			files:   map[string]string{"helpers.rego": helper},
			target:  "helpers.rego",
			wantErr: "could not find metadata in Rego file",
		},
		{
			name:    "skips a rego file without metadata found in a directory",
			files:   map[string]string{"helpers.rego": helper, "my_rule.rego": regoRuleType},
			wantOut: "not a rule type",
		},
		{
			name:    "skips an annotated helper found in a directory",
			files:   map[string]string{"helpers.rego": annotatedHelper, "my_rule.rego": regoRuleType},
			wantOut: "helpers.rego: not a rule type",
		},
		{
			name:    "fails on an annotated helper when named directly",
			files:   map[string]string{"helpers.rego": annotatedHelper},
			target:  "helpers.rego",
			wantErr: `unknown field "owner"`,
		},
		{
			name: "fails on a rule type missing its definition in a directory",
			files: map[string]string{
				"my_rule.rego": "# METADATA\n# title: Unfinished\n# custom:\n#   guidance: Fix it\n" + helper,
			},
			wantErr: "invalid rule type definition",
		},
		{
			name:    "fails on malformed metadata in a directory",
			files:   map[string]string{"my_rule.rego": "# METADATA\n# title: [unclosed\n" + helper},
			wantErr: "error decoding",
		},
		{
			name:    "lints a rego file with an uppercase extension when named directly",
			files:   map[string]string{"my_rule.REGO": regoRuleType + "\nbroken {\n"},
			target:  "my_rule.REGO",
			wantErr: "failed parsing rego rule",
		},
		{
			name:    "lints a rego file with a mixed-case extension found in a directory",
			files:   map[string]string{"my_rule.Rego": regoRuleType + "\nbroken {\n"},
			wantErr: "failed parsing rego rule",
		},
		{
			name:    "skips a rego file without metadata and an uppercase extension found in a directory",
			files:   map[string]string{"helpers.REGO": helper, "my_rule.rego": regoRuleType},
			wantOut: "helpers.REGO: not a rule type",
		},
		{
			name:    "reports the line of a rego error in a file found in a directory",
			files:   map[string]string{"my_rule.rego": regoRuleType + "\nbroken {\n"},
			wantErr: "my_rule.rego:18",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for name, content := range tt.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
			}

			var out bytes.Buffer
			cmd := CmdLint()
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"-r", filepath.Join(dir, tt.target)})
			err := cmd.Execute()

			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, out.String(), tt.wantErr)
				return
			}
			require.NoError(t, err, out.String())
			require.Contains(t, out.String(), tt.wantOut)
		})
	}
}

func TestLintReportsFilesFoundInDirectory(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "minder")
	require.NoError(t, os.Mkdir(dir, 0o700))
	first := filepath.Join(dir, "first.rego")
	second := filepath.Join(dir, "second.rego")
	for _, path := range []string{first, second} {
		require.NoError(t, os.WriteFile(path, []byte(regoRuleType+"\nunformatted  := 1\n"), 0o600))
	}

	var out bytes.Buffer
	cmd := CmdLint()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"-r", dir})

	require.NoError(t, cmd.Execute(), out.String())
	require.Contains(t, out.String(), first)
	require.Contains(t, out.String(), second)
	require.NotContains(t, out.String(), "directory-package-mismatch")
}

func TestLintCompilesRego(t *testing.T) {
	t.Parallel()

	yamlRuleType := func(dataSources, body string) string {
		return `version: v1
type: rule-type
name: my_rule
description: A rule type
guidance: Fix it
def:
  in_entity: repository
  rule_schema: {}
  ingest:
    type: git
  eval:
    type: rego
    data_sources: ` + dataSources + `
    rego:
      type: deny-by-default
      def: |
        package minder

        import rego.v1

        default allow := false

        ` + body + "\n"
	}
	regoFile := func(body string) string {
		return strings.Replace(regoRuleType, "allow if input.allowed", body, 1)
	}

	const unsafeVar = "allow if undefined_variable == true"
	// The alias is osv-db in the rule type and osv_db in Rego. One call is
	// nested in a comprehension.
	const dataSourceCalls = `allow if {
          minder.datasource.osv_db.query({"a": input.profile}).ok
          count([x | x := minder.datasource.osv_db.other({})]) > 0
        }`

	tests := []struct {
		name    string
		file    string
		content string
		flags   []string
		wantErr string
	}{
		{
			name:    "fails on an unsafe variable in yaml",
			file:    "my_rule.yaml",
			content: yamlRuleType("[]", unsafeVar),
			wantErr: "rego_unsafe_var_error: var undefined_variable is unsafe",
		},
		{
			name:    "fails on an unsafe variable in rego",
			file:    "my_rule.rego",
			content: regoFile(unsafeVar),
			wantErr: "rego_unsafe_var_error: var undefined_variable is unsafe",
		},
		{
			name:    "accepts calls to a declared data source",
			file:    "my_rule.yaml",
			content: yamlRuleType("[{name: osv-db}]", dataSourceCalls),
		},
		{
			name:    "accepts calls to a data source by its alias",
			file:    "my_rule.yaml",
			content: yamlRuleType("[{name: osv, alias: osv-db}]", dataSourceCalls),
		},
		{
			name:    "fails on a call to an undeclared data source",
			file:    "my_rule.yaml",
			content: yamlRuleType("[{name: ghapi}]", dataSourceCalls),
			wantErr: "undefined function minder.datasource.osv_db.query",
		},
		{
			name:    "fails on an unknown builtin",
			file:    "my_rule.yaml",
			content: yamlRuleType("[]", `allow if file.nope("a")`),
			wantErr: "undefined function file.nope",
		},
		{
			name: "fails on an unknown evaluation type",
			file: "my_rule.yaml",
			content: strings.Replace(yamlRuleType("[]", "allow if input.allowed"),
				"type: deny-by-default", "type: bogus", 1),
			wantErr: "unknown evaluation type: bogus",
		},
		{
			name:    "does not compile with --skip-rego",
			file:    "my_rule.yaml",
			content: yamlRuleType("[]", unsafeVar),
			flags:   []string{"--skip-rego"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), tt.file)
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o600))

			var out bytes.Buffer
			cmd := CmdLint()
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"-r", path}, tt.flags...))
			err := cmd.Execute()

			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, out.String(), "failed compiling rego rule from file "+path)
				require.Contains(t, out.String(), tt.wantErr)
				return
			}
			require.NoError(t, err, out.String())
		})
	}
}
