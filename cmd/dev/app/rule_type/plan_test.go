// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	engif "github.com/mindersec/minder/internal/engine/interfaces"
)

func TestWritePlans(t *testing.T) {
	t.Parallel()

	restPlan := engif.Plan{
		Remediation: "rest",
		Request: &engif.RequestPlan{
			Method: "PATCH",
			URL:    "https://api.github.com/repos/foo/bar",
			Body:   json.RawMessage(`{"delete_branch_on_merge":true}`),
		},
	}
	createIssuePlan := engif.Plan{
		Remediation: "issue",
		Issue: &engif.IssuePlan{
			Action:    engif.IssuePlanActionCreate,
			Owner:     "foo",
			Repo:      "bar",
			Title:     "Enable branch deletion",
			Body:      "First line.\n\nSecond line.\n",
			Labels:    []string{"security", "minder"},
			Assignees: []string{"alice"},
		},
	}
	closeIssuePlan := engif.Plan{
		Remediation: "issue",
		Issue: &engif.IssuePlan{
			Action: engif.IssuePlanActionClose,
			Owner:  "foo",
			Repo:   "bar",
			Number: 42,
		},
	}

	tests := []struct {
		name   string
		format string
		plans  []engif.Plan
		want   string
	}{
		{
			name:   "no plans prints nothing",
			format: planOutputText,
		},
		{
			name:   "no plans prints an empty list as json",
			format: planOutputJSON,
			want: `{
  "plans": []
}
`,
		},
		{
			name:   "rest request",
			format: planOutputText,
			plans:  []engif.Plan{restPlan},
			want: `Remediation plan (dry run):
  rest: PATCH https://api.github.com/repos/foo/bar
    {"delete_branch_on_merge":true}
`,
		},
		{
			name:   "issue create and close",
			format: planOutputText,
			plans:  []engif.Plan{createIssuePlan, closeIssuePlan},
			want: `Remediation plan (dry run):
  issue: create issue in foo/bar
    title: Enable branch deletion
    labels: security, minder
    assignees: alice
    body:
      First line.

      Second line.
  issue: close issue #42 in foo/bar
`,
		},
		{
			name:   "json",
			format: planOutputJSON,
			plans:  []engif.Plan{restPlan, closeIssuePlan},
			want: `{
  "plans": [
    {
      "remediation": "rest",
      "request": {
        "method": "PATCH",
        "url": "https://api.github.com/repos/foo/bar",
        "body": {
          "delete_branch_on_merge": true
        }
      }
    },
    {
      "remediation": "issue",
      "issue": {
        "action": "close",
        "owner": "foo",
        "repo": "bar",
        "number": 42
      }
    }
  ]
}
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			require.NoError(t, writePlans(&buf, tt.format, tt.plans))
			require.Equal(t, tt.want, buf.String())
		})
	}
}

func TestValidatePlanOutput(t *testing.T) {
	t.Parallel()

	require.NoError(t, validatePlanOutput(planOutputText))
	require.NoError(t, validatePlanOutput(planOutputJSON))
	require.ErrorContains(t, validatePlanOutput("yaml"), `unknown output format "yaml"`)
}
