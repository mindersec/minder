// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package rest provides tests for the REST remediation engine
// we use the package rest directly because we need to test non-exported symbols
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/github/clients"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/ratecache"
	"github.com/mindersec/minder/internal/providers/telemetry"
	"github.com/mindersec/minder/internal/providers/testproviders"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	engif "github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

var (
	simpleBodyTemplate                         = "{\"foo\": \"bar\"}"
	bodyTemplateWithVars                       = `{ "enabled": true, "allowed_actions": "{{.Profile.allowed_actions}}" }`
	invalidBodyTemplate                        = "{\"foo\": {{bar}"
	TestActionTypeValid  interfaces.ActionType = "remediate-test"
)

// jsonBodyRESTProvider wraps the test REST provider so the map body
// produced by run() is accepted as JSON. Its Do still returns non-2xx
// responses without an error, mirroring providers such as GitLab, so
// tests can exercise the status-code translation in run().
type jsonBodyRESTProvider struct {
	*testproviders.RESTProvider
}

func (p jsonBodyRESTProvider) NewRequest(method, endpoint string, body any) (*http.Request, error) {
	buf := new(bytes.Buffer)
	if err := json.NewEncoder(buf).Encode(body); err != nil {
		return nil, err
	}
	return p.RESTProvider.NewRequest(method, endpoint, buf)
}

func testGithubProvider(baseURL string) (provifv1.REST, error) {
	if !strings.HasSuffix(baseURL, "/") {
		baseURL = baseURL + "/"
	}

	return clients.NewRestClient(
		&pb.GitHubProviderConfig{
			Endpoint: &baseURL,
		},
		nil,
		nil,
		&ratecache.NoopRestClientCache{},
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"",
	)
}

func TestNewRestRemediate(t *testing.T) {
	t.Parallel()

	type args struct {
		restCfg    *pb.RestType
		actionType interfaces.ActionType
	}
	tests := []struct {
		name      string
		args      args
		errString string
	}{
		{
			name: "invalid action type",
			args: args{
				restCfg: &pb.RestType{
					Endpoint: "/repos/Foo/Bar",
					Body:     &simpleBodyTemplate,
				},
				actionType: "",
			},
			errString: "action type cannot be empty",
		},
		{
			name: "valid rest remediatior",
			args: args{
				restCfg: &pb.RestType{
					Endpoint: "/repos/Foo/Bar",
					Body:     &simpleBodyTemplate,
				},
				actionType: TestActionTypeValid,
			},
		},
		{
			name: "nondefault method",
			args: args{
				restCfg: &pb.RestType{
					Endpoint: "/repos/Foo/Bar",
					Body:     &simpleBodyTemplate,
					Method:   "POST",
				},
				actionType: TestActionTypeValid,
			},
		},
		{
			name: "invalid endpoint template",
			args: args{
				restCfg: &pb.RestType{
					Endpoint: "/{{ .repos/Foo/Bar",
					Body:     &simpleBodyTemplate,
				},
				actionType: TestActionTypeValid,
			},
			errString: "invalid endpoint: cannot parse template:",
		},
		{
			name: "invalid body template",
			args: args{
				restCfg: &pb.RestType{
					Endpoint: "/repos/Foo/Bar",
					Body:     &invalidBodyTemplate,
				},
				actionType: TestActionTypeValid,
			},
			errString: "invalid body: cannot parse template:",
		},
		{
			name: "invalid method template",
			args: args{
				restCfg: &pb.RestType{
					// No {{end}}
					Method:   "{{if .EvalResultOutput.doPatch}}patch{{else}}put",
					Endpoint: "/graphql",
					Body:     &simpleBodyTemplate,
				},
				actionType: TestActionTypeValid,
			},
			errString: "invalid method: cannot parse template:",
		},
	}
	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			restProvider, err := testproviders.NewRESTProvider(
				&pb.RESTProviderConfig{
					BaseUrl: proto.String("https://api.github.com/"),
				},
				telemetry.NewNoopMetrics(),
				credentials.NewGitHubTokenCredential("token"),
			)
			require.NoError(t, err)

			got, err := NewRestRemediate(
				tt.args.actionType, tt.args.restCfg, restProvider, models.ActionOptOn)
			if tt.errString != "" {
				require.Error(t, err, "expected error")
				require.ErrorContains(t, err, tt.errString)
				require.Nil(t, got, "expected nil")
				return
			}

			require.NoError(t, err, "unexpected error")
			require.NotNil(t, got, "expected non-nil")
			methodBytes := new(bytes.Buffer)
			require.NoError(t, got.method.Execute(context.Background(), methodBytes, nil, 10))
			// We don't actually do any template evaluation here, just check that pass-through worked
			if tt.args.restCfg.Method != "" {
				require.Equal(t, tt.args.restCfg.Method, methodBytes.String())
			}
		})
	}
}

func TestRestRemediate(t *testing.T) {
	t.Parallel()

	type remediateArgs struct {
		remAction models.ActionOpt
		ent       protoreflect.ProtoMessage
		pol       map[string]any
		params    map[string]any
		output    any
	}

	type newRestRemediateArgs struct {
		restCfg *pb.RestType
	}

	tests := []struct {
		name            string
		newRemArgs      newRestRemediateArgs
		remArgs         remediateArgs
		testHandler     http.HandlerFunc
		useRESTProvider bool
		wantErr         bool
		wantErrContains string
	}{
		{
			name: "valid remediate",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/actions/permissions",
					Body:     &bodyTemplateWithVars,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
				pol: map[string]any{
					"allowed_actions": "selected",
				},
			},
			testHandler: func(writer http.ResponseWriter, request *http.Request) {
				assert.Equal(t, "/repos/OwnerVar/NameVar/actions/permissions", request.URL.Path, "unexpected path")
				assert.Equal(t, http.MethodPatch, request.Method, "unexpected method")

				var requestBody struct {
					Enabled        bool   `json:"enabled"`
					AllowedActions string `json:"allowed_actions"`
				}

				err := json.NewDecoder(request.Body).Decode(&requestBody)
				assert.NoError(t, err, "unexpected error decoding body")
				assert.Equal(t, true, requestBody.Enabled, "unexpected enabled")
				assert.Equal(t, "selected", requestBody.AllowedActions, "unexpected allowed actions")

				defer request.Body.Close()
				writer.WriteHeader(http.StatusOK)
			},
			wantErr: false,
		},
		{
			name: "valid remediate with PUT and no body",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: `/repos/{{.Entity.Owner}}/{{.Entity.Name}}/branches/{{ index .Params "branch" }}/protection/required_signatures`,
					Method:   http.MethodPut,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			testHandler: func(writer http.ResponseWriter, request *http.Request) {
				defer request.Body.Close()

				assert.Equal(t, "/repos/OwnerVar/NameVar/branches/main/protection/required_signatures", request.URL.Path, "unexpected path")
				assert.Equal(t, http.MethodPut, request.Method, "unexpected method")

				var requestBody struct{}
				err := json.NewDecoder(request.Body).Decode(&requestBody)
				assert.NoError(t, err, "unexpected error reading body")

				writer.WriteHeader(http.StatusOK)
			},
			wantErr: false,
		},
		{
			name: "valid remediate expanding a branch from parameters",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: `/repos/{{.Entity.Owner}}/{{.Entity.Name}}/branches/{{ index .Params "branch" }}/protection`,
					Body:     &bodyTemplateWithVars,
					Method:   http.MethodPut,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
				pol: map[string]any{
					"allowed_actions": "selected",
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			testHandler: func(writer http.ResponseWriter, request *http.Request) {
				assert.Equal(t, "/repos/OwnerVar/NameVar/branches/main/protection", request.URL.Path, "unexpected path")
				assert.Equal(t, http.MethodPut, request.Method, "unexpected method")

				var requestBody struct {
					Enabled        bool   `json:"enabled"`
					AllowedActions string `json:"allowed_actions"`
				}

				err := json.NewDecoder(request.Body).Decode(&requestBody)
				assert.NoError(t, err, "unexpected error decoding body")
				assert.Equal(t, true, requestBody.Enabled, "unexpected enabled")
				assert.Equal(t, "selected", requestBody.AllowedActions, "unexpected allowed actions")

				defer request.Body.Close()
				writer.WriteHeader(http.StatusOK)
			},
			wantErr: false,
		},
		{
			name: "PUT or POST on Eval Output",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Method:   `{{if .EvalResultOutput.Id}}PUT{{else}}POST{{end}}`,
					Endpoint: `/repos/{{.Entity.Owner}}/{{.Entity.Name}}/rulesets{{if .EvalResultOutput.Id}}/{{ .EvalResultOutput.Id }}{{end}}`,
					Body:     &bodyTemplateWithVars,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
				pol: map[string]any{
					"allowed_actions": "selected",
				},
				params: map[string]any{
					"branch": "main",
				},
				output: map[string]any{"Id": "1234"},
			},
			testHandler: func(writer http.ResponseWriter, request *http.Request) {
				assert.Equal(t, "/repos/OwnerVar/NameVar/rulesets/1234", request.URL.Path, "unexpected path")
				assert.Equal(t, http.MethodPut, request.Method, "unexpected method")

				var requestBody struct {
					Enabled        bool   `json:"enabled"`
					AllowedActions string `json:"allowed_actions"`
				}

				err := json.NewDecoder(request.Body).Decode(&requestBody)
				assert.NoError(t, err, "unexpected error decoding body")
				assert.Equal(t, true, requestBody.Enabled, "unexpected enabled")
				assert.Equal(t, "selected", requestBody.AllowedActions, "unexpected allowed actions")

				defer request.Body.Close()
				writer.WriteHeader(http.StatusOK)
			},
			wantErr: false},
		{
			name: "valid dry run",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/actions/permissions",
					Body:     &bodyTemplateWithVars,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptDryRun,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
				pol: map[string]any{
					"allowed_actions": "selected",
				},
			},
			testHandler: func(_ http.ResponseWriter, _ *http.Request) {
				assert.Fail(t, "unexpected request")
			},
			wantErr: false,
		},
		{
			name: "remediate http handler error",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/actions/permissions",
					Body:     &bodyTemplateWithVars,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
				pol: map[string]any{
					"allowed_actions": "selected",
				},
			},
			testHandler: func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(http.StatusForbidden)
				_, err := writer.Write([]byte("forbidden"))
				assert.NoError(t, err, "unexpected error writing response")
			},
			wantErr: true,
		},
		{
			name: "invalid remediate action",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/Foo/Bar",
					Body:     &simpleBodyTemplate,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptUnknown,
				ent: &pb.Repository{
					Owner:  "Foo",
					Name:   "Bar",
					RepoId: 123,
				},
				pol: map[string]any{
					"enabled": true,
				},
			},
			wantErr: true,
		},
		{
			// The generic REST provider returns the response as-is for
			// non-2xx statuses, so the status-code translation in run()
			// is what has to surface the failure reason.
			name: "non-2xx response surfaces the HTTP status",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/Foo/Bar",
					Body:     &simpleBodyTemplate,
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "Foo",
					Name:   "Bar",
					RepoId: 123,
				},
				pol: map[string]any{
					"enabled": true,
				},
			},
			testHandler: func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(http.StatusForbidden)
			},
			useRESTProvider: true,
			wantErr:         true,
			wantErrContains: "HTTP status 403: forbidden",
		},
	}
	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			testServer := httptest.NewServer(tt.testHandler)
			defer testServer.Close()
			var provider provifv1.REST
			var err error
			if tt.useRESTProvider {
				var restProvider *testproviders.RESTProvider
				restProvider, err = testproviders.NewRESTProvider(
					&pb.RESTProviderConfig{
						BaseUrl: proto.String(testServer.URL + "/"),
					},
					telemetry.NewNoopMetrics(),
					credentials.NewGitHubTokenCredential("token"),
				)
				provider = jsonBodyRESTProvider{restProvider}
			} else {
				provider, err = testGithubProvider(testServer.URL)
			}
			require.NoError(t, err)
			engine, err := NewRestRemediate(
				TestActionTypeValid, tt.newRemArgs.restCfg, provider, tt.remArgs.remAction)
			require.NoError(t, err, "unexpected error creating remediate engine")
			require.NotNil(t, engine, "expected non-nil remediate engine")

			evalParams := &interfaces.EvalStatusParams{
				Rule: &models.RuleInstance{
					Def:    tt.remArgs.pol,
					Params: tt.remArgs.params,
				},
			}
			if tt.remArgs.output != nil {
				res := engif.EvaluationResult{
					Output: tt.remArgs.output,
				}
				evalParams.SetEvalResult(&res)
			}

			retMeta, err := engine.Do(
				context.Background(), interfaces.ActionCmdOn, tt.remArgs.ent,
				evalParams, nil)
			if tt.wantErr {
				require.Error(t, err, "expected error")
				require.Nil(t, retMeta, "expected nil metadata")
				if tt.wantErrContains != "" {
					require.ErrorContains(t, err, tt.wantErrContains)
				}
				return
			}

			require.NoError(t, err, "unexpected error creating remediate engine")
		})
	}
}

func TestRestRemediateDryRunPlan(t *testing.T) {
	t.Parallel()

	repo := &pb.Repository{Owner: "OwnerVar", Name: "NameVar", RepoId: 456}

	tests := []struct {
		name            string
		baseURL         string
		restCfg         *pb.RestType
		pol             map[string]any
		wantErrContains string
		wantPlan        *interfaces.RequestPlan
	}{
		{
			name:    "default method with templated body",
			baseURL: "https://api.github.com/",
			restCfg: &pb.RestType{
				Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/actions/permissions",
				Body:     &bodyTemplateWithVars,
			},
			pol: map[string]any{"allowed_actions": "selected"},
			wantPlan: &interfaces.RequestPlan{
				Method: http.MethodPatch,
				URL:    "https://api.github.com/repos/OwnerVar/NameVar/actions/permissions",
				Body:   json.RawMessage(`{"allowed_actions":"selected","enabled":true}`),
			},
		},
		{
			name:    "method is upper-cased like the real request",
			baseURL: "https://api.github.com/",
			restCfg: &pb.RestType{
				Method:   "put",
				Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/vulnerability-alerts",
			},
			wantPlan: &interfaces.RequestPlan{
				Method: http.MethodPut,
				URL:    "https://api.github.com/repos/OwnerVar/NameVar/vulnerability-alerts",
			},
		},
		{
			name:    "base URL path is kept",
			baseURL: "https://ghe.example.com/api/v3/",
			restCfg: &pb.RestType{
				Method:   http.MethodDelete,
				Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/branches/main/protection",
			},
			wantPlan: &interfaces.RequestPlan{
				Method: http.MethodDelete,
				URL:    "https://ghe.example.com/api/v3/repos/OwnerVar/NameVar/branches/main/protection",
			},
		},
		{
			name:    "body that is not JSON fails like the real request",
			baseURL: "https://api.github.com/",
			restCfg: &pb.RestType{
				Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}",
				Body:     proto.String(`{"name": {{.Entity.Name}}}`),
			},
			wantErrContains: "cannot unmarshal body",
		},
		{
			name:    "body that is not a JSON object fails like the real request",
			baseURL: "https://api.github.com/",
			restCfg: &pb.RestType{
				Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/topics",
				Body:     proto.String(`["security"]`),
			},
			wantErrContains: "cannot unmarshal body",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider, err := testGithubProvider(tt.baseURL)
			require.NoError(t, err)
			engine, err := NewRestRemediate(TestActionTypeValid, tt.restCfg, provider, models.ActionOptDryRun)
			require.NoError(t, err)

			rec := &interfaces.PlanRecorder{}
			ctx := interfaces.WithPlanRecorder(context.Background(), rec)
			evalParams := &interfaces.EvalStatusParams{
				Rule: &models.RuleInstance{Def: tt.pol},
			}

			_, err = engine.Do(ctx, interfaces.ActionCmdOn, repo, evalParams, nil)
			if tt.wantErrContains != "" {
				require.ErrorContains(t, err, tt.wantErrContains)
				require.Empty(t, rec.Plans())
				return
			}
			require.NoError(t, err)
			require.Equal(t, []interfaces.Plan{{Remediation: RemediateType, Request: tt.wantPlan}}, rec.Plans())
		})
	}
}
