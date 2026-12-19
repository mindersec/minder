// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubscriptionCounts(t *testing.T) {
	t.Parallel()

	counts := subscriptionCounts{
		Profiles:    2,
		RuleTypes:   1,
		DataSources: 0,
	}

	require.Equal(t, int64(3), counts.Total())
	require.Equal(t, "profiles=2, rule_type=1, data_sources=0", counts.String())
}

func TestSubscriptionCountsEmpty(t *testing.T) {
	t.Parallel()

	var counts subscriptionCounts
	require.Equal(t, int64(0), counts.Total())
	require.Equal(t, "profiles=0, rule_type=0, data_sources=0", counts.String())
}

func TestSubscriptionsRemainingError(t *testing.T) {
	t.Parallel()

	err := newSubscriptionsRemainingError(subscriptionCounts{
		Profiles:    2,
		RuleTypes:   1,
		DataSources: 3,
	})
	require.Error(t, err)

	message := err.Error()
	require.Contains(t, message, "found 6 resource(s)")
	require.Contains(t, message, "profiles=2, rule_type=1, data_sources=3")
	require.Contains(t, message, "migrate retire-subscriptions --yes")
	require.Contains(t, message, "migrate up --retire-subscriptions --yes")
	require.Contains(t, message, "stay on the release before this upgrade")
	require.Contains(t, message, "https://github.com/mindersec/minder/issues/7501")
}

func TestUpCmdRetireSubscriptionsFlag(t *testing.T) {
	t.Parallel()

	flag := upCmd.Flags().Lookup("retire-subscriptions")
	require.NotNil(t, flag)
	require.Equal(t, "false", flag.DefValue)
}
