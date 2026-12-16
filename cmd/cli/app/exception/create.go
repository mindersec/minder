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

	expiresAt, err := time.Parse(time.RFC3339, viper.GetString("expires-at"))
	if err != nil {
		return cli.MessageAndError("Invalid expiry timestamp (expected RFC3339)", err)
	}

	project := viper.GetString("project")
	entityID, err := resolveEntityID(cmd, project)
	if err != nil {
		return err
	}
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

// resolveEntityID returns the --entity-id value, or looks up the entity's ID
// when it was given by --entity-type, --provider and --entity-name instead.
func resolveEntityID(cmd *cobra.Command, project string) (string, error) {
	if id := viper.GetString("entity-id"); id != "" {
		return id, nil
	}

	entityTypeStr := viper.GetString("entity-type")
	entityType := minderv1.EntityFromString(entityTypeStr)
	if entityType == minderv1.Entity_ENTITY_UNSPECIFIED {
		return "", fmt.Errorf("invalid entity type %q", entityTypeStr)
	}

	// GetCLIClient replaces the command's context with one that closeConn
	// cancels. Put the original back afterwards so CreateException doesn't
	// run on a cancelled context.
	origCtx := cmd.Context()
	defer cmd.SetContext(origCtx)

	client, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewEntityInstanceServiceClient)
	if err != nil {
		return "", cli.MessageAndError("Error connecting to server", err)
	}
	defer closeConn()

	resp, err := client.GetEntityByName(cmd.Context(), &minderv1.GetEntityByNameRequest{
		Context: &minderv1.ContextV2{
			ProjectId: project,
			Provider:  viper.GetString("provider"),
		},
		Name:       viper.GetString("entity-name"),
		EntityType: entityType,
	})
	if err != nil {
		return "", cli.MessageAndError("Error looking up entity by name", err)
	}

	id := resp.GetEntity().GetId()
	if id == "" {
		return "", fmt.Errorf("entity %q has no ID", viper.GetString("entity-name"))
	}
	return id, nil
}

func init() {
	ExceptionCmd.AddCommand(createCmd)

	createCmd.Flags().String("entity-id", "", "ID of the entity for which to accept the risk")
	createCmd.Flags().String("entity-type", "",
		"Type of the entity to look up by name (e.g. repository, artifact, pull_request)")
	createCmd.Flags().String("provider", "", "Name of the provider of the entity to look up by name, i.e. github")
	createCmd.Flags().String("entity-name", "", "Name of the entity to look up, e.g. mindersec/minder")
	createCmd.Flags().String("expires-at", "", "Exception expiry time in RFC3339 format")
	createCmd.Flags().String("profile", "", "Name of the profile containing the rule")
	createCmd.Flags().String("rule", "", "Name of the rule for which to accept the risk")
	createCmd.Flags().String("reason", "", "Optional reason for accepting the risk")
	createCmd.Flags().StringP(
		"output",
		"o",
		app.Table,
		fmt.Sprintf("Output format (one of %s)", strings.Join(app.SupportedOutputFormats(), ",")),
	)

	createCmd.MarkFlagsOneRequired("entity-id", "entity-name")
	createCmd.MarkFlagsMutuallyExclusive("entity-id", "entity-name")
	createCmd.MarkFlagsMutuallyExclusive("entity-id", "entity-type")
	createCmd.MarkFlagsMutuallyExclusive("entity-id", "provider")
	createCmd.MarkFlagsRequiredTogether("entity-type", "provider", "entity-name")

	for _, flag := range []string{"expires-at", "profile", "rule"} {
		if err := createCmd.MarkFlagRequired(flag); err != nil {
			panic(err)
		}
	}
}
