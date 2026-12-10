// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/internal/util/cli/table"
	"github.com/mindersec/minder/internal/util/cli/table/layouts"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List active exceptions",
	Long:  `List active accepted risk exceptions for a Minder project.`,
	Args:  cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %w", err)
		}

		return app.IsOutputFormatSupported(viper.GetString("output"))
	},
	RunE: listCommand,
}

func listCommand(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	project := viper.GetString("project")
	format := viper.GetString("output")

	client, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewExceptionServiceClient)
	if err != nil {
		return cli.MessageAndError("Error creating gRPC client", err)
	}
	defer closeConn()

	resp, err := client.ListExceptions(cmd.Context(), &minderv1.ListExceptionsRequest{
		Context: &minderv1.Context{Project: &project},
	})
	if err != nil {
		return cli.MessageAndError("Error listing exceptions", err)
	}

	switch format {
	case app.Table:
		t := table.New(
			table.Simple,
			layouts.Default,
			cmd.OutOrStdout(),
			[]string{"ID", "Entity", "Profile / Rule", "Expires At", "Reason"},
		)

		for _, exception := range resp.GetExceptions() {
			t.AddRowWithColor(
				layouts.NoColor(exception.GetId()),
				layouts.NoColor(exception.GetEntity().GetName()),
				layouts.NoColor(exception.GetProfileName()+" / "+exception.GetRuleName()),
				layouts.NoColor(exception.GetExpiresAt().AsTime().Format(time.RFC3339)),
				layouts.NoColor(exception.GetReason()),
			)
		}

		t.Render()
		return nil

	case app.JSON, app.YAML:
		return cli.PrintProto(cmd, format, resp)
	default:
		return fmt.Errorf("unsupported output format %q", format)
	}
}

func init() {
	ExceptionCmd.AddCommand(listCmd)

	listCmd.Flags().StringP(
		"output",
		"o",
		app.Table,
		fmt.Sprintf("Output format (one of %s)", strings.Join(app.SupportedOutputFormats(), ",")),
	)
}
