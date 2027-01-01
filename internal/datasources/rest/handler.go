// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/google/go-github/v63/github"
	"github.com/rs/zerolog"
	"github.com/santhosh-tekuri/jsonschema/v6"
	uritemplate "github.com/std-uritemplate/std-uritemplate/go/v2"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/util/schemaupdate"
	"github.com/mindersec/minder/internal/util/schemavalidate"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	provinfv1 "github.com/mindersec/minder/pkg/providers/v1"
)

const (
	// DefaultRequestTimeout is the default timeout for REST data source requests.
	DefaultRequestTimeout = 5 * time.Second
	// MaxBytesLimit is the maximum number of bytes to read from the response body
	// We limit to 1MB to prevent abuse
	MaxBytesLimit int64 = 1 << 20

	// maxRetries is the number of times a retryable request is retried.
	maxRetries = 3
)

var (
	metricsInit sync.Once

	dataSourceLatencyHistogram metric.Int64Histogram
)

type restHandler struct {
	rawInputSchema *structpb.Struct
	inputSchema    *jsonschema.Schema
	endpointTmpl   string
	method         string
	// used only to allow requests to localhost during tests
	testOnlyTransport http.RoundTripper
	// contains the request body or the key
	body             string
	bodyFromInput    bool
	headers          map[string]string
	parse            string
	requestTimeout   time.Duration
	maxResponseBytes int64
	// fallback holds the per-status-code fallback responses configured on
	// this data source definition. It is consulted in doRequest whenever the
	// upstream response status is not in expectedStatus.
	fallback []*minderv1.RestDataSource_Def_Fallback
	// expectedStatus is the set of status codes treated as a normal
	// response. It is always non-empty after construction, defaulting to
	// []int{http.StatusOK} when expected_status is unset.
	expectedStatus []int
	// TODO implement auth
	provider interfaces.RESTProvider
}

func initMetrics() {
	metricsInit.Do(func() {
		meter := otel.Meter("minder")
		var err error
		dataSourceLatencyHistogram, err = meter.Int64Histogram(
			"datasource.rest.latency",
			metric.WithDescription("Latency of data source requests in milliseconds"),
			metric.WithUnit("ms"),
		)
		if err != nil {
			zerolog.Ctx(context.Background()).Warn().Err(err).Msg("Creating histogram for data source requests failed")
		}
	})
}

func newHandlerFromDef(
	def *minderv1.RestDataSource_Def,
	provider provinfv1.Provider,
	testOnlyTransport http.RoundTripper,
	requestTimeout time.Duration,
	maxResponseBytes int64,
) (*restHandler, error) {
	if def == nil {
		return nil, errors.New("rest data source handler definition is nil")
	}

	// schema may be nil
	schema, err := schemavalidate.CompileSchemaFromPB(def.GetInputSchema())
	if err != nil {
		return nil, err
	}

	bodyFromInput, body, err := parseRequestBodyConfig(def)
	if err != nil {
		return nil, err
	}

	initMetrics()

	// If this is not a RESTProvider, restProvider will be nil, which we already need to handle.
	restProvider, _ := interfaces.As[interfaces.RESTProvider](provider)

	expectedStatus := make([]int, 0, len(def.GetExpectedStatus()))
	for _, s := range def.GetExpectedStatus() {
		expectedStatus = append(expectedStatus, int(s))
	}
	if len(expectedStatus) == 0 {
		expectedStatus = []int{http.StatusOK}
	}

	return &restHandler{
		rawInputSchema:    def.GetInputSchema(),
		inputSchema:       schema,
		endpointTmpl:      def.GetEndpoint(),
		method:            strings.ToUpper(cmp.Or(def.GetMethod(), http.MethodGet)),
		headers:           def.GetHeaders(),
		body:              body,
		bodyFromInput:     bodyFromInput,
		parse:             def.GetParse(),
		requestTimeout:    requestTimeout,
		maxResponseBytes:  maxResponseBytes,
		fallback:          def.GetFallback(),
		expectedStatus:    expectedStatus,
		provider:          restProvider,
		testOnlyTransport: testOnlyTransport,
	}, nil
}

func (h *restHandler) GetArgsSchema() *structpb.Struct {
	return h.rawInputSchema
}

func (h *restHandler) ValidateArgs(args any) error {
	if h.inputSchema == nil {
		return nil
	}

	mapobj, ok := args.(map[string]any)
	if !ok {
		return errors.New("args is not a map")
	}

	return schemavalidate.ValidateAgainstSchema(h.inputSchema, mapobj)
}

func (h *restHandler) ValidateUpdate(argsSchema *structpb.Struct) error {
	if argsSchema == nil {
		return errors.New("update schema cannot be nil")
	}

	if _, err := schemavalidate.CompileSchemaFromPB(argsSchema); err != nil {
		return fmt.Errorf("update validation failed due to invalid schema: %w", err)
	}
	return schemaupdate.ValidateSchemaUpdate(h.rawInputSchema, argsSchema)
}

func (h *restHandler) Call(ctx context.Context, _ *interfaces.Ingested, args any) (any, error) {
	argsMap, ok := args.(map[string]any)
	if !ok {
		return nil, errors.New("args is not a map")
	}

	expandedEndpoint, err := uritemplate.Expand(h.endpointTmpl, argsMap)
	if err != nil {
		return nil, err
	}

	transport := h.testOnlyTransport
	if transport == nil {
		transport = rego.LimitedDialer(nil)
	}
	// TODO: Add option to use custom client
	cli := &http.Client{
		// Don't allow calling non-public addresses.
		Transport: transport,
	}

	b, bLen, err := h.getBody(argsMap)
	if err != nil {
		return nil, err
	}

	// Adapt slightly different calling patterns for Providers vs http.Client
	var req *http.Request
	var doer func(*http.Request) (*http.Response, error)
	if h.provider != nil && urlContains(h.provider.GetBaseURL(), expandedEndpoint) {
		// The RESTProvider NewRequest method inconsistently assumes either
		// parsed data (GitHub) or unparsed data (e.g. REST).  Explicitly set
		// body separately to avoid ambiguity.
		req, err = h.provider.NewRequest(h.method, expandedEndpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(b)
		req.ContentLength = int64(bLen)
		doer = func(req *http.Request) (*http.Response, error) {
			return h.provider.Do(req.Context(), req)
		}
	} else {
		req, err = http.NewRequest(h.method, expandedEndpoint, b)
		if err != nil {
			return nil, err
		}
		doer = cli.Do
	}
	requestCtx, cancel := context.WithTimeout(ctx, h.effectiveRequestTimeout())
	defer cancel()
	req = req.WithContext(requestCtx)

	for k, v := range h.headers {
		req.Header.Add(k, v)
	}

	return h.doRequest(doer, req)
}

func recordMetrics(ctx context.Context, resp *http.Response, start time.Time) {
	attrs := []attribute.KeyValue{
		attribute.String("method", resp.Request.Method),
		attribute.String("endpoint", resp.Request.URL.String()),
		attribute.String("status_code", fmt.Sprintf("%d", resp.StatusCode)),
	}

	dataSourceLatencyHistogram.Record(ctx, time.Since(start).Milliseconds(), metric.WithAttributes(attrs...))
}

func (h *restHandler) doRequest(dofunc func(*http.Request) (*http.Response, error), req *http.Request) (any, error) {
	start := time.Now()
	resp, err := retriableDo(dofunc, req, backoff.NewExponentialBackOff())
	if resp == nil {
		return nil, err
	}
	defer resp.Body.Close()

	recordMetrics(req.Context(), resp, start)

	var rateLimitErr *github.RateLimitError
	var abuseErr *github.AbuseRateLimitError
	if errors.As(err, &rateLimitErr) || errors.As(err, &abuseErr) {
		return nil, err
	}

	if !slices.Contains(h.expectedStatus, resp.StatusCode) {
		if fb, ok := h.matchFallback(resp.StatusCode); ok {
			zerolog.Ctx(req.Context()).Debug().
				Int("status_code", resp.StatusCode).
				Int32("fallback_status_code", fb.GetHttpStatus()).
				Msg("unexpected status code from datasource, using configured fallback")
			return buildRestOutput(int(fb.GetHttpStatus()), fb.GetBody()), nil
		}
		if err != nil {
			return nil, err
		}
	}

	var bodyReader io.Reader = resp.Body
	var acceptedErr *github.AcceptedError
	if errors.As(err, &acceptedErr) {
		bodyReader = bytes.NewReader(acceptedErr.Raw)
	}

	bout, err := h.parseResponseBody(bodyReader)
	if err != nil {
		return nil, err
	}

	return buildRestOutput(resp.StatusCode, bout), nil
}

// matchFallback returns the configured fallback for statusCode, if any.
func (h *restHandler) matchFallback(statusCode int) (*minderv1.RestDataSource_Def_Fallback, bool) {
	i := slices.IndexFunc(h.fallback, func(fb *minderv1.RestDataSource_Def_Fallback) bool {
		return int(fb.GetHttpStatus()) == statusCode
	})
	if i < 0 {
		return nil, false
	}
	return h.fallback[i], true
}

func (h *restHandler) getBody(args map[string]any) (io.Reader, int, error) {
	if h.bodyFromInput {
		return h.getBodyFromInput(args)
	}

	if h.body == "" {
		return strings.NewReader(""), 0, nil
	}

	return strings.NewReader(h.body), len(h.body), nil
}

func (h *restHandler) getBodyFromInput(args map[string]any) (io.Reader, int, error) {
	if h.body == "" {
		return nil, 0, errors.New("body key is empty")
	}

	body, ok := args[h.body]
	if !ok {
		return nil, 0, fmt.Errorf("body key %q not found in args", h.body)
	}

	switch outb := body.(type) {
	case string:
		return strings.NewReader(outb), len(outb), nil
	case map[string]any:
		// stringify the object
		serialized, err := json.Marshal(outb)
		if err != nil {
			return nil, 0, fmt.Errorf("cannot marshal body object: %w", err)
		}

		return bytes.NewBuffer(serialized), len(serialized), nil
	default:
		return nil, 0, fmt.Errorf("body key %q is not a string or object", h.body)
	}
}

func (h *restHandler) parseResponseBody(body io.Reader) (any, error) {
	var data any

	if body == nil {
		return nil, nil
	}

	lr := io.LimitReader(body, h.effectiveMaxResponseBytes())

	if h.parse == "json" {
		var jsonData any
		dec := json.NewDecoder(lr)
		if err := dec.Decode(&jsonData); err != nil {
			return nil, fmt.Errorf("cannot decode json: %w", err)
		}

		data = jsonData
	} else {
		bytedata, err := io.ReadAll(lr)
		if err != nil {
			return nil, fmt.Errorf("cannot read response body: %w", err)
		}

		data = string(bytedata)
	}

	return data, nil
}

func (h *restHandler) effectiveRequestTimeout() time.Duration {
	if h.requestTimeout > 0 {
		return h.requestTimeout
	}
	return DefaultRequestTimeout
}

func (h *restHandler) effectiveMaxResponseBytes() int64 {
	if h.maxResponseBytes > 0 {
		return h.maxResponseBytes
	}
	return MaxBytesLimit
}

func parseRequestBodyConfig(def *minderv1.RestDataSource_Def) (bool, string, error) {
	defBody := def.GetBody()
	if defBody == nil {
		return false, "", nil
	}

	switch defBody.(type) {
	case *minderv1.RestDataSource_Def_Bodyobj:
		obj, err := json.Marshal(def.GetBodyobj())
		// Since BodyObj is a proto struct, this should never error
		if err != nil {
			return false, "", err
		}

		return false, string(obj), nil
	case *minderv1.RestDataSource_Def_BodyFromField:
		if def.GetBodyFromField() == "" {
			return true, "", fmt.Errorf("body_from_field is empty")
		}
		return true, def.GetBodyFromField(), nil
	}

	return false, def.GetBodystr(), nil
}

func buildRestOutput(statusCode int, body any) any {
	return map[string]any{
		"status_code": statusCode,
		"body":        body,
	}
}

func retriableDo(
	dofunc func(*http.Request) (*http.Response, error),
	req *http.Request,
	bo backoff.BackOff,
) (*http.Response, error) {
	var resp *http.Response
	var providerErr error
	retryCount := 0

	// Data sources are read-only lookups, so a transport error can be retried
	// for any method, including POST-based queries such as OSV and GraphQL.
	// Each attempt consumes the request body, so make sure it can be
	// replayed. Requests built without GetBody (e.g. provider requests
	// with a manually assigned body) are buffered once here.
	if req.GetBody == nil && req.Body != nil && req.Body != http.NoBody {
		buf, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("cannot read request body: %w", err)
		}
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(buf)), nil
		}
		req.Body, _ = req.GetBody()
	}

	err := backoff.Retry(func() (err error) {
		// Body needs to be reset (rewound) before each retry
		defer func() {
			if err != nil && req.GetBody != nil {
				body, rewindErr := req.GetBody()
				if rewindErr != nil {
					err = backoff.Permanent(fmt.Errorf("cannot rewind request body: %w", rewindErr))
					return
				}
				req.Body = body
			}
		}()

		providerErr = nil
		resp, err = dofunc(req)
		if err != nil {
			// go-github (used by the GitHub provider) returns a non-nil Response
			// alongside a typed HTTP status error on non-2xx responses. Keep the
			// response so 429 retries, expected_status, and fallbacks work, while
			// preserving the original error if the status turns out unexpected.
			if resp != nil && isProviderHTTPStatusError(err) {
				providerErr = err
			} else {
				if req.Context().Err() != nil {
					return backoff.Permanent(err)
				}
				zerolog.Ctx(req.Context()).Debug().
					Err(err).
					Int("retry", retryCount).
					Msg("HTTP request failed, retrying")
				retryCount++
				return err
			}
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			// Drain and close the response body to release the underlying
			// TCP connection back to the pool before retrying.
			//nolint:gosec // errors from draining and closing a rate-limit response are non-actionable
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if ctxErr := req.Context().Err(); ctxErr != nil {
				return backoff.Permanent(ctxErr)
			}
			zerolog.Ctx(req.Context()).Debug().
				Int("retry", retryCount).
				Msg("rate limited, retrying")
			retryCount++
			return errors.New("rate limited")
		}

		return nil
	}, backoff.WithContext(backoff.WithMaxRetries(bo, maxRetries), req.Context()))
	if err != nil {
		zerolog.Ctx(req.Context()).Warn().
			Err(err).
			Int("retries", retryCount).
			Msg("HTTP request failed after retries")
		return nil, err
	}

	return resp, providerErr
}

func isProviderHTTPStatusError(err error) bool {
	var respErr *github.ErrorResponse
	var rateLimitErr *github.RateLimitError
	var abuseRateLimitErr *github.AbuseRateLimitError
	var acceptedErr *github.AcceptedError
	var twoFactorErr *github.TwoFactorAuthError
	return errors.As(err, &respErr) ||
		errors.As(err, &rateLimitErr) ||
		errors.As(err, &abuseRateLimitErr) ||
		errors.As(err, &acceptedErr) ||
		errors.As(err, &twoFactorErr)
}

func urlContains(base, endpoint string) bool {
	baseURL, err := url.Parse(base)
	if err != nil {
		return false
	}

	endpointURL, err := url.Parse(endpoint)
	if err != nil {
		return false
	}

	// Normalize paths to have a trailing slash for prefix comparison
	basePath := strings.TrimSuffix(baseURL.Path, "/") + "/"
	endpointPath := strings.TrimSuffix(endpointURL.Path, "/") + "/"

	return baseURL.Scheme == endpointURL.Scheme &&
		baseURL.Host == endpointURL.Host &&
		strings.HasPrefix(endpointPath, basePath)
}
