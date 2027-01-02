// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"fmt"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/dustin/go-humanize/english"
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
		absoluteTime := viper.GetBool("absolute-time")
		expiryHeader := "Expires In"
		if absoluteTime {
			expiryHeader = "Expires At"
		}
		t := table.New(
			table.Simple,
			layouts.Default,
			cmd.OutOrStdout(),
			[]string{"Entity", "Profile / Rule", expiryHeader, "Reason"},
		)

		now := time.Now()
		for _, exception := range resp.GetExceptions() {
			expiresAt := exception.GetExpiresAt().AsTime()
			expiry := expiresAt.Format(time.RFC3339)
			if !absoluteTime {
				expiry = relativeExpiry(now, expiresAt)
			}
			t.AddRowWithColor(
				layouts.NoColor(exception.GetEntity().GetName()),
				layouts.NoColor(exception.GetProfileName()+" / "+exception.GetRuleName()),
				layouts.NoColor(expiry),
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

// relativeExpiry displays the two largest non-zero units of remaining time.
// Calendar months are counted in the local time zone, clamping the day to the
// end of a shorter month (e.g. March 31 to April 30 is one month).
func relativeExpiry(now, expiresAt time.Time) string {
	if !expiresAt.After(now) {
		return "expired"
	}
	expiresAt = expiresAt.In(now.Location())
	months := (expiresAt.Year()-now.Year())*12 + int(expiresAt.Month()-now.Month())
	parts := make([]string, 0, 2)
	for months > 0 {
		year, month, day := now.Date()
		target := month + time.Month(months)
		lastDay := time.Date(year, target+1, 0, 0, 0, 0, 0, now.Location()).Day()
		boundary := time.Date(
			year, target, min(day, lastDay), now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), now.Location(),
		)
		if !boundary.After(expiresAt) {
			parts = append(parts, english.Plural(months, "month", ""))
			now = boundary
			break
		}
		months--
	}

	remaining := expiresAt.Sub(now)
	for _, unit := range []struct {
		name string
		size time.Duration
	}{
		{"week", humanize.Week},
		{"day", humanize.Day},
		{"hour", time.Hour},
		{"minute", time.Minute},
		{"second", time.Second},
	} {
		count := int(remaining / unit.size)
		if count == 0 {
			continue
		}
		parts = append(parts, english.Plural(count, unit.name, ""))
		if len(parts) == 2 {
			break
		}
		remaining %= unit.size
	}
	if len(parts) == 0 {
		return "less than a second"
	}
	return strings.Join(parts, ", ")
}

func init() {
	ExceptionCmd.AddCommand(listCmd)

	listCmd.Flags().StringP(
		"output",
		"o",
		app.Table,
		fmt.Sprintf("Output format (one of %s)", strings.Join(app.SupportedOutputFormats(), ",")),
	)
	listCmd.Flags().Bool("absolute-time", false, "Display exact RFC3339 expiry timestamps in the table")
}
