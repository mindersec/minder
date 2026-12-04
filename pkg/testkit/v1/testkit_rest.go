// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/rs/zerolog"
)

// GetBaseURL implements the REST interface.
func (*TestKit) GetBaseURL() string {
	return ""
}

// NewRequest implements the REST interface.
//
// As with the GitHub and GitLab providers, the body may be nil, an io.Reader, or
// any value that can be JSON encoded.
func (*TestKit) NewRequest(method, url string, body any) (*http.Request, error) {
	var r io.Reader
	jsonBody := false
	switch b := body.(type) {
	case nil:
	case io.Reader:
		r = b
	default:
		buf := &bytes.Buffer{}
		enc := json.NewEncoder(buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return nil, fmt.Errorf("cannot encode body as JSON: %w", err)
		}
		r = buf
		jsonBody = true
	}

	req := httptest.NewRequest(method, url, r)
	if jsonBody {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// Do executes an HTTP request.
func (tk *TestKit) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	zerolog.Ctx(ctx).Debug().
		Str("component", "testkit").
		Str("method", req.Method).
		Str("url", req.URL.String()).
		Msg("HTTP request")

	recorder := httptest.NewRecorder()
	if tk.httpHandler != nil {
		tk.httpHandler.ServeHTTP(recorder, req)
	}
	resp := recorder.Result()
	resp.Request = req
	return resp, nil
}

// RoundTrip implements the http.RoundTripper interface.
func (tk *TestKit) RoundTrip(req *http.Request) (*http.Response, error) {
	return tk.Do(req.Context(), req)
}
