// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestErrEntityGone(t *testing.T) {
	t.Parallel()

	assert.ErrorIs(t, ErrEntityGone, ErrEntityGone)
	assert.ErrorIs(t, ErrEntityGone, ErrEntityNotFound)
	assert.NotErrorIs(t, ErrEntityNotFound, ErrEntityGone)
}
