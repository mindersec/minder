// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLintProfiles(t *testing.T) {
	t.Parallel()

	validYAML := `version: v1
type: profile
name: valid-profile
display_name: Valid Profile
context:
  provider: github
alert: "on"
remediate: "off"
selection:
  - entity: repository
    selector: repository.is_fork == false
    description: Ignore forks
repository:
  - type: secret_scanning
    def:
      enabled: true
`

	validJSON := `{
  "version": "v1",
  "type": "profile",
  "name": "valid-json-profile",
  "alert": "dry_run",
  "remediate": "dry_run",
  "release": [
    {
      "type": "release_rule"
    }
  ]
}`

	ruleTypeYAML := `version: v1
type: rule-type
name: secret_scanning
context:
  provider: github
def:
  in_entity: repository
  ingest:
    type: git
  rule_schema: {}
  eval:
    type: rego
    rego:
      type: deny-by-default
      def: |
        package minder
        import rego.v1
        default allow := false
`

	tests := []struct {
		name    string
		files   map[string]string
		args    func(dir string) []string
		wantOut string
		wantErr string
	}{
		{
			name:  "accepts valid YAML profile and reports skipped rule type checks",
			files: map[string]string{"profile.yaml": validYAML},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml")}
			},
			wantOut: "Skipping rule type checks",
		},
		{
			name:  "accepts valid JSON profile",
			files: map[string]string{"profile.json": validJSON},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.json")}
			},
			wantOut: "Skipping rule type checks",
		},
		{
			name: "lints directory and skips non-profile files",
			files: map[string]string{
				"profile.yaml": validYAML,
				"ruletype.yml": ruleTypeYAML,
				"notes.md":     "# Ignore me\n",
			},
			args: func(dir string) []string {
				return []string{"-p", dir}
			},
			wantOut: "Skipping rule type checks",
		},
		{
			name:  "rejects missing -p flag",
			files: map[string]string{"profile.yaml": validYAML},
			args: func(_ string) []string {
				return []string{}
			},
			wantErr: `required flag(s) "profile" not set`,
		},
		{
			name:  "rejects positional paths",
			files: map[string]string{"profile.yaml": validYAML},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml"), filepath.Join(dir, "profile.yaml")}
			},
			wantErr: "unknown command",
		},
		{
			name: "rejects unsupported displayName on rule (minder-rules-and-profiles#515)",
			files: map[string]string{
				"openssf_security_baseline.yaml": `version: v1
type: profile
name: openssf-security-baseline
context:
  provider: github
alert: "on"
remediate: "off"
repository:
  - type: actions_check_default_permissions
    name: actions_check_default_permissions
    displayName: "Check that workflows have default permissions"
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "openssf_security_baseline.yaml")}
			},
			wantErr: "displayName",
		},
		{
			name: "accepts baseline profile once unsupported displayName is removed (minder-rules-and-profiles#515)",
			files: map[string]string{
				"openssf_security_baseline.yaml": `version: v1
type: profile
name: openssf-security-baseline
context:
  provider: github
alert: "on"
remediate: "off"
repository:
  - type: actions_check_default_permissions
    name: actions_check_default_permissions
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "openssf_security_baseline.yaml")}
			},
			wantOut: "Skipping rule type checks",
		},
		{
			name: "rejects invalid remediate value via protovalidate",
			files: map[string]string{
				"profile.yaml": `version: v1
type: profile
name: bad-remediate
remediate: "always"
repository:
  - type: some_rule
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml")}
			},
			wantErr: "remediate",
		},
		{
			name: "rejects invalid alert value via protovalidate",
			files: map[string]string{
				"profile.yaml": `version: v1
type: profile
name: bad-alert
alert: "never"
repository:
  - type: some_rule
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml")}
			},
			wantErr: "alert",
		},
		{
			name: "rejects empty rule type in pipeline_run section",
			files: map[string]string{
				"profile.yaml": `version: v1
type: profile
name: empty-pipeline-rule
pipeline_run:
  - type: ""
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml")}
			},
			wantErr: "pipeline run rule 0 is invalid",
		},
		{
			name: "rejects duplicate unnamed rules",
			files: map[string]string{
				"profile.yaml": `version: v1
type: profile
name: dup-rules
repository:
  - type: secret_scanning
  - type: secret_scanning
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml")}
			},
			wantErr: "multiple rules with empty name and same type",
		},
		{
			name: "rejects invalid CEL selector expression",
			files: map[string]string{
				"profile.yaml": `version: v1
type: profile
name: bad-selector
selection:
  - entity: repository
    selector: repository.nonexistent_field == true
repository:
  - type: secret_scanning
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "profile.yaml")}
			},
			wantErr: "selector is invalid",
		},
		{
			name: "rejects non-profile file when named directly",
			files: map[string]string{
				"ruletype.yaml": ruleTypeYAML,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "ruletype.yaml")}
			},
			wantErr: "unexpected resource type",
		},
		{
			name: "accepts multi-document YAML file when all profiles are valid",
			files: map[string]string{
				"multi.yaml": validYAML + "\n---\n" + `version: v1
type: profile
name: second-valid-profile
alert: "off"
remediate: "off"
repository:
  - type: branch_protection
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "multi.yaml")}
			},
			wantOut: "Skipping rule type checks",
		},
		{
			name: "rejects invalid profile in subsequent YAML document",
			files: map[string]string{
				"multi_bad.yaml": validYAML + "\n---\n" + `version: v1
type: profile
name: bad-second-profile
remediate: "always"
repository:
  - type: some_rule
`,
			},
			args: func(dir string) []string {
				return []string{"-p", filepath.Join(dir, "multi_bad.yaml")}
			},
			wantErr: "remediate",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for name, content := range tt.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
			}

			var stdout, stderr bytes.Buffer
			cmd := CmdLint()
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(tt.args(dir))

			err := cmd.Execute()
			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error()+stderr.String(), tt.wantErr)
				return
			}

			require.NoError(t, err, stderr.String())
			if tt.wantOut != "" {
				require.Contains(t, stdout.String(), tt.wantOut)
			}
		})
	}
}
