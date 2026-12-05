// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package http implements an HTTP client for interacting with an HTTP API.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/telemetry"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// REST is the interface for interacting with an REST API.
// It implements helper functions that a provider that
// uses the `rest` trait can use.
type REST struct {
	baseURL    *url.URL
	cli        *http.Client
	credential provifv1.RestCredential
}

// NewREST creates a new RESTful client.
func NewREST(
	config *minderv1.RESTProviderConfig,
	metrics telemetry.HttpClientMetrics,
	credential provifv1.RestCredential,
) (*REST, error) {
	var cli *http.Client
	var err error

	cli = &http.Client{}

	cli.Transport, err = metrics.NewDurationRoundTripper(cli.Transport, db.ProviderTypeRest)
	if err != nil {
		return nil, fmt.Errorf("error creating duration round tripper: %w", err)
	}

	var baseURL *url.URL
	baseURL, err = baseURL.Parse(config.GetBaseUrl())
	if err != nil {
		return nil, err
	}

	return &REST{
		cli:        cli,
		baseURL:    baseURL,
		credential: credential,
	}, nil
}

// GetBaseURL returns the base URL for the REST API.
func (h *REST) GetBaseURL() string {
	return h.baseURL.String()
}

// NewRequest creates an HTTP request. The body may be nil, an io.Reader, or any
// value that can be JSON encoded.
func (h *REST) NewRequest(method, endpoint string, body any) (*http.Request, error) {
	targetURL := endpoint
	if h.baseURL != nil {
		u := h.baseURL.JoinPath(endpoint)
		targetURL = u.String()
	}

	reader, jsonBody, err := encodeBody(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	if jsonBody {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// encodeBody returns the request body for NewRequest. Like the GitHub and
// GitLab providers, an io.Reader is used as-is and any other non-nil value is
// JSON encoded. The bool reports whether the body was JSON encoded.
func encodeBody(body any) (io.Reader, bool, error) {
	switch b := body.(type) {
	case nil:
		return nil, false, nil
	case io.Reader:
		return b, false, nil
	}

	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return nil, false, fmt.Errorf("cannot encode body as JSON: %w", err)
	}
	return buf, true, nil
}

// Do executes an HTTP request.
func (h *REST) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	req = req.WithContext(ctx)

	h.credential.SetAuthorizationHeader(req)

	return h.cli.Do(req)
}

// ParseV1Config parses the raw config into a HTTPConfig struct
func ParseV1Config(rawCfg json.RawMessage) (*minderv1.RESTProviderConfig, error) {
	type wrapper struct {
		REST *minderv1.RESTProviderConfig `json:"rest" validate:"required"`
	}

	var w wrapper
	if err := provifv1.ParseAndValidate(rawCfg, &w); err != nil {
		return nil, err
	}

	// Validate the config according to the protobuf validation rules.
	if err := w.REST.Validate(); err != nil {
		return nil, fmt.Errorf("error validating REST v1 provider config: %w", err)
	}

	return w.REST, nil
}
