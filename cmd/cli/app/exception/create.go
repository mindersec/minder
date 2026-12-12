// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/internal/util/cli/table"
	"github.com/mindersec/minder/internal/util/cli/table/layouts"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var createCmd = &cobra.Command{
	Use:   "create",
	Short: "Create or update an accepted risk exception",
	Long:  `Create or update a time-bound accepted risk exception for a security finding.`,
	Args:  cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %w", err)
		}

		return app.IsOutputFormatSupported(viper.GetString("output"))
	},
	RunE: createCommand,
}

func createCommand(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	expiresAt := time.Now().Add(viper.GetDuration("expires-in"))
	if cmd.Flags().Changed("expires-at") {
		parsed, err := time.Parse(time.RFC3339, viper.GetString("expires-at"))
		if err != nil {
			return cli.MessageAndError("Invalid expiry timestamp (expected RFC3339)", err)
		}
		expiresAt = parsed
	}

	project := viper.GetString("project")
	entityID := viper.GetString("entity-id")
	profileName := viper.GetString("profile")
	ruleName := viper.GetString("rule")
	reason := viper.GetString("reason")
	format := viper.GetString("output")

	req := &minderv1.CreateExceptionRequest{
		Context:     &minderv1.Context{Project: &project},
		EntityId:    entityID,
		ExpiresAt:   timestamppb.New(expiresAt),
		ProfileName: profileName,
		RuleName:    ruleName,
	}
	if cmd.Flags().Changed("reason") {
		req.Reason = &reason
	}

	client, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewExceptionServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to server", err)
	}
	defer closeConn()

	resp, err := client.CreateException(cmd.Context(), req)
	if err != nil {
		return cli.MessageAndError("Error creating or updating exception", err)
	}

	switch format {
	case app.JSON, app.YAML:
		return cli.PrintProto(cmd, format, resp)
	case app.Table:
		exception := resp.GetException()
		t := table.New(
			table.Simple,
			layouts.Default,
			cmd.OutOrStdout(),
			[]string{"ID", "Entity", "Profile / Rule", "Expires At", "Reason"},
		)
		t.AddRowWithColor(
			layouts.NoColor(exception.GetId()),
			layouts.NoColor(exception.GetEntity().GetName()),
			layouts.NoColor(exception.GetProfileName()+" / "+exception.GetRuleName()),
			layouts.NoColor(exception.GetExpiresAt().AsTime().Format(time.RFC3339)),
			layouts.NoColor(exception.GetReason()),
		)
		t.Render()
	}

	cmd.PrintErrln("Successfully created or updated exception")
	return nil
}

func init() {
	ExceptionCmd.AddCommand(createCmd)

	createCmd.Flags().String("entity-id", "", "ID of the entity for which to accept the risk")
	createCmd.Flags().String("expires-at", "", "Exception expiry time in RFC3339 format")
	createCmd.Flags().Duration("expires-in", 0, "Time until the exception expires, for example 72h")
	createCmd.Flags().String("profile", "", "Name of the profile containing the rule")
	createCmd.Flags().String("rule", "", "Name of the rule for which to accept the risk")
	createCmd.Flags().String("reason", "", "Optional reason for accepting the risk")
	createCmd.Flags().StringP(
		"output",
		"o",
		app.Table,
		fmt.Sprintf("Output format (one of %s)", strings.Join(app.SupportedOutputFormats(), ",")),
	)

	for _, flag := range []string{"entity-id", "profile", "rule"} {
		if err := createCmd.MarkFlagRequired(flag); err != nil {
			panic(err)
		}
	}
	createCmd.MarkFlagsOneRequired("expires-at", "expires-in")
	createCmd.MarkFlagsMutuallyExclusive("expires-at", "expires-in")
}
