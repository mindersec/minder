// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package profile provides the root command for the profile subcommands.
package profile

import "github.com/spf13/cobra"

// CmdProfile is the root command for the profile subcommands.
func CmdProfile() *cobra.Command {
	pCmd := &cobra.Command{
		Use:   "profile",
		Short: "profile provides utilities for validating profiles",
	}

	pCmd.AddCommand(CmdLint())

	return pCmd
}
