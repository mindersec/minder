// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const planTestRuleType = `---
version: v1
release_phase: alpha
type: rule-type
name: repo_name_matches
display_name: Repository name matches
short_failure_message: Repository name does not match
severity:
  value: info
context:
  provider: github
description: Checks the repository name.
guidance: Rename the repository.
def:
  in_entity: repository
  rule_schema:
    type: object
    properties:
      want:
        type: string
  ingest:
    type: builtin
    builtin:
      method: Passthrough
  eval:
    type: jq
    jq:
    - ingested:
        def: '.name'
      profile:
        def: '.want'
  remediate:
    type: rest
    rest:
      method: PATCH
      endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}"
      body: |
        { "name": "{{.Profile.want}}" }
`

const planTestEntity = `---
github/repo_name: demo
github/repo_owner: example
github/repo_id: 1
github/clone_url: https://github.com/example/demo.git
github/default_branch: main
is_private: false
is_fork: false
`

// TestRuleTypeTestPlanJSON runs the whole command and checks what it prints
// to stdout.
//
//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestRuleTypeTestPlanJSON(t *testing.T) {
	tests := []struct {
		name      string
		instances string
		wantNames []string
	}{
		{
			name: "entity that conforms prints an empty list",
			instances: `
  - type: repo_name_matches
    def:
      want: demo
`,
			wantNames: []string{},
		},
		{
			name: "two rule instances print one document",
			instances: `
  - type: repo_name_matches
    name: first
    def:
      want: one
  - type: repo_name_matches
    name: second
    def:
      want: two
`,
			wantNames: []string{"one", "two"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, content string) string {
				p := filepath.Join(dir, name)
				require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
				return p
			}
			rtPath := write("rule.yaml", planTestRuleType)
			entPath := write("repo.yaml", planTestEntity)
			profPath := write("profile.yaml", `---
version: v1
type: profile
name: plan-test
context:
  provider: github
remediate: dry_run
repository:`+tt.instances)

			cmd := CmdTest()
			var stderr bytes.Buffer
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{"-r", rtPath, "-e", entPath, "-p", profPath, "-o", "json"})
			// Messages go to stderr and the plan to stdout. cmd.SetOut would
			// send both to the same writer, so capture the real stdout.
			stdout := captureStdout(t, func() { _ = cmd.Execute() })

			// stdout holds exactly one JSON document.
			var doc struct {
				Plans []struct {
					Remediation string `json:"remediation"`
					Request     struct {
						Method string `json:"method"`
						URL    string `json:"url"`
						Body   struct {
							Name string `json:"name"`
						} `json:"body"`
					} `json:"request"`
				} `json:"plans"`
			}
			dec := json.NewDecoder(bytes.NewReader(stdout))
			require.NoError(t, dec.Decode(&doc), "stderr: %s", stderr.String())
			require.False(t, dec.More(), "more than one JSON document on stdout")
			require.NotNil(t, doc.Plans)

			gotNames := make([]string, 0, len(doc.Plans))
			for _, p := range doc.Plans {
				require.Equal(t, "rest", p.Remediation)
				require.Equal(t, "PATCH", p.Request.Method)
				require.Equal(t, "https://api.github.com/repos/example/demo", p.Request.URL)
				gotNames = append(gotNames, p.Request.Body.Name)
			}
			require.Equal(t, tt.wantNames, gotNames)
		})
	}
}

func captureStdout(t *testing.T, f func()) []byte {
	t.Helper()

	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	out := make(chan []byte)
	go func() {
		b, _ := io.ReadAll(r)
		out <- b
	}()

	f()
	require.NoError(t, w.Close())
	return <-out
}
