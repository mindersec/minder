// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"go.starlark.net/starlark"
)

// MockResponse represents a mocked HTTP response in Starlark.
// It is the expected value type for the dictionary provided to the
// mock_http parameter in eval().
//
// In addition to the response to return (StatusCode, Body), a MockResponse
// can declare request-matching criteria (Method, Headers, BodyMatch). When
// any of these are set, an incoming request only matches this mock if it
// satisfies all of them. An empty value matches anything. This allows
// mocking APIs that require matching on more than the URL, such as POST
// endpoints or GraphQL endpoints where several requests share the same
// URL but differ in body or headers.
type MockResponse struct {
	StatusCode int
	Body       string      // response body returned to the caller
	Method     string      // HTTP method to match (empty matches any method)
	Headers    http.Header // request headers to match (nil matches any headers)
	BodyMatch  string      // request body to match (empty matches any body)
}

// Ensure MockResponse implements starlark.Value and starlark.HasAttrs
var (
	_ starlark.Value    = (*MockResponse)(nil)
	_ starlark.HasAttrs = (*MockResponse)(nil)
)

func (m *MockResponse) String() string {
	return fmt.Sprintf("mock_response(code=%d, body=%q)", m.StatusCode, m.Body)
}

// Type returns the Starlark type name.
func (*MockResponse) Type() string {
	return "mock_response"
}

// Freeze makes the value immutable.
func (*MockResponse) Freeze() {}

// Truth returns the truth value of the mock response.
func (*MockResponse) Truth() starlark.Bool {
	return starlark.True
}

// Hash returns a hash value for the mock response.
func (*MockResponse) Hash() (uint32, error) {
	return 0, errors.New("unhashable type: mock_response")
}

// Attr retrieves the attribute for Starlark.
func (m *MockResponse) Attr(name string) (starlark.Value, error) {
	switch name {
	case "code":
		return starlark.NewBuiltin("code", m.builtinCode), nil
	case "body":
		return starlark.NewBuiltin("body", m.builtinBody), nil
	case "method":
		return starlark.NewBuiltin("method", m.builtinMethod), nil
	case "header":
		return starlark.NewBuiltin("header", m.builtinHeader), nil
	case "match_body":
		return starlark.NewBuiltin("match_body", m.builtinMatchBody), nil
	default:
		return nil, nil
	}
}

// AttrNames returns the list of attribute names.
func (*MockResponse) AttrNames() []string {
	return []string{"body", "code", "header", "match_body", "method"}
}

func (m *MockResponse) builtinCode(
	_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple,
) (starlark.Value, error) {
	var code int
	if err := starlark.UnpackArgs("code", args, kwargs, "status", &code); err != nil {
		return nil, err
	}

	m.StatusCode = code
	return m, nil
}

func (m *MockResponse) builtinBody(
	_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple,
) (starlark.Value, error) {
	var payload string
	if err := starlark.UnpackArgs("body", args, kwargs, "payload", &payload); err != nil {
		return nil, err
	}

	m.Body = payload
	return m, nil
}

func (m *MockResponse) builtinMethod(
	_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple,
) (starlark.Value, error) {
	var method string
	if err := starlark.UnpackArgs("method", args, kwargs, "method", &method); err != nil {
		return nil, err
	}

	m.Method = method
	return m, nil
}

func (m *MockResponse) builtinHeader(
	_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple,
) (starlark.Value, error) {
	var name, value string
	if err := starlark.UnpackArgs("header", args, kwargs, "name", &name, "value", &value); err != nil {
		return nil, err
	}

	if m.Headers == nil {
		m.Headers = make(http.Header)
	}
	m.Headers.Set(name, value)
	return m, nil
}

func (m *MockResponse) builtinMatchBody(
	_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple,
) (starlark.Value, error) {
	var payload string
	if err := starlark.UnpackArgs("match_body", args, kwargs, "payload", &payload); err != nil {
		return nil, err
	}

	m.BodyMatch = payload
	return m, nil
}

func builtinCode(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var code int
	if err := starlark.UnpackArgs("code", args, kwargs, "status", &code); err != nil {
		return nil, err
	}
	return &MockResponse{
		StatusCode: code,
	}, nil
}

func builtinBody(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var payload string
	if err := starlark.UnpackArgs("body", args, kwargs, "payload", &payload); err != nil {
		return nil, err
	}
	return &MockResponse{
		StatusCode: 200, // default code
		Body:       payload,
	}, nil
}

// buildMockHTTPHandler creates a new http.Handler from a Starlark dictionary.
// The dictionary is expected to have string keys (representing the HTTP URL pattern)
// and mock_response values (created via body() or code() built-ins).
//
// A value may be either a single mock_response or a list of mock_responses. A list
// is useful when several requests share the same URL but must be distinguished by
// method, headers, or body -- for example, multiple POSTs to /graphql with different
// query bodies. The first mock_response in the list whose matching criteria are all
// satisfied by the incoming request wins.
func buildMockHTTPHandler(mockDict *starlark.Dict) (http.Handler, error) {
	mux := http.NewServeMux()

	if mockDict == nil {
		return mux, nil
	}

	// Maps a normalized pattern to the key it came from, so two keys that
	// normalize to the same pattern can be reported by their original names.
	seen := make(map[string]string)

	for _, key := range mockDict.Keys() {
		val, found, err := mockDict.Get(key)
		if err != nil || !found {
			continue // Should not happen
		}

		keyStr, ok := starlark.AsString(key)
		if !ok {
			return nil, fmt.Errorf("mock endpoints must have string keys, got %s", key.Type())
		}

		// Normalize the URL to just the host and path to avoid mismatches from scheme,
		// query parameters, etc. If url.Parse fails (e.g. it's just a raw path like
		// "/api/v1/repos"), we safely fall back to using the raw key string.
		origKey := keyStr
		parsedURL, err := url.Parse(keyStr)
		if err == nil && parsedURL.Host != "" {
			keyStr = parsedURL.Host + parsedURL.Path
		}

		responses, err := mockResponses(val, keyStr)
		if err != nil {
			return nil, err
		}

		if prev, dup := seen[keyStr]; dup {
			return nil, fmt.Errorf("mock endpoints %q and %q both match %q; "+
				"scheme and query string are ignored when matching", prev, origKey, keyStr)
		}
		seen[keyStr] = origKey

		if err := registerMock(mux, keyStr, responses); err != nil {
			return nil, fmt.Errorf("invalid mock endpoint %q: %w", origKey, err)
		}
	}

	return mux, nil
}

// mockResponses converts a Starlark value into a list of mock responses. A single
// mock_response is wrapped in a one-element list; a list of mock_responses is used
// as-is. Any other type is an error.
func mockResponses(val starlark.Value, keyStr string) ([]*MockResponse, error) {
	switch v := val.(type) {
	case *MockResponse:
		return []*MockResponse{v}, nil
	case *starlark.List:
		responses := make([]*MockResponse, 0, v.Len())
		for i := range v.Len() {
			item := v.Index(i)
			resp, ok := item.(*MockResponse)
			if !ok {
				return nil, fmt.Errorf(
					"mock endpoint %q must map to a mock_response or a list of mock_responses, got %s",
					keyStr, item.Type(),
				)
			}
			responses = append(responses, resp)
		}
		return responses, nil
	default:
		return nil, fmt.Errorf(
			"mock endpoint %q must be mapped to a mock_response or a list of mock_responses, got %s",
			keyStr, val.Type(),
		)
	}
}

// registerMock adds a handler for pattern to mux. http.ServeMux panics on
// an invalid or conflicting pattern; since patterns here come from test
// files, turn that panic into an error instead of crashing the test run.
func registerMock(mux *http.ServeMux, pattern string, responses []*MockResponse) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		serveMock(w, r, responses)
	})
	return nil
}

// serveMock writes the first mock_response whose matching criteria are all
// satisfied by the incoming request. If none match, it returns 404.
func serveMock(w http.ResponseWriter, r *http.Request, responses []*MockResponse) {
	var bodyStr string
	if r.Body != nil {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr = string(bodyBytes)
	}

	for _, resp := range responses {
		if resp.matches(r.Method, r.Header, bodyStr) {
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write([]byte(resp.Body))
			return
		}
	}

	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(""))
}

// matches reports whether the incoming request satisfies all of the mock's
// request-matching criteria. An empty criterion matches anything.
func (m *MockResponse) matches(method string, header http.Header, body string) bool {
	if m.Method != "" && !strings.EqualFold(m.Method, method) {
		return false
	}
	if len(m.Headers) > 0 && !headersMatch(header, m.Headers) {
		return false
	}
	if m.BodyMatch != "" && body != m.BodyMatch {
		return false
	}
	return true
}

// headersMatch reports whether req contains every header in want with the
// same value(s). Header names are matched case-insensitively.
func headersMatch(req, want http.Header) bool {
	for k, vals := range want {
		if !slices.Equal(req.Values(k), vals) {
			return false
		}
	}
	return true
}
