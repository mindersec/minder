// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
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
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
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

//nolint:paralleltest // CmdTest binds a flag in viper's global state
func TestRuleTypeCommandsRejectExtraArgs(t *testing.T) {
	// A shell glob such as "-r *.yaml" passes all but the first file as
	// positional arguments, which used to be silently ignored.
	for name, args := range map[string][]string{
		"lint":            {"-r", "first.yaml"},
		"test":            {"-r", "first.yaml", "-e", "entity.yaml"},
		"validate-update": {"-b", "before.yaml", "-a", "after.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := CmdRuleType()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append(append([]string{name}, args...), "second.yaml"))

			require.ErrorContains(t, cmd.Execute(), `unknown command "second.yaml" for "ruletype `+name+`"`)
		})
	}
}

func TestRuleTypeInputsAreReleased(t *testing.T) {
	t.Parallel()

	// Windows rejects removal while a reader still has the file open.
	writeInput := func(t *testing.T, contents string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "input.yaml")
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
		return path
	}

	t.Run("invalid rule type", func(t *testing.T) {
		t.Parallel()
		path := writeInput(t, "def: [")
		_, err := readRuleTypeFromFile(path)
		require.ErrorContains(t, err, "error parsing rule type")
		require.NoError(t, os.Remove(path))
	})

	t.Run("provider config", func(t *testing.T) {
		t.Parallel()
		path := writeInput(t, "owner: example")
		config, err := readProviderConfig(path)
		require.NoError(t, err)
		require.JSONEq(t, `{"owner":"example"}`, string(config))
		require.NoError(t, os.Remove(path))
	})

	t.Run("missing second data source", func(t *testing.T) {
		t.Parallel()
		path := writeInput(t, "name: first")
		_, err := getDataSourceFiles([]string{path, path + ".missing"})
		require.ErrorIs(t, err, os.ErrNotExist)
		require.NoError(t, os.Remove(path))
	})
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

//nolint:paralleltest // remediateFlagsCmd sets TEST_AUTH_TOKEN with t.Setenv
func TestTestCmdRunRegoVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	t.Cleanup(srv.Close)

	const ruleType = `version: v1
type: rule-type
name: another_rule
def:
  in_entity: repository
  rule_schema: {}
  ingest:
    type: rest
    rest:
      endpoint: /status
      parse: json
  eval:
    type: rego
    rego:
      type: deny-by-default
      def: |
        package minder
`
	for name, policy := range map[string]string{
		"V1 without import": "        default allow := false\n        allow if input.ingested.ok\n",
		"V0 only":           "        default allow = false\n        allow { input.ingested.ok }\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			rulePath := filepath.Join(dir, "another_rule.yaml")
			require.NoError(t, os.WriteFile(rulePath, []byte(ruleType+policy), 0o600))
			config := filepath.Join(dir, "provider.yaml")
			require.NoError(t, os.WriteFile(config, []byte("github:\n  endpoint: "+srv.URL+"/\n"), 0o600))

			// The profile from remediateFlagsCmd has a rule of type another_rule.
			cmd := remediateFlagsCmd(t)
			cmd.SetContext(t.Context())
			var out bytes.Buffer
			cmd.SetOut(&out)
			require.NoError(t, cmd.Flags().Set("rule-type", rulePath))
			require.NoError(t, cmd.Flags().Set("provider-config", config))

			require.NoError(t, testCmdRun(cmd, nil))
			require.Contains(t, out.String(), "The rule type is valid and the entity conforms to it")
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

func TestReadRuleTypeFromFile(t *testing.T) {
	t.Parallel()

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

func newTestGitHubProvider(t *testing.T, baseURL string) provifv1.Provider {
	t.Helper()

	endpoint := baseURL + "/"
	prov, err := clients.NewRestClient(
		&minderv1.GitHubProviderConfig{},
		nil,
		nil,
		&ratecache.NoopRestClientCache{},
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"",
	)
	require.NoError(t, err)
	endpointURL, err := url.Parse(endpoint)
	require.NoError(t, err)
	prov.TestAccessToClient().BaseURL = endpointURL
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

	defaultLogger := zerolog.DefaultContextLogger
	err = runEvaluationForRules(
		cmd, eng, ewp, profSel,
		db.RemediationStatusTypesSkipped, json.RawMessage(`{}`),
		frags, actionEngine, prov,
	)
	require.ErrorIs(t, err, v1interfaces.ErrEvaluationFailed)
	require.Same(t, defaultLogger, zerolog.DefaultContextLogger, "evaluating a rule must not replace the default logger")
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

func TestRunEvaluationForRulesFatalRemediationError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		allow           bool
		remediate       *minderv1.RuleType_Definition_Remediate
		remStatus       db.RemediationStatusTypes
		remMeta         json.RawMessage
		wantErrIs       []error
		wantErrContains string
		wantConformMsg  bool
	}{
		{
			name:  "eval passes and fatal remediation error fails command",
			allow: true,
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "issue",
				Issue: &minderv1.RuleType_Definition_Remediate_IssueRemediation{
					Title: "Fix rule",
					Body:  "Details",
				},
			},
			remStatus:       db.RemediationStatusTypesPending,
			remMeta:         json.RawMessage(`{"issue_number": 42}`),
			wantErrIs:       []error{engerrors.ErrActionFailed},
			wantErrContains: "remediation failed with fatal error",
			wantConformMsg:  false,
		},
		{
			name:  "eval fails and fatal remediation error preserves both errors",
			allow: false,
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "issue",
				Issue: &minderv1.RuleType_Definition_Remediate_IssueRemediation{
					Title: "Fix rule",
					Body:  "Details",
				},
			},
			remStatus:       db.RemediationStatusTypesSkipped,
			remMeta:         json.RawMessage(`{}`),
			wantErrIs:       []error{v1interfaces.ErrEvaluationFailed, engerrors.ErrActionFailed},
			wantErrContains: "error evaluating rule type",
			wantConformMsg:  false,
		},
		{
			name:  "eval passes and skipped remediation succeeds",
			allow: true,
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "issue",
				Issue: &minderv1.RuleType_Definition_Remediate_IssueRemediation{
					Title: "Fix rule",
					Body:  "Details",
				},
			},
			remStatus:      db.RemediationStatusTypesPending,
			remMeta:        json.RawMessage(`{}`),
			wantConformMsg: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/status" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"protected": true}`))
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)

			prov := newTestGitHubProvider(t, srv.URL)
			rootProject := "00000000-0000-0000-0000-000000000002"
			regoDef := "package minder\nimport rego.v1\ndefault allow := false\n"
			if tt.allow {
				regoDef = "package minder\nimport rego.v1\ndefault allow := true\n"
			}
			rt := &minderv1.RuleType{
				Name: "fatal_remediate_rule",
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
							Def:  regoDef,
						},
					},
					Remediate: tt.remediate,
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

			frags := []*minderv1.Profile_Rule{{Type: rt.Name, Def: &structpb.Struct{}}}
			err = runEvaluationForRules(
				cmd, eng, ewp, profSel,
				tt.remStatus, tt.remMeta,
				frags, actionEngine, prov,
			)

			if len(tt.wantErrIs) == 0 {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErrContains)
				for _, target := range tt.wantErrIs {
					require.ErrorIs(t, err, target)
				}
			}

			output := out.String()
			require.NotContains(t, output, "Remediation failed with fatal error")

			if tt.wantConformMsg {
				require.Contains(t, output, "The rule type is valid and the entity conforms to it\n")
			} else {
				require.NotContains(t, output, "The rule type is valid and the entity conforms to it")
			}
		})
	}
}
