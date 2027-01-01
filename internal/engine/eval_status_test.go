// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	evalerrors "github.com/mindersec/minder/pkg/engine/errors"
)

func TestErrorAsActionDetails(t *testing.T) {
	t.Parallel()

	err := &evalerrors.ActionNotAvailableError{Reason: "private repository"}
	wrapped := fmt.Errorf("internal context: %w", err)
	require.Equal(t, err.Reason, errorAsActionDetails(wrapped))
	require.False(t, evalerrors.IsActionFatalError(wrapped))

	for _, other := range []error{
		nil,
		evalerrors.ErrActionNotAvailable,
		fmt.Errorf("alert: %w", evalerrors.ErrActionNotAvailable),
		evalerrors.ErrActionSkipped,
		evalerrors.ErrActionTurnedOff,
		evalerrors.ErrActionPending,
	} {
		require.Empty(t, errorAsActionDetails(other), "unexpected details for %v", other)
	}

	failed := evalerrors.NewErrActionFailed("request failed")
	require.Equal(t, failed.Error(), errorAsActionDetails(failed))
}
