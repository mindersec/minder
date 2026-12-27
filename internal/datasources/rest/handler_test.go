// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cenkalti/backoff/v4"
	"github.com/google/go-github/v63/github"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/credentials"
	githubprovider "github.com/mindersec/minder/internal/providers/github"
	mock_github "github.com/mindersec/minder/internal/providers/github/mock"
	"github.com/mindersec/minder/internal/util/schemavalidate"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	mock_v1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

func Test_parseRequestBodyConfig(t *testing.T) {
	t.Parallel()

	type args struct {
		def *minderv1.RestDataSource_Def
	}
	tests := []struct {
		name          string
		args          args
		want          string
		wantFromInput bool
		errMsg        string
	}{
		{
			name: "Nil body",
			args: args{
				def: &minderv1.RestDataSource_Def{},
			},
			want: "",
		},
		{
			name: "Body as string",
			args: args{
				def: &minderv1.RestDataSource_Def{
					Body: &minderv1.RestDataSource_Def_Bodystr{Bodystr: "test body"},
				},
			},
			want: "test body",
		},
		{
			name: "Body as object",
			args: args{
				def: &minderv1.RestDataSource_Def{
					Body: &minderv1.RestDataSource_Def_Bodyobj{
						Bodyobj: &structpb.Struct{
							Fields: map[string]*structpb.Value{
								"key": structpb.NewStringValue("value"),
							},
						},
					},
				},
			},
			want: `{"key":"value"}`,
		},
		{
			name: "Body from input",
			args: args{
				def: &minderv1.RestDataSource_Def{
					Body: &minderv1.RestDataSource_Def_BodyFromField{
						BodyFromField: "key",
					},
				},
			},
			want:          "key",
			wantFromInput: true,
		},
		{
			name: "Error in body from input",
			args: args{
				def: &minderv1.RestDataSource_Def{
					Body: &minderv1.RestDataSource_Def_BodyFromField{},
				},
			},
			errMsg: "body_from_field is empty",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotFromInput, gotStr, err := parseRequestBodyConfig(tt.args.def)
			if tt.errMsg != "" {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, gotStr)
			assert.Equal(t, tt.wantFromInput, gotFromInput)
		})
	}
}

func Test_restHandler_HTTPCall(t *testing.T) {
	t.Parallel()

	type fields struct {
		endpointTmpl string
		method       string
		body         string
		headers      map[string]string
		parse        string
	}
	tests := []struct {
		name        string
		fields      fields
		args        any
		addProvider bool
		want        any
		errMsg      string
		mockStatus  int
		mockBody    string
	}{
		{
			name: "Example test case",
			fields: fields{
				endpointTmpl: "/example",
				method:       "GET",
				headers:      map[string]string{"Content-Type": "application/json"},
				// No parsing
				parse: "",
			},
			args:        map[string]any{},
			addProvider: true,
			want:        buildRestOutput(http.StatusOK, `{"key":"value"}`),
			mockStatus:  http.StatusOK,
			mockBody:    `{"key":"value"}`,
		},
		{
			name: "Invalid method",
			fields: fields{
				endpointTmpl: "/invalid-method",
				method:       "INVALID",
				headers:      map[string]string{"Content-Type": "application/json"},
				parse:        "",
			},
			args:       map[string]any{},
			want:       buildRestOutput(http.StatusMethodNotAllowed, `{"error":"method not allowed"}`),
			mockStatus: http.StatusMethodNotAllowed,
			mockBody:   `{"error":"method not allowed"}`,
		},
		{
			name: "Invalid args",
			fields: fields{
				endpointTmpl: "/invalid-args",
				method:       "GET",
			},
			args:   "wrong",
			errMsg: "args is not a map",
		},
		{
			name: "Invalid URL",
			fields: fields{
				endpointTmpl: "/missingBracket}",
				method:       "GET",
			},
			args:   map[string]any{},
			errMsg: "failed to expand token, invalid at col: 37",
		},
		{
			name: "JSON parsing",
			fields: fields{
				endpointTmpl: "/json",
				method:       "GET",
				headers:      map[string]string{"Content-Type": "application/json"},
				parse:        "json",
			},
			args:       map[string]any{},
			want:       buildRestOutput(http.StatusOK, map[string]any{"key": "value"}),
			mockStatus: http.StatusOK,
			mockBody:   `{"key":"value"}`,
		},
		{
			name: "Non-JSON response",
			fields: fields{
				endpointTmpl: "/non-json",
				method:       "GET",
				headers:      map[string]string{"Content-Type": "application/json"},
				parse:        "",
			},
			args:       map[string]any{},
			want:       buildRestOutput(http.StatusOK, "plain text response"),
			mockStatus: http.StatusOK,
			mockBody:   "plain text response",
		},
		{
			name: "Backoff requested",
			fields: fields{
				endpointTmpl: "/backoff",
			},
			args:       map[string]any{},
			mockStatus: http.StatusTooManyRequests,
			errMsg:     "rate limited",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			var provider interfaces.RESTProvider
			if tt.addProvider {
				mock := mock_v1.NewMockREST(ctrl)
				mock.EXPECT().GetBaseURL().Return("http://provider")
				provider = mock
			}

			// Create a new httptest.Server
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.mockStatus)
				_, err := w.Write([]byte(tt.mockBody))
				require.NoError(t, err)
			}))
			defer server.Close()

			// Update endpointTmpl to use the test server URL
			tt.fields.endpointTmpl = server.URL + tt.fields.endpointTmpl

			h := &restHandler{
				endpointTmpl:      tt.fields.endpointTmpl,
				method:            tt.fields.method,
				body:              tt.fields.body,
				headers:           tt.fields.headers,
				parse:             tt.fields.parse,
				testOnlyTransport: http.DefaultTransport,
				provider:          provider,
			}
			initMetrics()

			got, err := h.Call(context.Background(), nil, tt.args)
			if tt.errMsg != "" {
				assert.ErrorContains(t, err, tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_restHandler_ProviderCall(t *testing.T) {
	t.Parallel()

	type fields struct {
		endpointTmpl  string
		method        string
		body          string
		bodyFromInput bool
		headers       map[string]string
		parse         string
	}
	tests := []struct {
		name        string
		fields      fields
		args        any
		prepareMock func(provider *mock_v1.MockREST)
		want        any
		errMsg      string
	}{
		{
			name: "Example test case",
			fields: fields{
				endpointTmpl: "/example",
				method:       "GET",
				headers:      map[string]string{"Content-Type": "application/json"},
			},
			args: map[string]any{},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("GET", "http://provider/example", nil).Return(
					http.NewRequest("GET", "http://provider/example", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, req *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{"key":"value"}`)),
							Request:    req,
						}, nil
					})
			},
			want: buildRestOutput(http.StatusOK, `{"key":"value"}`),
		},
		{
			name: "Invalid method",
			fields: fields{
				endpointTmpl: "/invalid-method",
				method:       "INVALID",
				headers:      map[string]string{"Content-Type": "application/json"},
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("INVALID", "http://provider/invalid-method", nil).Return(
					http.NewRequest("INVALID", "http://provider/invalid-method", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, req *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusMethodNotAllowed,
							Body:       io.NopCloser(strings.NewReader(`{"error":"method not allowed"}`)),
							Request:    req,
						}, nil
					})
			},
			args: map[string]any{},
			want: buildRestOutput(http.StatusMethodNotAllowed, `{"error":"method not allowed"}`),
		},
		{
			name: "Failed provider Do",
			fields: fields{
				endpointTmpl: "/failure",
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("", "http://provider/failure", nil).Return(
					http.NewRequest("GET", "http://provider/failure", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ *http.Request) (*http.Response, error) {
						return nil, errors.New("failed to do request")
					}).Times(4)
			},
			args:   map[string]any{},
			errMsg: "failed to do request",
		},
		{
			name: "Static body",
			fields: fields{
				endpointTmpl: "/static-body",
				method:       "POST",
				body:         `{"static":"body"}`,
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("POST", "http://provider/static-body", nil).Return(
					http.NewRequest("POST", "http://provider/static-body", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, req *http.Request) (*http.Response, error) {
						b, err := io.ReadAll(req.Body)
						if err != nil {
							t.Logf("Failed to read body: %v", err)
							return nil, err
						}
						if string(b) != `{"static":"body"}` {
							t.Logf("Got %q", string(b))
							return nil, fmt.Errorf("request body %q does not match expected", string(b))
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{"result":"success"}`)),
							Request:    req,
						}, nil
					})
			},
			args: map[string]any{},
			want: buildRestOutput(http.StatusOK, `{"result":"success"}`),
		},
		{
			name: "Body from input object",
			fields: fields{
				endpointTmpl:  "/static-body",
				method:        "POST",
				bodyFromInput: true,
				body:          "request",
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("POST", "http://provider/static-body", nil).Return(
					http.NewRequest("POST", "http://provider/static-body", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, req *http.Request) (*http.Response, error) {
						b, err := io.ReadAll(req.Body)
						if err != nil {
							t.Logf("Failed to read body: %v", err)
							return nil, err
						}
						if string(b) != `{"count":2,"dynamic":"content"}` {
							t.Logf("Got %q", string(b))
							return nil, fmt.Errorf("request body %q does not match expected", string(b))
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{"result":"success"}`)),
							Request:    req,
						}, nil
					})
			},
			args: map[string]any{
				"request": map[string]any{
					"dynamic": "content",
					"count":   2,
				},
			},
			want: buildRestOutput(http.StatusOK, `{"result":"success"}`),
		},
		{
			name: "Body from input string",
			fields: fields{
				endpointTmpl:  "/static-body",
				method:        "POST",
				bodyFromInput: true,
				body:          "request",
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("POST", "http://provider/static-body", nil).Return(
					http.NewRequest("POST", "http://provider/static-body", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, req *http.Request) (*http.Response, error) {
						b, err := io.ReadAll(req.Body)
						if err != nil {
							t.Logf("Failed to read body: %v", err)
							return nil, err
						}
						if string(b) != `a string` {
							t.Logf("Got %q", string(b))
							return nil, fmt.Errorf("request body %q does not match expected", string(b))
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{"result":"success"}`)),
							Request:    req,
						}, nil
					})
			},
			args: map[string]any{
				"request": "a string",
			},
			want: buildRestOutput(http.StatusOK, `{"result":"success"}`),
		},
		{
			name: "Body error",
			fields: fields{
				endpointTmpl:  "/static-body",
				bodyFromInput: true,
				body:          "missing",
			},
			args:   map[string]any{},
			errMsg: `body key "missing" not found in args`,
		},
		{
			name: "Body encode error",
			fields: fields{
				endpointTmpl:  "/static-body",
				method:        "POST",
				bodyFromInput: true,
				body:          "request",
			},
			args: map[string]any{
				"request": 4,
			},
			errMsg: `body key "request" is not a string or object`,
		},
		{
			name: "NewRequest error",
			fields: fields{
				endpointTmpl: "/norequest",
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("", "http://provider/norequest", nil).Return(nil, errors.New("fail"))
			},
			args:   map[string]any{},
			errMsg: "fail",
		},
		{
			name: "Invalid body content",
			fields: fields{
				endpointTmpl: "/invalid-body",
				parse:        "json",
			},
			prepareMock: func(provider *mock_v1.MockREST) {
				provider.EXPECT().NewRequest("", "http://provider/invalid-body", nil).Return(
					http.NewRequest("GET", "http://provider/invalid-body", nil))
				provider.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, req *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{invalid json`)),
							Request:    req,
						}, nil
					})
			},
			args:   map[string]any{},
			errMsg: "cannot decode json: invalid character 'i' looking for beginning of object key string",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			provider := mock_v1.NewMockREST(ctrl)

			tt.fields.endpointTmpl = "http://provider" + tt.fields.endpointTmpl

			if tt.prepareMock != nil {
				provider.EXPECT().GetBaseURL().Return("http://provider")
				tt.prepareMock(provider)
			}

			h := &restHandler{
				endpointTmpl:  tt.fields.endpointTmpl,
				method:        tt.fields.method,
				body:          tt.fields.body,
				bodyFromInput: tt.fields.bodyFromInput,
				headers:       tt.fields.headers,
				parse:         tt.fields.parse,
				provider:      provider,
			}
			initMetrics()

			got, err := h.Call(context.Background(), nil, tt.args)
			if tt.errMsg != "" {
				assert.ErrorContains(t, err, tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_restHandler_ValidateArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		hasSchema bool
		args      any
		wantErr   bool
	}{
		{
			name:      "Valid args",
			hasSchema: true,
			args:      map[string]any{"key": "value"},
			wantErr:   false,
		},
		{
			name:      "Invalid args type",
			hasSchema: true,
			args:      "invalid_type",
			wantErr:   true,
		},
		{
			name:      "Invalid args value",
			hasSchema: true,
			args:      map[string]any{"key": 123},
			wantErr:   true,
		},
		{
			name:      "No schema",
			hasSchema: false,
			args:      map[string]any{"key": "value"},
			wantErr:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var schema *jsonschema.Schema
			if tt.hasSchema {
				var err error
				schema, err = schemavalidate.CompileSchemaFromMap(
					map[string]any{"type": "object", "properties": map[string]any{"key": map[string]any{"type": "string"}}},
				)
				require.NoError(t, err)
			}

			h := &restHandler{
				inputSchema: schema,
			}
			err := h.ValidateArgs(tt.args)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func Test_restHandler_ValidateUpdate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		inputSchema  map[string]any
		updateSchema *structpb.Struct
		wantErr      bool
	}{
		{
			name: "Valid structpb.Struct",
			inputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key": map[string]any{
						"type": "string",
					},
				},
			},
			updateSchema: func() *structpb.Struct {
				res, err := structpb.NewStruct(map[string]any{
					"type": "object",
					"properties": map[string]any{
						"key": map[string]any{
							"type": "string",
						},
						"new_key": map[string]any{
							"type": "number",
						},
					},
				})
				require.NoError(t, err)
				return res
			}(),
			wantErr: false,
		},
		{
			name: "nil update schema",
			inputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"key": map[string]any{"type": "string"}},
			},
			updateSchema: nil,
			wantErr:      true,
		},
		{
			name: "Invalid update schema",
			inputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"key": map[string]any{"type": "string"}},
			},
			updateSchema: func() *structpb.Struct {
				res, err := structpb.NewStruct(map[string]any{
					"type": 5,
				})
				require.NoError(t, err)
				return res
			}(),
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s, err := structpb.NewStruct(tt.inputSchema)
			require.NoError(t, err, "failed to create structpb.Struct")

			h := &restHandler{
				rawInputSchema: s,
			}

			// Validate that the input schema is a valid JSON schema
			_, err = schemavalidate.CompileSchemaFromMap(tt.inputSchema)
			require.NoError(t, err, "input schema is not a valid JSON schema")

			err = h.ValidateUpdate(tt.updateSchema)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// trackingCloser wraps an io.ReadCloser and records whether Close was called.
type trackingCloser struct {
	io.Reader
	closed bool
	mu     sync.Mutex
}

func (tc *trackingCloser) Close() error {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	tc.closed = true
	return nil
}

func (tc *trackingCloser) wasClosed() bool {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	return tc.closed
}

func Test_retriableDo_ClosesBodyOnRateLimit(t *testing.T) {
	t.Parallel()

	var bodies []*trackingCloser
	var mu sync.Mutex

	callCount := 0
	dofunc := func(_ *http.Request) (*http.Response, error) {
		tc := &trackingCloser{Reader: strings.NewReader("rate limit response")}
		mu.Lock()
		bodies = append(bodies, tc)
		mu.Unlock()
		callCount++
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Body:       tc,
			Request:    httptest.NewRequest(http.MethodGet, "/test", nil),
		}, nil
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	initMetrics()

	_, err := retriableDo(dofunc, req, backoff.NewConstantBackOff(0))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rate limited")

	// With maxRetries=3, we expect 4 total calls (1 initial + 3 retries).
	require.Len(t, bodies, 4, "expected 4 total HTTP attempts")

	// Every response body must have been closed.
	for i, tc := range bodies {
		assert.True(t, tc.wasClosed(), "response body from attempt %d was not closed", i)
	}
}

func Test_retriableDo(t *testing.T) {
	t.Parallel()

	transportErr := errors.New("connection reset by peer")

	type testCase struct {
		name   string
		method string
		// cancelDuringAttempt cancels the request context while the first
		// attempt is in flight, so the retry loop must stop after it.
		cancelDuringAttempt bool
		// rateLimited makes every attempt return a 429 response instead of
		// a transport error.
		rateLimited bool
		wantErr     error
		wantCalls   int
	}

	tests := []testCase{
		{
			name:                "cancelled during the first attempt, transport error",
			method:              http.MethodPost,
			cancelDuringAttempt: true,
			wantErr:             transportErr,
			wantCalls:           1,
		},
		{
			name:                "cancelled during the first attempt, 429 response",
			method:              http.MethodPost,
			cancelDuringAttempt: true,
			rateLimited:         true,
			wantErr:             context.Canceled,
			wantCalls:           1,
		},
	}
	for _, method := range []string{
		http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace,
		http.MethodPut, http.MethodDelete, http.MethodPost, http.MethodPatch,
	} {
		tests = append(tests, testCase{
			name:      "transport error " + method,
			method:    method,
			wantErr:   transportErr,
			wantCalls: maxRetries + 1,
		})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			calls := 0
			dofunc := func(req *http.Request) (*http.Response, error) {
				calls++
				if tt.cancelDuringAttempt {
					// The evaluation is cancelled while the first attempt
					// is in flight.
					cancel()
				}
				if tt.rateLimited {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Body:       io.NopCloser(strings.NewReader("rate limited")),
						Request:    req,
					}, nil
				}
				return nil, transportErr
			}

			req := httptest.NewRequest(tt.method, "/test", nil).WithContext(ctx)
			_, err := retriableDo(dofunc, req, backoff.NewConstantBackOff(0))
			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantCalls, calls)
		})
	}
}

func Test_restHandler_RetryResendsBody(t *testing.T) {
	t.Parallel()

	const payload = `{"key":"value"}`

	tests := []struct {
		name        string
		method      string
		addProvider bool
		// closeConn makes the server close the connection after the 429,
		// so net/http cannot transparently replay the request on it.
		closeConn bool
		// canceled sends the request with an already-done context.
		canceled bool
	}{
		{name: "direct HTTP GET request", method: http.MethodGet},
		{name: "direct HTTP POST request", method: http.MethodPost},
		{name: "direct HTTP PATCH request", method: http.MethodPatch},
		{
			name:      "direct HTTP request, connection closed after 429",
			method:    http.MethodPost,
			closeConn: true,
		},
		{name: "provider request", method: http.MethodPost, addProvider: true},
		{name: "canceled context is not retried", method: http.MethodGet, canceled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var mu sync.Mutex
			var received []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				require.NoError(t, err)

				mu.Lock()
				received = append(received, string(b))
				attempt := len(received)
				mu.Unlock()

				if attempt == 1 {
					if tt.closeConn {
						w.Header().Set("Connection", "close")
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, err = w.Write([]byte("ok"))
				require.NoError(t, err)
			}))
			defer server.Close()

			var provider interfaces.RESTProvider
			if tt.addProvider {
				ctrl := gomock.NewController(t)
				mock := mock_v1.NewMockREST(ctrl)
				mock.EXPECT().GetBaseURL().Return(server.URL)
				mock.EXPECT().NewRequest(tt.method, server.URL, nil).
					DoAndReturn(func(method, url string, _ any) (*http.Request, error) {
						return http.NewRequest(method, url, nil)
					})
				mock.EXPECT().Do(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, req *http.Request) (*http.Response, error) {
						return http.DefaultClient.Do(req)
					}).AnyTimes()
				provider = mock
			}

			h := &restHandler{
				endpointTmpl:      server.URL,
				method:            tt.method,
				body:              payload,
				testOnlyTransport: http.DefaultTransport,
				provider:          provider,
			}
			initMetrics()

			ctx := context.Background()
			if tt.canceled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			got, err := h.Call(ctx, nil, map[string]any{})
			if tt.canceled {
				require.ErrorIs(t, err, context.Canceled)
				mu.Lock()
				defer mu.Unlock()
				assert.Empty(t, received, "canceled request must not reach the server")
				return
			}

			require.NoError(t, err)
			assert.Equal(t, buildRestOutput(http.StatusOK, "ok"), got)

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, received, 2, "expected one rate-limited attempt and one retry")
			assert.Equal(t, payload, received[0], "first attempt body")
			assert.Equal(t, payload, received[1], "retry body")
		})
	}
}

func Test_newHandlerFromDef_DefaultExpectedStatus(t *testing.T) {
	t.Parallel()

	def := &minderv1.RestDataSource_Def{
		Endpoint: "https://example.com",
	}

	h, err := newHandlerFromDef(def, nil, nil, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, []int{http.StatusOK}, h.expectedStatus)
}

func Test_restHandler_matchFallback(t *testing.T) {
	t.Parallel()

	fallbacks := []*minderv1.RestDataSource_Def_Fallback{
		{HttpStatus: http.StatusNotFound, Body: `{"note":"not found fallback"}`},
		{HttpStatus: http.StatusServiceUnavailable, Body: `{"note":"unavailable fallback"}`},
	}

	tests := []struct {
		name       string
		fallback   []*minderv1.RestDataSource_Def_Fallback
		statusCode int
		wantOK     bool
		wantBody   string
	}{
		{
			name:       "no fallback configured",
			fallback:   nil,
			statusCode: http.StatusNotFound,
			wantOK:     false,
		},
		{
			name:       "matching fallback",
			fallback:   fallbacks,
			statusCode: http.StatusNotFound,
			wantOK:     true,
			wantBody:   `{"note":"not found fallback"}`,
		},
		{
			name:       "no match for this status",
			fallback:   fallbacks,
			statusCode: http.StatusInternalServerError,
			wantOK:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := &restHandler{fallback: tt.fallback}
			fb, ok := h.matchFallback(tt.statusCode)
			assert.Equal(t, tt.wantOK, ok)
			if tt.wantOK {
				require.NotNil(t, fb)
				assert.Equal(t, tt.wantBody, fb.GetBody())
			}
		})
	}
}

// Test_restHandler_HTTPCall_Fallback exercises the fallback behavior through
// the full Call path, following the same server/table pattern as
// Test_restHandler_HTTPCall.
func Test_restHandler_HTTPCall_Fallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		mockStatus     int
		mockBody       string
		expectedStatus []int
		fallback       []*minderv1.RestDataSource_Def_Fallback
		want           any
	}{
		{
			name:       "expected status ignores fallback",
			mockStatus: http.StatusOK,
			mockBody:   `{"key":"value"}`,
			fallback: []*minderv1.RestDataSource_Def_Fallback{
				{HttpStatus: http.StatusNotFound, Body: `{"note":"fallback"}`},
			},
			want: buildRestOutput(http.StatusOK, `{"key":"value"}`),
		},
		{
			name:       "unexpected status with matching fallback returns fallback body",
			mockStatus: http.StatusNotFound,
			mockBody:   `{"error":"real upstream body, should not surface"}`,
			fallback: []*minderv1.RestDataSource_Def_Fallback{
				{HttpStatus: http.StatusNotFound, Body: `{"note":"fallback"}`},
			},
			want: buildRestOutput(http.StatusNotFound, `{"note":"fallback"}`),
		},
		{
			name:       "unexpected status without matching fallback keeps existing behavior",
			mockStatus: http.StatusInternalServerError,
			mockBody:   `{"error":"boom"}`,
			fallback: []*minderv1.RestDataSource_Def_Fallback{
				{HttpStatus: http.StatusNotFound, Body: `{"note":"fallback"}`},
			},
			want: buildRestOutput(http.StatusInternalServerError, `{"error":"boom"}`),
		},
		{
			name:           "explicit expected_status without fallback passes status through",
			mockStatus:     http.StatusAccepted,
			mockBody:       `{"queued":true}`,
			expectedStatus: []int{http.StatusOK, http.StatusAccepted},
			want:           buildRestOutput(http.StatusAccepted, `{"queued":true}`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.mockStatus)
				_, err := w.Write([]byte(tt.mockBody))
				require.NoError(t, err)
			}))
			defer server.Close()

			h := &restHandler{
				endpointTmpl:      server.URL,
				method:            http.MethodGet,
				testOnlyTransport: http.DefaultTransport,
				expectedStatus:    tt.expectedStatus,
				fallback:          tt.fallback,
			}
			initMetrics()

			got, err := h.Call(context.Background(), nil, map[string]any{})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_restHandler_ProviderCall_GitHubRealClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		parse          string
		expectedStatus []int
		fallback       []*minderv1.RestDataSource_Def_Fallback
		handler        func(attempt int) (status int, headers http.Header, body string)
		want           any
		wantErr        bool
		wantCalls      int
	}{
		{
			name: "404 is not retried and uses fallback",
			fallback: []*minderv1.RestDataSource_Def_Fallback{
				{HttpStatus: http.StatusNotFound, Body: `{"note":"missing"}`},
			},
			handler: func(_ int) (int, http.Header, string) {
				return http.StatusNotFound, nil, `{"message":"Not Found"}`
			},
			want:      buildRestOutput(http.StatusNotFound, `{"note":"missing"}`),
			wantCalls: 1,
		},
		{
			name:           "404 without fallback matches expected_status with json parse",
			parse:          "json",
			expectedStatus: []int{http.StatusOK, http.StatusNotFound},
			handler: func(_ int) (int, http.Header, string) {
				return http.StatusNotFound, nil, `{"message":"Not Found"}`
			},
			want:      buildRestOutput(http.StatusNotFound, map[string]any{"message": "Not Found"}),
			wantCalls: 1,
		},
		{
			name:           "202 Accepted parses AcceptedError.Raw when in expected_status",
			parse:          "json",
			expectedStatus: []int{http.StatusOK, http.StatusAccepted},
			handler: func(_ int) (int, http.Header, string) {
				return http.StatusAccepted, nil, `{"queued":true}`
			},
			want:      buildRestOutput(http.StatusAccepted, map[string]any{"queued": true}),
			wantCalls: 1,
		},
		{
			name: "403 rate limit without fallback or expected_status returns error",
			handler: func(_ int) (int, http.Header, string) {
				hdrs := http.Header{
					"X-RateLimit-Remaining": []string{"0"},
					"X-RateLimit-Reset":     []string{"1700000000"},
				}
				return http.StatusForbidden, hdrs, `{"message":"API rate limit exceeded"}`
			},
			wantErr:   true,
			wantCalls: 1,
		},
		{
			name: "403 rate limit with fallback for 403 still returns error",
			fallback: []*minderv1.RestDataSource_Def_Fallback{
				{HttpStatus: http.StatusForbidden, Body: `{"note":"forbidden fallback"}`},
			},
			handler: func(_ int) (int, http.Header, string) {
				hdrs := http.Header{
					"X-RateLimit-Remaining": []string{"0"},
					"X-RateLimit-Reset":     []string{"1700000000"},
				}
				return http.StatusForbidden, hdrs, `{"message":"API rate limit exceeded"}`
			},
			wantErr:   true,
			wantCalls: 1,
		},
		{
			name:           "403 rate limit with 403 in expected_status still returns error",
			expectedStatus: []int{http.StatusOK, http.StatusForbidden},
			handler: func(_ int) (int, http.Header, string) {
				hdrs := http.Header{
					"X-RateLimit-Remaining": []string{"0"},
					"X-RateLimit-Reset":     []string{"1700000000"},
				}
				return http.StatusForbidden, hdrs, `{"message":"API rate limit exceeded"}`
			},
			wantErr:   true,
			wantCalls: 1,
		},
		{
			name: "403 secondary rate limit with fallback for 403 still returns error",
			fallback: []*minderv1.RestDataSource_Def_Fallback{
				{HttpStatus: http.StatusForbidden, Body: `{"note":"forbidden fallback"}`},
			},
			handler: func(_ int) (int, http.Header, string) {
				return http.StatusForbidden, nil, `{"message":"secondary rate limit","documentation_url":"https://docs.github.com/rest/overview/resources-in-the-rest-api#secondary-rate-limits"}`
			},
			wantErr:   true,
			wantCalls: 1,
		},
		{
			name: "500 without fallback or expected_status returns error",
			handler: func(_ int) (int, http.Header, string) {
				return http.StatusInternalServerError, nil, `{"message":"internal error"}`
			},
			wantErr:   true,
			wantCalls: 1,
		},
		{
			name:  "429 retries and returns subsequent 200 json response",
			parse: "json",
			handler: func(attempt int) (int, http.Header, string) {
				if attempt == 1 {
					return http.StatusTooManyRequests, nil, `{"message":"too many requests"}`
				}
				return http.StatusOK, nil, `{"ok":true}`
			},
			want:      buildRestOutput(http.StatusOK, map[string]any{"ok": true}),
			wantCalls: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempt := int(calls.Add(1))
				status, hdrs, body := tt.handler(attempt)
				for k, vals := range hdrs {
					for _, v := range vals {
						w.Header().Add(k, v)
					}
				}
				w.WriteHeader(status)
				_, err := io.WriteString(w, body)
				assert.NoError(t, err)
			}))
			defer server.Close()

			ctrl := gomock.NewController(t)
			cred := credentials.NewGitHubTokenCredential("test-token")
			delegate := mock_github.NewMockDelegate(ctrl)
			delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
			delegate.EXPECT().GetCredential().Return(cred).AnyTimes()

			client := github.NewClient(server.Client())
			baseURL, err := url.Parse(server.URL + "/")
			require.NoError(t, err)
			client.BaseURL = baseURL

			provider := githubprovider.NewGitHub(
				client,
				client,
				nil,
				delegate,
				db.ProviderClassGithubApp,
				nil,
				nil,
				nil,
			)

			expectedStatus := tt.expectedStatus
			if expectedStatus == nil {
				expectedStatus = []int{http.StatusOK}
			}
			h := &restHandler{
				endpointTmpl:   server.URL + "/resource",
				method:         http.MethodGet,
				parse:          tt.parse,
				expectedStatus: expectedStatus,
				fallback:       tt.fallback,
				provider:       provider,
			}
			initMetrics()

			got, err := h.Call(context.Background(), nil, map[string]any{})
			assert.Equal(t, tt.wantCalls, int(calls.Load()))
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
