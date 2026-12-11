// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTestCmdRunRequiresToken(t *testing.T) {
	// Not parallel: t.Setenv. An empty TEST_AUTH_TOKEN counts as unset.
	t.Setenv("TEST_AUTH_TOKEN", "")

	cmd := CmdTest()
	require.NoError(t, cmd.Flags().Set("rule-type", "does-not-exist.yaml"))
	require.NoError(t, cmd.Flags().Set("entity", "does-not-exist.yaml"))

	err := testCmdRun(cmd, nil)
	require.ErrorContains(t, err, "no provider credentials")
}
