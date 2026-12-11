// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	entModels "github.com/mindersec/minder/internal/entities/models"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/github/clients"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/ratecache"
	"github.com/mindersec/minder/internal/providers/telemetry"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	v1interfaces "github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/engine/v1/rtengine"
	entProps "github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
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

func newTestGitHubProvider(t *testing.T, baseURL string) provifv1.Provider {
	t.Helper()

	endpoint := baseURL + "/"
	prov, err := clients.NewRestClient(
		&minderv1.GitHubProviderConfig{
			Endpoint: &endpoint,
		},
		nil,
		nil,
		&ratecache.NoopRestClientCache{},
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"",
	)
	require.NoError(t, err)
	return prov
}

func newTestRepoEntity() *entModels.EntityWithProperties {
	props := entProps.NewProperties(map[string]any{
		entProps.PropertyName:   "owner/repo",
		"github/repo_name":      "repo",
		"github/repo_owner":     "owner",
		"github/repo_id":        int64(123),
		"github/clone_url":      "https://github.com/owner/repo.git",
		"github/default_branch": "main",
		"is_private":            false,
		"is_fork":               false,
	})
	return &entModels.EntityWithProperties{
		Entity: entModels.EntityInstance{
			ID:   uuid.New(),
			Type: minderv1.Entity_ENTITY_REPOSITORIES,
			Name: "owner/repo",
		},
		Properties: props,
	}
}

func TestSelectAndEvalSetsEvalResult(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/status", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"protected": false}`))
	}))
	t.Cleanup(srv.Close)

	prov := newTestGitHubProvider(t, srv.URL)
	rootProject := "00000000-0000-0000-0000-000000000002"
	rt := &minderv1.RuleType{
		Name: "output_rule",
		Context: &minderv1.Context{
			Project: &rootProject,
		},
		Def: &minderv1.RuleType_Definition{
			InEntity:   "repository",
			RuleSchema: &structpb.Struct{},
			Ingest: &minderv1.RuleType_Definition_Ingest{
				Type: "rest",
				Rest: &minderv1.RestType{
					Endpoint: "/status",
					Parse:    "json",
				},
			},
			Eval: &minderv1.RuleType_Definition_Eval{
				Type: "rego",
				Rego: &minderv1.RuleType_Definition_Eval_Rego{
					Type: "deny-by-default",
					Def: `package minder

import rego.v1

default allow := false

output := {"target": "branch-protection"}
`,
				},
			},
		},
	}

	eng, err := rtengine.NewRuleTypeEngine(context.Background(), rt, prov)
	require.NoError(t, err)

	ewp := newTestRepoEntity()
	inf, err := entityWithPropertiesToEntityInfoWrapper(ewp, prov)
	require.NoError(t, err)

	tests := []struct {
		name           string
		selectors      []*minderv1.Profile_Selector
		wantErr        error
		wantEvalOutput any
	}{
		{
			name:           "selected entity populates EvalResult on EvalStatusParams",
			selectors:      nil,
			wantErr:        v1interfaces.ErrEvaluationFailed,
			wantEvalOutput: map[string]any{"target": "branch-protection"},
		},
		{
			name: "unselected entity skips evaluation and leaves EvalResult nil",
			selectors: []*minderv1.Profile_Selector{
				{
					Entity:   "repository",
					Selector: "repository.is_private == true",
				},
			},
			wantErr:        v1interfaces.ErrEvaluationSkipped,
			wantEvalOutput: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			profSel, err := getProfileSelectors(ewp.Entity.Type, &minderv1.Profile{
				Selection: tt.selectors,
			})
			require.NoError(t, err)

			evalStatus := &engif.EvalStatusParams{
				Rule: &models.RuleInstance{
					Def:    map[string]any{},
					Params: map[string]any{},
				},
			}

			evalErr := selectAndEval(context.Background(), eng, inf, ewp, evalStatus, profSel)
			require.ErrorIs(t, evalErr, tt.wantErr)

			if tt.wantEvalOutput == nil {
				require.Nil(t, evalStatus.GetEvalResult())
				return
			}
			require.NotNil(t, evalStatus.GetEvalResult())
			require.Equal(t, tt.wantEvalOutput, evalStatus.GetEvalResult().Output)
		})
	}
}

func TestRunEvaluationForRulesPassesEvalResultOutputToRemediator(t *testing.T) {
	t.Parallel()

	var (
		mu              sync.Mutex
		remediateBody   map[string]any
		remediateCalled bool
		decodeErr       error
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"protected": false}`))
		case "/remediate":
			var body map[string]any
			err := json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			remediateCalled = true
			remediateBody = body
			decodeErr = err
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	prov := newTestGitHubProvider(t, srv.URL)
	rootProject := "00000000-0000-0000-0000-000000000002"
	remBody := `{"target": "{{ .EvalResultOutput.target }}"}`
	rt := &minderv1.RuleType{
		Name: "output_remediate_rule",
		Context: &minderv1.Context{
			Project: &rootProject,
		},
		Def: &minderv1.RuleType_Definition{
			InEntity:   "repository",
			RuleSchema: &structpb.Struct{},
			Ingest: &minderv1.RuleType_Definition_Ingest{
				Type: "rest",
				Rest: &minderv1.RestType{
					Endpoint: "/status",
					Parse:    "json",
				},
			},
			Eval: &minderv1.RuleType_Definition_Eval{
				Type: "rego",
				Rego: &minderv1.RuleType_Definition_Eval_Rego{
					Type: "deny-by-default",
					Def: `package minder

import rego.v1

default allow := false

output := {"target": "branch-protection"}
`,
				},
			},
			Remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "rest",
				Rest: &minderv1.RestType{
					Method:   http.MethodPost,
					Endpoint: "/remediate",
					Body:     &remBody,
				},
			},
		},
	}

	ctx := context.Background()
	eng, err := rtengine.NewRuleTypeEngine(ctx, rt, prov)
	require.NoError(t, err)

	actionEngine, err := actions.NewRuleActions(ctx, rt, prov, &models.ActionConfiguration{
		Remediate: models.ActionOptOn,
		Alert:     models.ActionOptOff,
	})
	require.NoError(t, err)

	ewp := newTestRepoEntity()
	profSel, err := getProfileSelectors(ewp.Entity.Type, &minderv1.Profile{})
	require.NoError(t, err)

	cmd := &cobra.Command{}
	cmd.Flags().String("log-level", "error", "")
	cmd.SetContext(ctx)
	var out bytes.Buffer
	cmd.SetOut(&out)

	frags := []*minderv1.Profile_Rule{
		{
			Type: rt.Name,
			Def:  &structpb.Struct{},
		},
	}

	err = runEvaluationForRules(
		cmd, eng, ewp, profSel,
		db.RemediationStatusTypesSkipped, json.RawMessage(`{}`),
		frags, actionEngine, prov,
	)
	require.ErrorIs(t, err, v1interfaces.ErrEvaluationFailed)
	mu.Lock()
	gotCalled := remediateCalled
	gotBody := remediateBody
	gotDecodeErr := decodeErr
	mu.Unlock()
	require.NoError(t, gotDecodeErr)
	require.True(t, gotCalled, "expected REST remediator to be invoked")
	require.Equal(t, map[string]any{"target": "branch-protection"}, gotBody)
	require.NotContains(t, out.String(), "Remediation failed with fatal error")
}
