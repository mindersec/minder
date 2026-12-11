// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"net"
	"net/http"
	"syscall"

	"github.com/google/go-github/v63/github"

	engerrors "github.com/mindersec/minder/pkg/engine/errors"
)

// MaxCloseAttempts is how many times in a row a remediation retries closing
// its issue, pull request or security advisory after a transient error. After
// that it drops the ID and stops, however the error was classified.
const MaxCloseAttempts = 5

// IsTransientError reports whether a failed GitHub API call may succeed if it
// is retried later: a rate limit, a 5xx response, a timeout, or a connection
// that was refused or reset. Anything else, such as a 4xx response, a TLS
// error or an unknown host, is treated as permanent.
func IsTransientError(err error) bool {
	if err == nil {
		return false
	}

	var rateLimitErr *github.RateLimitError
	var abuseRateLimitErr *github.AbuseRateLimitError
	if errors.As(err, &rateLimitErr) || errors.As(err, &abuseRateLimitErr) {
		return true
	}

	var respErr *github.ErrorResponse
	if errors.As(err, &respErr) && respErr.Response != nil {
		return respErr.Response.StatusCode >= http.StatusInternalServerError
	}

	// CloseSecurityAdvisory wraps its errors with the engine error for the
	// HTTP status.
	if errors.Is(err, engerrors.ErrServerError) {
		return true
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	// go-github returns a *url.Error, which is a net.Error, for every
	// transport failure, so only a timeout counts here.
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED)
}
