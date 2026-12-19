// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"

	"go.starlark.net/starlark"
)

// MockResponse represents a mocked HTTP response in Starlark.
// It is the expected value type for the dictionary provided to the
// mock_http parameter in eval().
type MockResponse struct {
	StatusCode int
	Body       string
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
	default:
		return nil, nil
	}
}

// AttrNames returns the list of attribute names.
func (*MockResponse) AttrNames() []string {
	return []string{"body", "code"}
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

		mockResp, ok := val.(*MockResponse)
		if !ok {
			return nil, fmt.Errorf("mock endpoint %q must be mapped to a mock_response, got %s", keyStr, val.Type())
		}

		if prev, dup := seen[keyStr]; dup {
			return nil, fmt.Errorf("mock endpoints %q and %q both match %q; "+
				"scheme and query string are ignored when matching", prev, origKey, keyStr)
		}
		seen[keyStr] = origKey

		if err := registerMock(mux, keyStr, mockResp); err != nil {
			return nil, fmt.Errorf("invalid mock endpoint %q: %w", origKey, err)
		}
	}

	return mux, nil
}

// registerMock adds a handler for pattern to mux. http.ServeMux panics on
// an invalid or conflicting pattern; since patterns here come from test
// files, turn that panic into an error instead of crashing the test run.
func registerMock(mux *http.ServeMux, pattern string, resp *MockResponse) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write([]byte(resp.Body))
	})
	return nil
}

type recordedRequest struct {
	Method string
	Path   string
	Body   string
}

type requestRecorder struct {
	mu       sync.Mutex
	requests []recordedRequest
}

func (rr *requestRecorder) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var bodyStr string
		if r.Body != nil {
			b, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				http.Error(w, fmt.Sprintf("failed to read request body: %v", err), http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			bodyStr = string(b)
		}

		rr.mu.Lock()
		rr.requests = append(rr.requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Body:   bodyStr,
		})
		rr.mu.Unlock()

		if next != nil {
			next.ServeHTTP(w, r)
		}
	})
}

func (rr *requestRecorder) Requests() []recordedRequest {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return slices.Clone(rr.requests)
}
