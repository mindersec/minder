// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package interfaces

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlanRecorderFromContext(t *testing.T) {
	t.Parallel()

	require.Nil(t, PlanRecorderFromContext(context.Background()))

	rec := &PlanRecorder{}
	ctx := WithPlanRecorder(context.Background(), rec)
	require.Same(t, rec, PlanRecorderFromContext(ctx))
}

func TestPlanRecorderRecord(t *testing.T) {
	t.Parallel()

	rec := &PlanRecorder{}
	require.Empty(t, rec.Plans())

	first := Plan{Remediation: "rest", Request: &RequestPlan{Method: "PATCH", URL: "https://example.com/a"}}
	second := Plan{Remediation: "issue", Issue: &IssuePlan{Action: IssuePlanActionClose, Number: 1}}
	rec.Record(first)
	rec.Record(second)

	plans := rec.Plans()
	require.Equal(t, []Plan{first, second}, plans)

	// The returned slice is a copy, so callers cannot change what was recorded.
	plans[0] = Plan{}
	require.Equal(t, first, rec.Plans()[0])
}

func TestPlanRecorderConcurrentRecord(t *testing.T) {
	t.Parallel()

	const n = 50
	rec := &PlanRecorder{}

	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			rec.Record(Plan{Remediation: "rest"})
		})
	}
	wg.Wait()

	require.Len(t, rec.Plans(), n)
}

func TestPlanJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		plan Plan
		want string
	}{
		{
			name: "request with body",
			plan: Plan{
				Remediation: "rest",
				Request: &RequestPlan{
					Method: "PUT",
					URL:    "https://api.github.com/repos/foo/bar",
					Body:   json.RawMessage(`{"enabled":true}`),
				},
			},
			want: `{"remediation":"rest","request":{"method":"PUT","url":"https://api.github.com/repos/foo/bar","body":{"enabled":true}}}`,
		},
		{
			name: "request without body",
			plan: Plan{
				Remediation: "rest",
				Request:     &RequestPlan{Method: "DELETE", URL: "https://api.github.com/repos/foo/bar"},
			},
			want: `{"remediation":"rest","request":{"method":"DELETE","url":"https://api.github.com/repos/foo/bar"}}`,
		},
		{
			name: "issue close",
			plan: Plan{
				Remediation: "issue",
				Issue:       &IssuePlan{Action: IssuePlanActionClose, Owner: "foo", Repo: "bar", Number: 7},
			},
			want: `{"remediation":"issue","issue":{"action":"close","owner":"foo","repo":"bar","number":7}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := json.Marshal(tt.plan)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(got))
		})
	}
}
