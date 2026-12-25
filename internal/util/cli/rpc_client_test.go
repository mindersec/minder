// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

func TestTimeoutInterceptorCancelsAfterRPC(t *testing.T) {
	t.Parallel()

	parent, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var call context.Context
	invoke := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		call = ctx
		return ctx.Err()
	}
	err := timeoutInterceptor(time.Hour)(parent, "/test", nil, nil, nil, invoke)
	require.NoError(t, err)
	want, _ := parent.Deadline()
	got, ok := call.Deadline()
	require.True(t, ok)
	require.Equal(t, want, got)
	require.ErrorIs(t, call.Err(), context.Canceled)
	require.NoError(t, parent.Err())
}
