// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

func TestMockHTTPHandler(t *testing.T) {
	t.Parallel()

	// Setup a mock dictionary
	dict := starlark.NewDict(3)

	resp1 := &MockResponse{
		Body:       "ok",
		StatusCode: 200,
	}
	resp2 := &MockResponse{
		Body:       `{"error": "not found"}`,
		StatusCode: 404,
	}
	resp3 := &MockResponse{
		Body:       "wildcard matched",
		StatusCode: 201,
	}

	require.NoError(t, dict.SetKey(starlark.String("/api/v1/exact"), resp1))
	require.NoError(t, dict.SetKey(starlark.String("/api/v1/missing"), resp2))
	require.NoError(t, dict.SetKey(starlark.String("/api/v1/users/{user}/details"), resp3))

	handler, err := buildMockHTTPHandler(dict)
	require.NoError(t, err)
	require.NotNil(t, handler)

	// Test 1: Exact match
	req1, _ := http.NewRequest(http.MethodGet, "/api/v1/exact", nil)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	res1 := rec1.Result()
	assert.Equal(t, 200, res1.StatusCode)
	body1, _ := io.ReadAll(res1.Body)
	assert.Equal(t, "ok", string(body1))

	// Test 2: Another exact match
	req2, _ := http.NewRequest(http.MethodPost, "/api/v1/missing", nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	res2 := rec2.Result()
	assert.Equal(t, 404, res2.StatusCode)
	body2, _ := io.ReadAll(res2.Body)
	assert.Equal(t, `{"error": "not found"}`, string(body2))

	// Test 3: Pattern match
	req3, _ := http.NewRequest(http.MethodGet, "/api/v1/users/john_doe/details", nil)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	res3 := rec3.Result()
	assert.Equal(t, 201, res3.StatusCode)
	body3, _ := io.ReadAll(res3.Body)
	assert.Equal(t, "wildcard matched", string(body3))

	// Test 4: Unmatched URL
	req4, _ := http.NewRequest(http.MethodGet, "/api/v1/users/john_doe/other", nil)
	rec4 := httptest.NewRecorder()
	handler.ServeHTTP(rec4, req4)
	res4 := rec4.Result()
	assert.Equal(t, 404, res4.StatusCode)

	// Test 5: Nil dictionary
	nilHandler, err := buildMockHTTPHandler(nil)
	require.NoError(t, err)
	assert.NotNil(t, nilHandler)
}

func TestMockHTTPHandlerMatching(t *testing.T) {
	t.Parallel()

	postResp := &MockResponse{StatusCode: 200, Body: "posted"}
	postResp.Method = http.MethodPost

	getResp := &MockResponse{StatusCode: 200, Body: "got"}
	getResp.Method = http.MethodGet

	dict := starlark.NewDict(2)
	require.NoError(t, dict.SetKey(starlark.String("/submit"), postResp))
	require.NoError(t, dict.SetKey(starlark.String("/items"), getResp))

	handler, err := buildMockHTTPHandler(dict)
	require.NoError(t, err)

	// POST to a POST-only mock matches.
	req := httptest.NewRequest(http.MethodPost, "/submit", bytes.NewReader([]byte(`{"a": 1}`)))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res := rec.Result()
	assert.Equal(t, 200, res.StatusCode)
	body, _ := io.ReadAll(res.Body)
	assert.Equal(t, "posted", string(body))

	// GET to a POST-only mock does not match -> 404.
	req = httptest.NewRequest(http.MethodGet, "/submit", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res = rec.Result()
	assert.Equal(t, 404, res.StatusCode)

	// GET to a GET-only mock matches.
	req = httptest.NewRequest(http.MethodGet, "/items", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res = rec.Result()
	assert.Equal(t, 200, res.StatusCode)
	body, _ = io.ReadAll(res.Body)
	assert.Equal(t, "got", string(body))
}

func TestMockHTTPHandlerHeaderMatching(t *testing.T) {
	t.Parallel()

	jsonResp := &MockResponse{StatusCode: 200, Body: `{"ok": true}`}
	jsonResp.Method = http.MethodPost
	jsonResp.Headers = http.Header{}
	jsonResp.Headers.Set("Content-Type", "application/json")

	dict := starlark.NewDict(1)
	require.NoError(t, dict.SetKey(starlark.String("/submit"), jsonResp))

	handler, err := buildMockHTTPHandler(dict)
	require.NoError(t, err)

	// Matching header and method -> 200.
	req := httptest.NewRequest(http.MethodPost, "/submit", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 200, rec.Result().StatusCode)

	// Missing header -> 404.
	req = httptest.NewRequest(http.MethodPost, "/submit", bytes.NewReader([]byte(`{}`)))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 404, rec.Result().StatusCode)

	// Wrong header value -> 404.
	req = httptest.NewRequest(http.MethodPost, "/submit", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 404, rec.Result().StatusCode)
}

func TestMockHTTPHandlerBodyMatching(t *testing.T) {
	t.Parallel()

	matchResp := &MockResponse{StatusCode: 200, Body: `{"query": "repoA"}`}
	matchResp.Method = http.MethodPost
	matchResp.BodyMatch = `{"query": "{ repository { name } }"}`

	dict := starlark.NewDict(1)
	require.NoError(t, dict.SetKey(starlark.String("/graphql"), matchResp))

	handler, err := buildMockHTTPHandler(dict)
	require.NoError(t, err)

	// Matching body -> 200.
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader([]byte(`{"query": "{ repository { name } }"}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 200, rec.Result().StatusCode)
	body, _ := io.ReadAll(rec.Result().Body)
	assert.Equal(t, `{"query": "repoA"}`, string(body))

	// Different body -> 404.
	req = httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader([]byte(`{"query": "{ repository { owner } }"}`)))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 404, rec.Result().StatusCode)

	// GET (wrong method) with matching body still -> 404 due to method mismatch.
	req = httptest.NewRequest(http.MethodGet, "/graphql", bytes.NewReader([]byte(`{"query": "{ repository { name } }"}`)))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 404, rec.Result().StatusCode)
}

func TestMockHTTPHandlerMultipleResponsesSameURL(t *testing.T) {
	t.Parallel()

	respA := &MockResponse{StatusCode: 200, Body: `{"data": {"repositoryA": {}}}`}
	respA.Method = http.MethodPost
	respA.BodyMatch = `{"query": "{ repositoryA { name } }"}`

	respB := &MockResponse{StatusCode: 200, Body: `{"data": {"repositoryB": {}}}`}
	respB.Method = http.MethodPost
	respB.BodyMatch = `{"query": "{ repositoryB { name } }"}`

	dict := starlark.NewDict(1)
	require.NoError(t, dict.SetKey(starlark.String("/graphql"), starlark.NewList([]starlark.Value{respA, respB})))

	handler, err := buildMockHTTPHandler(dict)
	require.NoError(t, err)

	// First matching body wins.
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader([]byte(`{"query": "{ repositoryA { name } }"}`)))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 200, rec.Result().StatusCode)
	body, _ := io.ReadAll(rec.Result().Body)
	assert.Equal(t, `{"data": {"repositoryA": {}}}`, string(body))

	// Second matching body wins.
	req = httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader([]byte(`{"query": "{ repositoryB { name } }"}`)))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 200, rec.Result().StatusCode)
	body, _ = io.ReadAll(rec.Result().Body)
	assert.Equal(t, `{"data": {"repositoryB": {}}}`, string(body))

	// No matching body -> 404.
	req = httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader([]byte(`{"query": "{ repositoryC { name } }"}`)))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, 404, rec.Result().StatusCode)
}

func TestMockResponseMethodsNew(t *testing.T) {
	t.Parallel()

	resp := &MockResponse{}

	// method
	methodRes, err := resp.Attr("method")
	require.NoError(t, err)
	methodBuiltin, ok := methodRes.(*starlark.Builtin)
	require.True(t, ok)
	resVal, err := methodBuiltin.CallInternal(nil, starlark.Tuple{starlark.String("POST")}, nil)
	require.NoError(t, err)
	newResp := resVal.(*MockResponse)
	assert.Equal(t, "POST", newResp.Method)
	assert.Equal(t, "POST", resp.Method) // original modified

	// header
	headerRes, err := resp.Attr("header")
	require.NoError(t, err)
	headerBuiltin, ok := headerRes.(*starlark.Builtin)
	require.True(t, ok)
	resVal, err = headerBuiltin.CallInternal(nil, starlark.Tuple{starlark.String("X-Custom"), starlark.String("value1")}, nil)
	require.NoError(t, err)
	newResp = resVal.(*MockResponse)
	require.NotNil(t, newResp.Headers)
	assert.Equal(t, []string{"value1"}, newResp.Headers.Values("X-Custom"))
	assert.Equal(t, []string{"value1"}, resp.Headers.Values("X-Custom")) // original modified

	// match_body
	matchBodyRes, err := resp.Attr("match_body")
	require.NoError(t, err)
	matchBodyBuiltin, ok := matchBodyRes.(*starlark.Builtin)
	require.True(t, ok)
	resVal, err = matchBodyBuiltin.CallInternal(nil, starlark.Tuple{starlark.String(`{"q": 1}`)}, nil)
	require.NoError(t, err)
	newResp = resVal.(*MockResponse)
	assert.Equal(t, `{"q": 1}`, newResp.BodyMatch)
	assert.Equal(t, `{"q": 1}`, resp.BodyMatch) // original modified
}

func TestMockHTTPHandlerInvalidValueType(t *testing.T) {
	t.Parallel()

	dict := starlark.NewDict(1)
	require.NoError(t, dict.SetKey(starlark.String("/endpoint"), starlark.String("not a mock_response")))

	_, err := buildMockHTTPHandler(dict)
	require.ErrorContains(t, err, "mock endpoint")
}

func TestMockResponseMethods(t *testing.T) {
	t.Parallel()

	resp := &MockResponse{}

	// Test body method
	bodyRes, err := resp.Attr("body")
	require.NoError(t, err)
	bodyBuiltin, ok := bodyRes.(*starlark.Builtin)
	require.True(t, ok)

	resVal, err := bodyBuiltin.CallInternal(nil, starlark.Tuple{starlark.String("hello")}, nil)
	require.NoError(t, err)
	newResp := resVal.(*MockResponse)
	assert.Equal(t, "hello", newResp.Body)
	assert.Equal(t, "hello", resp.Body) // original modified

	// Test code method
	codeRes, err := resp.Attr("code")
	require.NoError(t, err)
	codeBuiltin, ok := codeRes.(*starlark.Builtin)
	require.True(t, ok)

	resVal, err = codeBuiltin.CallInternal(nil, starlark.Tuple{starlark.MakeInt(400)}, nil)
	require.NoError(t, err)
	newResp = resVal.(*MockResponse)
	assert.Equal(t, 400, newResp.StatusCode)
	assert.Equal(t, 400, resp.StatusCode) // original modified
}

func TestMockHTTPHandlerInvalidKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		keys    []string
		wantErr string
	}{
		{
			name:    "host without path",
			keys:    []string{"https://api.example.com"},
			wantErr: `invalid mock endpoint "https://api.example.com"`,
		},
		{
			name:    "keys differing only by query string",
			keys:    []string{"https://api.example.com/items?page=1", "https://api.example.com/items?page=2"},
			wantErr: "both match",
		},
		{
			name:    "keys differing only by scheme",
			keys:    []string{"http://api.example.com/items", "https://api.example.com/items"},
			wantErr: "both match",
		},
		{
			name:    "malformed wildcard",
			keys:    []string{"/api/v1/{"},
			wantErr: `invalid mock endpoint "/api/v1/{"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dict := starlark.NewDict(len(tt.keys))
			for _, k := range tt.keys {
				require.NoError(t, dict.SetKey(starlark.String(k), &MockResponse{StatusCode: 200}))
			}

			var err error
			require.NotPanics(t, func() {
				_, err = buildMockHTTPHandler(dict)
			})
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
