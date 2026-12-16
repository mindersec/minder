// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const yamlRuleType = `version: v1
type: rule-type
name: yaml_rule
def:
  in_entity: repository
  rule_schema: {}
  ingest:
    type: git
  eval:
    type: rego
`

func TestReadRuleTypeFromFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		file    string
		content string
	}{
		{name: "yaml", file: "rule.yaml", content: yamlRuleType},
		{name: "rego", file: "rule.rego", content: regoRuleType},
		{name: "rego with an upper case extension", file: "RULE.REGO", content: regoRuleType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), tt.file)
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o600))

			rt, err := readRuleTypeFromFile(path)
			require.NoError(t, err)
			require.Equal(t, "repository", rt.GetDef().GetInEntity())
		})
	}
}

// Before #7526 was fixed, `mindev ruletype test` failed on a rule type written
// as .rego while parsing it as YAML, even though `mindev ruletype lint` could
// read the same file. Reaching "no rules found" means the rule type loaded: the
// profile has no rule of its kind, and no network call is made.
//
//nolint:paralleltest // remediateFlagsCmd sets TEST_AUTH_TOKEN with t.Setenv
func TestTestCmdRunLoadsRegoRuleType(t *testing.T) {
	cmd := remediateFlagsCmd(t)

	regoPath := filepath.Join(t.TempDir(), "rego_rule.rego")
	require.NoError(t, os.WriteFile(regoPath, []byte(regoRuleType), 0o600))
	require.NoError(t, cmd.Flags().Set("rule-type", regoPath))

	require.ErrorContains(t, testCmdRun(cmd, nil), "no rules found")
}
