// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package exception provides CLI commands for managing accepted risk exceptions.
package exception

import (
	"github.com/spf13/cobra"

	"github.com/mindersec/minder/cmd/cli/app"
)

// ExceptionCmd is the root command for the exception subcommands.
var ExceptionCmd = &cobra.Command{
	Use:   "exception",
	Short: "Manage accepted risks for security findings",
	Long: `Manage time-bound exceptions for security findings in a Minder project.

An active exception suppresses remediation for the matching entity, profile and rule,
including dry runs. Rule evaluations and alerting continue normally, and existing
remediation work remains tracked. After an exception expires or is deleted, remediation
is eligible to run again on subsequent evaluations.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Usage()
	},
}

func init() {
	app.RootCmd.AddCommand(ExceptionCmd)
	ExceptionCmd.PersistentFlags().StringP("project", "j", "", "ID of the project")
}
