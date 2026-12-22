// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // Viper configuration is global.
func TestRootPreRunRejectsInvalidConfig(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("grpc_server", "broken")

	err := RootCmd.PersistentPreRunE(&cobra.Command{}, nil)
	require.ErrorContains(t, err, "unable to read config")
	require.ErrorContains(t, err, "grpc_server")
}
