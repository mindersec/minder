// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package gitlab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/util/ptr"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	config "github.com/mindersec/minder/pkg/config/server"
)

type mockGitlabClient struct {
	doFunc         func(ctx context.Context, req *http.Request) (*http.Response, error)
	newRequestFunc func(method, requestUrl string, body any) (*http.Request, error)
}

func (m *mockGitlabClient) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	return m.doFunc(ctx, req)
}

func (m *mockGitlabClient) NewRequest(method, requestUrl string, body any) (*http.Request, error) {
	return m.newRequestFunc(method, requestUrl, body)
}

func Test_New_AcceptsContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	// cancel immediately
	cancel()

	cred := credentials.NewGitLabTokenCredential("fake-token")
	cfg := &minderv1.GitLabProviderConfig{}

	client, err := New(ctx, cred, cfg, "https://example.com/webhook", "secret", config.GitConfig{})
	assert.NoError(t, err)
	assert.NotNil(t, client)
}

func Test_gitlabClient_Do(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		mockServerFunc func(w http.ResponseWriter, r *http.Request)
		wantStatusCode int
		wantErr        bool
		clientTmout    *time.Duration
	}{
		{
			name: "successful request",
			mockServerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
			wantStatusCode: http.StatusOK,
			wantErr:        false,
		},
		{
			name: "request with context",
			mockServerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
			wantStatusCode: http.StatusOK,
			wantErr:        false,
		},
		{
			name: "server error scenario still returns response",
			mockServerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantStatusCode: http.StatusInternalServerError,
			wantErr:        false,
		},
		{
			name: "error scenario",
			mockServerFunc: func(_ http.ResponseWriter, r *http.Request) {
				// force the client to timeout
				time.Sleep(time.Millisecond * 20)
				r.Context().Done()
			},
			wantErr:     true,
			clientTmout: ptr.Ptr(time.Millisecond * 10),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ts := httptest.NewServer(http.HandlerFunc(tt.mockServerFunc))
			defer ts.Close()

			htcli := ts.Client()
			if tt.clientTmout != nil {
				htcli.Timeout = *tt.clientTmout
			}

			client := &gitlabClient{
				cli: htcli,
			}

			req, err := http.NewRequest(http.MethodGet, ts.URL, nil)
			assert.NoError(t, err)

			resp, err := client.Do(context.Background(), req)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantStatusCode, resp.StatusCode)
			}
		})
	}
}

func Test_gitlabClient_GetBaseURL(t *testing.T) {
	t.Parallel()

	client := &gitlabClient{
		glcfg: &minderv1.GitLabProviderConfig{
			Endpoint: "http://example.com",
		},
	}

	assert.Equal(t, "http://example.com", client.GetBaseURL())
}

func Test_gitlabClient_NewRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		method      string
		requestPath string
		body        any
		wantErr     bool
		endpoint    string
	}{
		{
			name:        "GET request without body",
			method:      http.MethodGet,
			requestPath: "/test",
			body:        nil,
			wantErr:     false,
		},
		{
			name:        "POST request with body",
			method:      http.MethodPost,
			requestPath: "/test",
			body:        map[string]string{"key": "value"},
			wantErr:     false,
		},
		{
			name:        "invalid URL gets cleaned up",
			method:      http.MethodGet,
			requestPath: "..:/invalid-url",
			wantErr:     true,
		},
		{
			name:        "invalid URL parsing error",
			method:      http.MethodGet,
			requestPath: "/path",
			wantErr:     true,
			endpoint:    "://example.com:80:80",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			client := &gitlabClient{
				glcfg: &minderv1.GitLabProviderConfig{
					Endpoint: "http://example.com",
				},
				cred: &credentials.GitLabTokenCredential{},
			}
			if tt.endpoint != "" {
				client.glcfg.Endpoint = tt.endpoint
			}

			req, err := client.NewRequest(tt.method, tt.requestPath, tt.body)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.method, req.Method)
				url.PathEscape(tt.requestPath)
				u, err := url.JoinPath("http://example.com", tt.requestPath)
				require.NoError(t, err)
				assert.Equal(t, u, req.URL.String())
				if tt.body != nil {
					assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
				}
				assert.Equal(t, "application/json", req.Header.Get("Accept"))
				assert.Equal(t, "Minder", req.Header.Get("User-Agent"))
			}
		})
	}
}

func Test_restGet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		mockServerFunc func(w http.ResponseWriter, r *http.Request)
		wantErr        bool
		wantResult     map[string]string
		wantNextPage   string
	}{
		{
			name: "successful GET request",
			mockServerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set(nextPageHeader, "2")
				w.WriteHeader(http.StatusOK)
				err := json.NewEncoder(w).Encode(map[string]string{"key": "value"})
				assert.NoError(t, err)
			},
			wantErr:      false,
			wantResult:   map[string]string{"key": "value"},
			wantNextPage: "2",
		},
		{
			name: "404 Not Found",
			mockServerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			wantErr:    true,
			wantResult: nil,
		},
		{
			name: "JSON decoding error",
			mockServerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte("invalid json"))
				assert.NoError(t, err)
			},
			wantErr:    true,
			wantResult: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ts := httptest.NewServer(http.HandlerFunc(tt.mockServerFunc))
			defer ts.Close()

			client := &mockGitlabClient{
				doFunc: func(_ context.Context, req *http.Request) (*http.Response, error) {
					return ts.Client().Do(req)
				},
				newRequestFunc: func(method, requestUrl string, _ any) (*http.Request, error) {
					return http.NewRequest(method, ts.URL+requestUrl, nil)
				},
			}

			result, header, err := restGet[map[string]string](context.Background(), client, "/test")
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantResult, result)
				assert.Equal(t, tt.wantNextPage, header.Get(nextPageHeader))
			}
		})
	}
}

func Test_getParsedURL(t *testing.T) {
	t.Parallel()

	type args struct {
		endpoint string
		// This may include query parameters
		path string
	}
	tests := []struct {
		name    string
		args    args
		want    *url.URL
		wantErr bool
	}{
		{
			name: "valid URL",
			args: args{
				endpoint: "http://example.com/v1/api",
				path:     "/test",
			},
			want: &url.URL{
				Scheme: "http",
				Host:   "example.com",
				Path:   "/v1/api/test",
			},
		},
		{
			name: "valid URL with query parameters",
			args: args{
				endpoint: "http://example.com/v1/api",
				path:     "/test?param1=value1&param2=value2",
			},
			want: &url.URL{
				Scheme:   "http",
				Host:     "example.com",
				Path:     "/v1/api/test",
				RawQuery: "param1=value1&param2=value2",
			},
		},
		{
			name: "valid URL with fragment identifier",
			args: args{
				endpoint: "http://example.com/v1/api",
				path:     "/test#section",
			},
			want: &url.URL{
				Scheme:   "http",
				Host:     "example.com",
				Path:     "/v1/api/test",
				Fragment: "section",
			},
		},
		{
			name: "invalid URL",
			args: args{
				endpoint: "://example.com:80:80",
				path:     "/test",
			},
			wantErr: true,
		},
		{
			name: "query parameter that needs escaping",
			args: args{
				endpoint: "http://example.com",
				path:     "/test?param1=va lue1",
			},
			want: &url.URL{
				Scheme:   "http",
				Host:     "example.com",
				Path:     "test",
				RawQuery: "param1=va%20lue1",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := getParsedURL(tt.args.endpoint, tt.args.path)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tt.want.Scheme, got.Scheme, "Expected scheme to be equal")
			assert.Equal(t, tt.want.Host, got.Host, "Expected host to be equal")
			assert.Equal(t, tt.want.Path, got.Path, "Expected path to be equal")
			assert.Equal(t, tt.want.Query(), got.Query(), "Expected query to be equal")
			assert.Equal(t, tt.want.Fragment, got.Fragment, "Expected fragment to be equal")
		})
	}
}

func Test_New_GitConfigStoredOnClient(t *testing.T) {
	t.Parallel()

	cred := credentials.NewGitLabTokenCredential("fake-token")
	cfg := &minderv1.GitLabProviderConfig{}
	gitCfg := config.GitConfig{
		MaxFiles: 100,
		MaxBytes: 1024,
	}

	client, err := New(context.Background(), cred, cfg, "https://example.com/webhook", "secret", gitCfg)
	require.NoError(t, err)
	require.NotNil(t, client)
	assert.Equal(t, gitCfg, client.gitConfig)
}

func Test_gitlabClient_NewRequest_Body(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		method          string
		body            any
		wantBody        string
		wantContentType string
	}{
		{
			name:     "nil body",
			method:   http.MethodGet,
			wantBody: "",
		},
		{
			name:            "value is JSON encoded",
			method:          http.MethodPost,
			body:            map[string]any{"key": "a&b"},
			wantBody:        `{"key":"a&b"}` + "\n",
			wantContentType: "application/json",
		},
		{
			name:     "io.Reader is sent as-is",
			method:   http.MethodGet,
			body:     strings.NewReader("key=value"),
			wantBody: "key=value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			client := &gitlabClient{
				glcfg: &minderv1.GitLabProviderConfig{Endpoint: "http://example.com"},
				cred:  &credentials.GitLabTokenCredential{},
			}

			req, err := client.NewRequest(tt.method, "/test", tt.body)
			require.NoError(t, err)

			got := ""
			if req.Body != nil {
				b, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				got = string(b)
			}
			assert.Equal(t, tt.wantBody, got)
			assert.Equal(t, tt.wantContentType, req.Header.Get("Content-Type"))
		})
	}
}
