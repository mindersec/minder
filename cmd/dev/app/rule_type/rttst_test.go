// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestTestCmdRunRequiresToken(t *testing.T) {
	// Not parallel: t.Setenv. An empty TEST_AUTH_TOKEN counts as unset.
	t.Setenv("TEST_AUTH_TOKEN", "")

	cmd := CmdTest()
	require.NoError(t, cmd.Flags().Set("rule-type", "does-not-exist.yaml"))
	require.NoError(t, cmd.Flags().Set("entity", "does-not-exist.yaml"))

	err := testCmdRun(cmd, nil)
	require.ErrorContains(t, err, "no provider credentials")
}

// remediateFlagsCmd returns a test command whose profile has no rule of the
// rule type's kind. testCmdRun reads --remediate-status and
// --remediate-metadata before it looks up the profile's rules, so reaching
// "no rules found" means both flags were accepted, without any network call.
func remediateFlagsCmd(t *testing.T) *cobra.Command {
	t.Helper()
	t.Setenv("TEST_AUTH_TOKEN", "not-a-real-token")
	dir := t.TempDir()

	ruleType := filepath.Join(dir, "rule-type.yaml")
	require.NoError(t, os.WriteFile(ruleType, []byte(`version: v1
type: rule-type
name: test_rule
context:
  provider: github
def:
  in_entity: repository
  rule_schema: {}
  ingest:
    type: git
    git: {}
  eval:
    type: rego
    rego:
      type: deny-by-default
      def: |
        package minder
        default allow := false
`), 0o600))

	profile := filepath.Join(dir, "profile.yaml")
	require.NoError(t, os.WriteFile(profile, []byte(`version: v1
type: profile
name: test-profile
context:
  provider: github
repository:
  - type: another_rule
    def: {}
`), 0o600))

	cmd := CmdTest()
	require.NoError(t, cmd.Flags().Set("rule-type", ruleType))
	require.NoError(t, cmd.Flags().Set("entity", "../../examples/repository.yaml"))
	require.NoError(t, cmd.Flags().Set("profile", profile))
	return cmd
}

//nolint:paralleltest // remediateFlagsCmd sets TEST_AUTH_TOKEN with t.Setenv
func TestTestCmdRunRemediateStatus(t *testing.T) {
	for _, status := range []string{"success", "failure", "error", "skipped", "not_available", "pending"} {
		t.Run(status, func(t *testing.T) {
			cmd := remediateFlagsCmd(t)
			require.NoError(t, cmd.Flags().Set("remediate-status", status))
			require.ErrorContains(t, testCmdRun(cmd, nil), "no rules found")
		})
	}

	// A typo used to be accepted and matched no status, so the remediation
	// silently never ran.
	for _, status := range []string{"failed", "Failure", "pass"} {
		t.Run(status, func(t *testing.T) {
			cmd := remediateFlagsCmd(t)
			require.NoError(t, cmd.Flags().Set("remediate-status", status))
			require.ErrorContains(t, testCmdRun(cmd, nil), "invalid --remediate-status")
		})
	}
}

//nolint:paralleltest // remediateFlagsCmd sets TEST_AUTH_TOKEN with t.Setenv
func TestTestCmdRunRemediateMetadata(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "yaml", content: "pr_number: 42\n", wantErr: "no rules found"},
		{name: "json", content: `{"pr_number": 42}`, wantErr: "no rules found"},
		{name: "empty file", content: "", wantErr: "no rules found"},
		{name: "invalid", content: "pr_number: [42\n", wantErr: "error reading --remediate-metadata"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := remediateFlagsCmd(t)
			meta := filepath.Join(t.TempDir(), "metadata.yaml")
			require.NoError(t, os.WriteFile(meta, []byte(tt.content), 0o600))
			require.NoError(t, cmd.Flags().Set("remediate-metadata", meta))
			require.ErrorContains(t, testCmdRun(cmd, nil), tt.wantErr)
		})
	}
}

// The metadata reaches the remediator as JSON, whether the file was YAML or
// JSON.
func TestReadRemediateMetadataAsJSON(t *testing.T) {
	t.Parallel()

	for _, content := range []string{"pr_number: 42\n", `{"pr_number": 42}`} {
		meta := filepath.Join(t.TempDir(), "metadata")
		require.NoError(t, os.WriteFile(meta, []byte(content), 0o600))
		got, err := readRemediateMetadata(meta)
		require.NoError(t, err)
		require.JSONEq(t, `{"pr_number": 42}`, string(got))
	}

	got, err := readRemediateMetadata("")
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(got))
}
