// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"testing"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/stretchr/testify/require"
)

func TestHandleEntityEventParseErrorReleasesCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler := NewExecutorEventHandler(ctx, nil, nil, nil, 0)
	msg := message.NewMessage("malformed", nil)

	for range 3 {
		err := handler.HandleEntityEvent(msg)
		require.ErrorContains(t, err, "project_id")

		handler.lock.Lock()
		tracked := len(handler.cancels)
		handler.lock.Unlock()
		require.Zero(t, tracked, "malformed messages must not retain cancellation functions")
	}
}
