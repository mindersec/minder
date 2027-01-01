// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package status provides the CLI subcommand for managing profile statuses
package status

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/cmd/cli/app/profile"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// profileStatusCmd is the root command for the profile_status subcommands
var profileStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Manage profile status",
	Long:  `The profile status subcommand allows management of profile status within Minder.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Usage()
	},
}

func renderRuleEvaluations(out io.Writer, evaluations []*minderv1.RuleEvaluationStatus, emoji bool) {
	fmt.Fprintln(out)
	table := profile.NewRuleEvaluationsTable(out)
	table.SeparateRows()
	profile.RenderRuleEvaluationStatusTable(evaluations, table, emoji)
	table.Render()
}

func init() {
	profile.ProfileCmd.AddCommand(profileStatusCmd)
	// Flags
	profileStatusCmd.PersistentFlags().StringP("output", "o", app.Table,
		fmt.Sprintf("Output format (one of %s)", strings.Join(app.SupportedOutputFormats(), ",")))
}
