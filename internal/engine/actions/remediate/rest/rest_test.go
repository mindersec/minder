// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package rest provides tests for the REST remediation engine
// we use the package rest directly because we need to test non-exported symbols
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/github/clients"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/gitlab"
	"github.com/mindersec/minder/internal/providers/ratecache"
	"github.com/mindersec/minder/internal/providers/telemetry"
	"github.com/mindersec/minder/internal/providers/testproviders"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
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
	if body != nil {
		if err := json.NewEncoder(buf).Encode(body); err != nil {
			return nil, err
		}
	}
	return p.RESTProvider.NewRequest(method, endpoint, buf)
}

// serverTransport is an HttpClientMetrics that puts provider clients on the
// test server's own transport instead of http.DefaultTransport. Every
// httptest.Server.Close() closes http.DefaultTransport's idle connections, so
// parallel tests sharing it can break each other's requests.
type serverTransport struct {
	srv *httptest.Server
}

func (s serverTransport) NewDurationRoundTripper(
	wrapped http.RoundTripper, _ db.ProviderType,
) (http.RoundTripper, error) {
	// The GitHub client wraps its transport to add the token.
	if t, ok := wrapped.(*oauth2.Transport); ok {
		t.Base = s.srv.Client().Transport
		return t, nil
	}
	return s.srv.Client().Transport, nil
}

func testGithubProvider(srv *httptest.Server, basePath string) (provifv1.REST, error) {
	baseURL := srv.URL + basePath
	if !strings.HasSuffix(baseURL, "/") {
		baseURL = baseURL + "/"
	}

	prov, err := clients.NewRestClient(
		&pb.GitHubProviderConfig{},
		nil,
		nil,
		&ratecache.NoopRestClientCache{},
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(serverTransport{srv}),
		properties.NewPropertyFetcherFactory(),
		"",
	)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	prov.TestAccessToClient().BaseURL = base

	return prov, nil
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
		wantSkipped     bool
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
				assert.Empty(t, request.Header.Get("Content-Type"), "unexpected Content-Type on bodyless request")

				rawBody, err := io.ReadAll(request.Body)
				assert.NoError(t, err, "unexpected error reading body")
				assert.Empty(t, rawBody, "expected empty request body")

				writer.WriteHeader(http.StatusOK)
			},
			wantErr: false,
		},
		{
			name: "valid remediate with DELETE and whitespace-only body sends no body",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/vulnerability-alerts",
					Method:   http.MethodDelete,
					Body:     proto.String("   \n\t "),
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
			},
			testHandler: func(writer http.ResponseWriter, request *http.Request) {
				defer request.Body.Close()

				assert.Equal(t, "/repos/OwnerVar/NameVar/vulnerability-alerts", request.URL.Path, "unexpected path")
				assert.Equal(t, http.MethodDelete, request.Method, "unexpected method")
				assert.Empty(t, request.Header.Get("Content-Type"), "unexpected Content-Type on bodyless request")

				rawBody, err := io.ReadAll(request.Body)
				assert.NoError(t, err, "unexpected error reading body")
				assert.Empty(t, rawBody, "expected empty request body")

				writer.WriteHeader(http.StatusNoContent)
			},
			wantErr: false,
		},
		{
			name: "valid remediate with JSON array body",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/issues/1/labels",
					Method:   http.MethodPut,
					Body:     proto.String(`["security", "{{.Profile.label}}"]`),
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
					"label": "compliance",
				},
			},
			testHandler: func(writer http.ResponseWriter, request *http.Request) {
				defer request.Body.Close()

				assert.Equal(t, "/repos/OwnerVar/NameVar/issues/1/labels", request.URL.Path, "unexpected path")
				assert.Equal(t, http.MethodPut, request.Method, "unexpected method")
				assert.Equal(t, "application/json", request.Header.Get("Content-Type"), "unexpected Content-Type")

				var labels []string
				err := json.NewDecoder(request.Body).Decode(&labels)
				assert.NoError(t, err, "unexpected error decoding array body")
				assert.Equal(t, []string{"security", "compliance"}, labels)

				writer.WriteHeader(http.StatusOK)
			},
			wantErr: false,
		},
		{
			name: "invalid JSON body returns error without sending request",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/actions/permissions",
					Method:   http.MethodPatch,
					Body:     proto.String(`{"enabled": true,}`),
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:  "OwnerVar",
					Name:   "NameVar",
					RepoId: 456,
				},
			},
			testHandler: func(_ http.ResponseWriter, _ *http.Request) {
				assert.Fail(t, "unexpected request")
			},
			wantErr:         true,
			wantErrContains: "cannot unmarshal body",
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
			wantErr: false,
		},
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
			wantSkipped: true,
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
		{
			name: "endpoint template fails to execute",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{ .Params.missing }}",
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent:       &pb.Repository{Owner: "OwnerVar", Name: "NameVar"},
				params:    map[string]any{},
			},
			testHandler: func(_ http.ResponseWriter, _ *http.Request) {
				assert.Fail(t, "no request should be sent")
			},
			wantErr:         true,
			wantErrContains: "cannot execute endpoint template",
		},
		{
			name: "body template fails to execute",
			newRemArgs: newRestRemediateArgs{
				restCfg: &pb.RestType{
					Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}",
					Body:     proto.String(`{"value": "{{ .Params.missing }}"}`),
				},
			},
			remArgs: remediateArgs{
				remAction: models.ActionOptOn,
				ent:       &pb.Repository{Owner: "OwnerVar", Name: "NameVar"},
				params:    map[string]any{},
			},
			testHandler: func(_ http.ResponseWriter, _ *http.Request) {
				assert.Fail(t, "no request should be sent")
			},
			wantErr:         true,
			wantErrContains: "cannot execute body template",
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
					serverTransport{testServer},
					credentials.NewGitHubTokenCredential("token"),
				)
				provider = jsonBodyRESTProvider{restProvider}
			} else {
				provider, err = testGithubProvider(testServer, "")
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
			if tt.wantSkipped {
				require.ErrorIs(t, err, engerrors.ErrActionSkipped)
				require.Nil(t, retMeta, "expected nil metadata")
				return
			}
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

// A rule type tells the remediation there is nothing to do by rendering an
// empty method, for example when its evaluation output is {}. That is a skip:
// no request, and the remediation isn't recorded as an error.
func TestRestRemediateEmptyMethodSkips(t *testing.T) {
	t.Parallel()

	const methodFromOutput = `{{ with index .EvalResultOutput "method" }}{{ . }}{{ end }}`

	tests := []struct {
		name        string
		method      string
		output      map[string]any
		action      models.ActionOpt
		wantSkipped bool
		wantMethod  string
	}{
		{name: "empty output skips", method: methodFromOutput, output: map[string]any{}, action: models.ActionOptOn, wantSkipped: true},
		{name: "empty output skips a dry run", method: methodFromOutput, output: map[string]any{}, action: models.ActionOptDryRun, wantSkipped: true},
		{name: "whitespace-only method skips", method: "  {{ with index .EvalResultOutput \"method\" }}{{ . }}{{ end }}\n", output: map[string]any{}, action: models.ActionOptOn, wantSkipped: true},
		{name: "method from the output is sent", method: methodFromOutput, output: map[string]any{"method": "POST"}, action: models.ActionOptOn, wantMethod: http.MethodPost},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod string
			testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer testServer.Close()

			provider, err := testGithubProvider(testServer, "")
			require.NoError(t, err)
			engine, err := NewRestRemediate(TestActionTypeValid, &pb.RestType{
				Method:   tt.method,
				Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}/rulesets",
				Body:     &simpleBodyTemplate,
			}, provider, tt.action)
			require.NoError(t, err)

			evalParams := &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}}
			evalParams.SetEvalResult(&engif.EvaluationResult{Output: tt.output})

			_, err = engine.Do(context.Background(), interfaces.ActionCmdOn,
				&pb.Repository{Owner: "Foo", Name: "Bar", RepoId: 123}, evalParams, nil)

			if tt.wantSkipped {
				require.ErrorIs(t, err, engerrors.ErrActionSkipped)
				require.Empty(t, gotMethod, "no request may be sent")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantMethod, gotMethod)
		})
	}
}

func TestRestRemediateDryRunMatchesRealRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		method          string
		basePath        string
		endpoint        string
		body            string
		useGitLab       bool
		wantNoGHHeaders bool
		wantNoBody      bool
	}{
		{
			name:     "github query string, lowercase method, and re-encoded JSON body",
			method:   "patch",
			basePath: "/api/v3/",
			endpoint: "repos/OwnerVar/NameVar/rulesets?enforce=true&mode=strict",
			body:     `{ "z_key": "a&b", "a_key": 1 }`,
		},
		{
			name:       "github empty body sends and prints no body",
			method:     http.MethodPut,
			basePath:   "/api/v3/",
			endpoint:   "repos/OwnerVar/NameVar/branches/main/protection/required_signatures",
			body:       "",
			wantNoBody: true,
		},
		{
			name:       "github whitespace-only body sends and prints no body",
			method:     http.MethodPut,
			basePath:   "/api/v3/",
			endpoint:   "repos/OwnerVar/NameVar/branches/main/protection/required_signatures",
			body:       " \n\t ",
			wantNoBody: true,
		},
		{
			name:     "github JSON array body is sent and printed",
			method:   http.MethodPut,
			basePath: "/api/v3/",
			endpoint: "repos/OwnerVar/NameVar/topics",
			body:     `[ "go", "security" ]`,
		},
		{
			name:     "github leading slash resolves against host on GHES base",
			method:   http.MethodPatch,
			basePath: "/api/v3/",
			endpoint: "/repos/OwnerVar/NameVar/actions/permissions?scope=repo",
			body:     `{"enabled":true}`,
		},
		{
			name:            "gitlab preserves query, redacts token, and omits GitHub headers",
			method:          http.MethodPost,
			basePath:        "/api/v4/",
			endpoint:        "projects/42/protected_branches?name=main",
			body:            `{ "push_access_level": 40, "allow_force_push": false }`,
			useGitLab:       true,
			wantNoGHHeaders: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotMethod, gotRequestURI, gotBody string
			var gotAccept, gotContentType, gotAPIVersion string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotRequestURI = r.URL.RequestURI()
				gotAccept = r.Header.Get("Accept")
				gotContentType = r.Header.Get("Content-Type")
				gotAPIVersion = r.Header.Get("X-GitHub-Api-Version")
				b, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				gotBody = strings.TrimRight(string(b), "\r\n")
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			const gitlabSecret = "glpat-super-secret-token"
			var provider provifv1.REST
			var err error
			if tt.useGitLab {
				provider, err = gitlab.New(
					// oauth2 builds the client on top of the one in the context.
					context.WithValue(context.Background(), oauth2.HTTPClient, srv.Client()),
					credentials.NewGitLabTokenCredential(gitlabSecret),
					&pb.GitLabProviderConfig{Endpoint: srv.URL + tt.basePath},
					"https://minder.example.com/webhook",
					"secret",
					serverconfig.GitConfig{},
				)
			} else {
				provider, err = testGithubProvider(srv, tt.basePath)
			}
			require.NoError(t, err)

			cfg := &pb.RestType{
				Method:   tt.method,
				Endpoint: tt.endpoint,
			}
			if tt.body != "" {
				bodyCopy := tt.body
				cfg.Body = &bodyCopy
			}

			onRem, err := NewRestRemediate(TestActionTypeValid, cfg, provider, models.ActionOptOn)
			require.NoError(t, err)
			require.NoError(t, onRem.run(context.Background(), tt.method, tt.endpoint, []byte(tt.body)))

			dryRem, err := NewRestRemediate(TestActionTypeValid, cfg, provider, models.ActionOptDryRun)
			require.NoError(t, err)
			curlCmd, err := dryRem.renderDryRunCurl(context.Background(), tt.method, tt.endpoint, []byte(tt.body))
			require.NoError(t, err)

			wantURL := srv.URL + gotRequestURI
			assert.Contains(t, curlCmd, "curl -L -X "+gotMethod+" \\")
			assert.Contains(t, curlCmd, "'"+wantURL+"'")
			assert.NotContains(t, curlCmd, "%3F")
			assert.Contains(t, curlCmd, "-H 'Accept: "+gotAccept+"'")
			assert.Contains(t, curlCmd, `-H "Authorization: Bearer $TOKEN"`)
			if tt.wantNoBody {
				assert.Empty(t, gotBody)
				assert.Empty(t, gotContentType)
				assert.NotContains(t, curlCmd, "-d ")
				assert.NotContains(t, curlCmd, "Content-Type")
			} else {
				assert.NotEmpty(t, gotBody)
				assert.Contains(t, curlCmd, "-H 'Content-Type: "+gotContentType+"'")
				assert.Contains(t, curlCmd, "-d '"+gotBody+"'")
			}
			if tt.wantNoGHHeaders {
				assert.NotContains(t, curlCmd, "X-Github-Api-Version")
				assert.NotContains(t, curlCmd, "vnd.github")
				assert.NotContains(t, curlCmd, gitlabSecret)
			} else {
				assert.Contains(t, curlCmd, "-H 'X-Github-Api-Version: "+gotAPIVersion+"'")
			}
		})
	}
}

func TestRestRemediateDryRunRejectsInvalidJSONBody(t *testing.T) {
	t.Parallel()

	for _, badBody := range []string{"not-json", `{"unterminated": `} {
		t.Run(badBody, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				assert.Fail(t, "dry run must not send HTTP requests")
			}))
			defer srv.Close()

			provider, err := testGithubProvider(srv, "")
			require.NoError(t, err)

			bodyCopy := badBody
			rem, err := NewRestRemediate(TestActionTypeValid, &pb.RestType{
				Endpoint: "repos/o/r",
				Body:     &bodyCopy,
			}, provider, models.ActionOptDryRun)
			require.NoError(t, err)

			_, err = rem.Do(
				context.Background(),
				interfaces.ActionCmdOn,
				&pb.Repository{Owner: "o", Name: "r"},
				&interfaces.EvalStatusParams{Rule: &models.RuleInstance{}},
				nil,
			)
			require.ErrorContains(t, err, "cannot unmarshal body")
		})
	}
}

func TestRestRemediateDoNothingPreservesStatus(t *testing.T) {
	t.Parallel()

	rem, err := NewRestRemediate(TestActionTypeValid, &pb.RestType{Endpoint: "repos/o/r"}, nil, models.ActionOptOn)
	require.NoError(t, err)

	meta := json.RawMessage(`{"pending":true}`)
	params := &interfaces.EvalStatusParams{
		Rule: &models.RuleInstance{},
		EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{
			RemStatus:   db.RemediationStatusTypesPending,
			RemMetadata: meta,
		},
	}

	gotMeta, err := rem.Do(context.Background(), interfaces.ActionCmdDoNothing,
		&pb.Repository{Owner: "o", Name: "r"}, params, nil)
	require.ErrorIs(t, err, engerrors.ErrActionPending)
	require.Equal(t, meta, gotMeta)

	// A failed remediation keeps its original failure details during cooloff.
	params.EvalStatusFromDb = &db.ListRuleEvaluationsByProfileIdRow{
		RemStatus:   db.RemediationStatusTypesError,
		RemDetails:  "upstream rate limit",
		RemMetadata: meta,
	}
	gotMeta, err = rem.Do(context.Background(), interfaces.ActionCmdDoNothing,
		&pb.Repository{Owner: "o", Name: "r"}, params, nil)
	require.EqualError(t, err, "upstream rate limit")
	require.Equal(t, meta, gotMeta)
}
