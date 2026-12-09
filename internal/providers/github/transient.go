// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/google/go-github/v63/github"

	engerrors "github.com/mindersec/minder/pkg/engine/errors"
)

// IsTransientError reports whether a failed GitHub API call may succeed if it
// is retried later: a rate limit, a 5xx response, or a timeout or network
// error before any response came back. Anything else, such as a 4xx response,
// is treated as permanent.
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

	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr)
}
