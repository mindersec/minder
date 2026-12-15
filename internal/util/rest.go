// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package util provides helper functions for minder
package util

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	// CurlCmdMaxSize is the maximum size of the rendered curl command
	CurlCmdMaxSize = 2048
)

// GenerateCurlCommand generates a curl command from a method, apiBaseURL, endpoint, and body
// this is useful to provide a dry-run for remediations
func GenerateCurlCommand(ctx context.Context, method, apiBaseURL, endpoint, body string) (string, error) {
	if len(method) == 0 {
		return "", errors.New("method cannot be empty")
	}

	if len(apiBaseURL) == 0 {
		return "", errors.New("apiBaseURL cannot be empty")
	}

	// TODO: add support for headers
	// TODO: add toggle for token header
	tmplStr := `curl -L -X {{ .Method }} \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 {{.URL}} \
 -d '{{.Body}}'`

	tmpl, err := NewSafeTextTemplate(&tmplStr, "curlCmd")
	if err != nil {
		return "", err
	}

	resolvedURL, err := resolveEndpointURL(apiBaseURL, endpoint)
	if err != nil {
		return "", err
	}

	// Escape single quotes in the body so that it is safe to be enclosed in single quotes in a shell command
	safeBody := escapeSingleQuotes(body)

	var buf bytes.Buffer
	data := map[string]string{
		"Method": method,
		"URL":    resolvedURL,
		"Body":   safeBody,
	}

	if err := tmpl.Execute(ctx, &buf, data, CurlCmdMaxSize); err != nil {
		return "", err
	}

	return buf.String(), nil
}

// GenerateCurlCommandFromRequest renders a shell-safe curl command directly from
// the *http.Request that a provider's NewRequest constructed. Sensitive auth
// headers are redacted to $TOKEN placeholders, non-auth headers are preserved
// from req.Header, and req.Body is restored after reading.
func GenerateCurlCommandFromRequest(ctx context.Context, req *http.Request) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if req == nil {
		return "", errors.New("request cannot be nil")
	}
	if !isHTTPMethodToken(req.Method) {
		return "", fmt.Errorf("invalid HTTP method %q", req.Method)
	}
	if req.URL == nil || req.URL.Host == "" || req.URL.Scheme == "" {
		return "", errors.New("request URL must be absolute (scheme and host required)")
	}

	body, err := readAndRestoreBody(req, CurlCmdMaxSize)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "curl -L -X %s \\\n", req.Method)
	for _, h := range formatCurlHeaders(req.Header) {
		fmt.Fprintf(&b, " %s \\\n", h)
	}

	// Single-quote the URL so query characters (?, &) are not interpreted by the shell.
	if len(body) > 0 {
		fmt.Fprintf(&b, " %s \\\n -d %s", shellSingleQuote(req.URL.String()), shellSingleQuote(string(body)))
	} else {
		fmt.Fprintf(&b, " %s", shellSingleQuote(req.URL.String()))
	}

	out := b.String()
	if len(out) > CurlCmdMaxSize {
		return "", fmt.Errorf("rendered curl command exceeds %d bytes", CurlCmdMaxSize)
	}
	return out, nil
}

func resolveEndpointURL(apiBaseURL, endpoint string) (string, error) {
	base, err := url.Parse(apiBaseURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse endpoint: %w", err)
	}
	if base.Scheme == "" || base.Host == "" {
		return "", errors.New("apiBaseURL must include scheme and host")
	}
	if endpoint == "" {
		return base.String(), nil
	}

	// ResolveReference preserves query strings (? stays ?, not %3F) and
	// pre-escaped path segments (feature%2Fx stays feature%2Fx), matching
	// net/url and go-github's BaseURL.Parse behavior.
	ref, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("failed to parse endpoint: %w", err)
	}
	if base.Path != "" && !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}
	return base.ResolveReference(ref).String(), nil
}

func readAndRestoreBody(req *http.Request, maxBytes int) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}

	raw, err := io.ReadAll(io.LimitReader(req.Body, int64(maxBytes)+1))
	// Restore the body so callers (e.g. plan recorders) can still read req.Body.
	req.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("failed to read request body: %w", err)
	}

	if len(raw) > maxBytes {
		return nil, fmt.Errorf("request body exceeds %d bytes", maxBytes)
	}
	// json.NewEncoder appends a trailing newline; strip it so -d '...' stays single-line.
	return bytes.TrimRight(raw, "\r\n"), nil
}

func formatCurlHeaders(headers http.Header) []string {
	type headerEntry struct {
		key  string
		line string
	}

	var entries []headerEntry
	hasAuth := false

	for rawKey, vals := range headers {
		key := http.CanonicalHeaderKey(rawKey)
		if key == "User-Agent" {
			continue
		}

		if line, isAuth, redacted := redactSensitiveHeader(key, vals); redacted {
			if isAuth {
				hasAuth = true
			}
			entries = append(entries, headerEntry{key: key, line: line})
			continue
		}

		for _, v := range vals {
			entries = append(entries, headerEntry{
				key:  key,
				line: fmt.Sprintf("-H %s", shellSingleQuote(key+": "+v)),
			})
		}
	}

	if !hasAuth {
		entries = append(entries, headerEntry{
			key:  "Authorization",
			line: `-H "Authorization: Bearer $TOKEN"`,
		})
	}

	slices.SortFunc(entries, func(a, b headerEntry) int {
		if a.key != b.key {
			return strings.Compare(a.key, b.key)
		}
		return strings.Compare(a.line, b.line)
	})

	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.line)
	}
	return out
}

func redactSensitiveHeader(key string, vals []string) (line string, isAuth bool, redacted bool) {
	switch key {
	case "Authorization":
		scheme := "Bearer"
		if len(vals) > 0 {
			if s, _, ok := strings.Cut(vals[0], " "); ok && isHTTPMethodToken(s) {
				scheme = s
			} else {
				return `-H "Authorization: $TOKEN"`, true, true
			}
		}
		return fmt.Sprintf(`-H "Authorization: %s $TOKEN"`, scheme), true, true
	case "Private-Token", "X-Api-Key":
		return fmt.Sprintf(`-H "%s: $TOKEN"`, key), true, true
	case "Proxy-Authorization", "Cookie":
		return fmt.Sprintf(`-H "%s: $TOKEN"`, key), false, true
	default:
		return "", false, false
	}
}

func escapeSingleQuotes(s string) string {
	return strings.ReplaceAll(s, "'", `'"'"'`)
}

func shellSingleQuote(s string) string {
	return "'" + escapeSingleQuotes(s) + "'"
}

func isHTTPMethodToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
