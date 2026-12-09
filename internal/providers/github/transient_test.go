// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"

	engerrors "github.com/mindersec/minder/pkg/engine/errors"
)

func statusErr(code int) error {
	return &github.ErrorResponse{Response: &http.Response{StatusCode: code, Request: &http.Request{}}}
}

func TestIsTransientError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "502", err: statusErr(http.StatusBadGateway), want: true},
		{name: "500 wrapped", err: fmt.Errorf("closing: %w", statusErr(http.StatusInternalServerError)), want: true},
		{name: "422", err: statusErr(http.StatusUnprocessableEntity), want: false},
		{name: "403", err: statusErr(http.StatusForbidden), want: false},
		{name: "404", err: statusErr(http.StatusNotFound), want: false},
		{name: "rate limit", err: &github.RateLimitError{}, want: true},
		{name: "secondary rate limit", err: &github.AbuseRateLimitError{}, want: true},
		{name: "engine server error", err: fmt.Errorf("%w: boom", engerrors.ErrServerError), want: true},
		{name: "engine client error", err: fmt.Errorf("%w: boom", engerrors.ErrClientError), want: false},
		{name: "timeout", err: fmt.Errorf("closing: %w", context.DeadlineExceeded), want: true},
		{name: "network error", err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}, want: true},
		{name: "plain error", err: errors.New("something else"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, IsTransientError(tt.err))
		})
	}
}
