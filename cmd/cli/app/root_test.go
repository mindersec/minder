// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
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

//nolint:paralleltest // Viper configuration is global.
func TestRootPreRunConfigErrorDoesNotPrintUsage(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("grpc_server", "broken")

	cmd := &cobra.Command{
		Use:               "minder",
		PersistentPreRunE: RootCmd.PersistentPreRunE,
		RunE:              func(*cobra.Command, []string) error { return nil },
	}
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	err := cmd.Execute()
	require.ErrorContains(t, err, "unable to read config")
	require.NotContains(t, stdout.String(), "Usage:")
	require.NotContains(t, stderr.String(), "Usage:")
}
