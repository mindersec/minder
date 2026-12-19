// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

const entityNameFlag = "entity-name"

var deleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "Delete an accepted risk exception",
	Long: `Delete an accepted risk exception by its UUID. Use minder exception list -o json to find exception IDs.
To delete an active exception by name, identify the entity by name, type, and provider, and specify its profile and rule.`,
	Example: `  minder exception delete --entity-type repository --provider github \
    --entity-name mindersec/minder --profile security --rule dependency-vulnerability`,
	Args: cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %w", err)
		}
		return nil
	},
	RunE: deleteCommand,
}

func deleteCommand(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	project := viper.GetString("project")
	id := viper.GetString("id")
	profile := viper.GetString("profile")
	rule := viper.GetString("rule")

	var lookup *minderv1.GetEntityByNameRequest
	if cmd.Flags().Changed(entityNameFlag) {
		for _, flag := range []string{entityNameFlag, "entity-type", "provider", "profile", "rule"} {
			if viper.GetString(flag) == "" {
				return fmt.Errorf("--%s must not be empty", flag)
			}
		}

		entityTypeName := viper.GetString("entity-type")
		entityType := minderv1.EntityFromString(entityTypeName)
		if entityType == minderv1.Entity_ENTITY_UNSPECIFIED {
			return fmt.Errorf("invalid entity type %q", entityTypeName)
		}
		lookup = &minderv1.GetEntityByNameRequest{
			Context:    &minderv1.ContextV2{ProjectId: project, Provider: viper.GetString("provider")},
			Name:       viper.GetString(entityNameFlag),
			EntityType: entityType,
		}
	} else if id == "" {
		return fmt.Errorf("--id must not be empty")
	}

	client, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewExceptionServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to server", err)
	}
	defer closeConn()

	// The name lookup closes its own client and cancels its child context before returning.
	ctx := cmd.Context()
	if lookup != nil {
		id, err = findExceptionID(cmd, client, lookup, profile, rule)
		if err != nil {
			return err
		}
	}

	_, err = client.DeleteException(ctx, &minderv1.DeleteExceptionRequest{
		Context: &minderv1.Context{Project: &project},
		Id:      id,
	})
	if err != nil {
		return cli.MessageAndError("Error deleting exception", err)
	}

	cmd.PrintErrln("Successfully deleted exception with ID:", id)
	return nil
}

func findExceptionID(
	cmd *cobra.Command,
	client minderv1.ExceptionServiceClient,
	lookup *minderv1.GetEntityByNameRequest,
	profile, rule string,
) (string, error) {
	entityClient, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewEntityInstanceServiceClient)
	if err != nil {
		return "", cli.MessageAndError("Error connecting to server", err)
	}
	defer closeConn()

	entity, err := entityClient.GetEntityByName(cmd.Context(), lookup)
	if err != nil {
		return "", cli.MessageAndError("Error getting entity by name", err)
	}
	name := lookup.GetName()
	entityID := entity.GetEntity().GetId()
	if entityID == "" {
		return "", fmt.Errorf("entity %q has no ID", name)
	}

	project := lookup.GetContext().GetProjectId()
	resp, err := client.ListExceptions(cmd.Context(), &minderv1.ListExceptionsRequest{
		Context: &minderv1.Context{Project: &project},
	})
	if err != nil {
		return "", cli.MessageAndError("Error listing exceptions", err)
	}

	var match *minderv1.Exception
	for _, exception := range resp.GetExceptions() {
		if exception.GetEntity().GetId() != entityID ||
			exception.GetProfileName() != profile ||
			exception.GetRuleName() != rule {
			continue
		}
		if match != nil {
			return "", fmt.Errorf("multiple active exceptions match entity %q, profile %q, and rule %q", name, profile, rule)
		}
		match = exception
	}
	if match == nil {
		return "", fmt.Errorf("no active exception found for entity %q, profile %q, and rule %q", name, profile, rule)
	}
	if match.GetId() == "" {
		return "", fmt.Errorf("matching exception has no ID")
	}
	return match.GetId(), nil
}

func init() {
	ExceptionCmd.AddCommand(deleteCmd)
	deleteCmd.Flags().StringP("id", "i", "", "UUID of the exception to delete")
	deleteCmd.Flags().String(entityNameFlag, "", "Name of the entity covered by the exception")
	deleteCmd.Flags().String("entity-type", "", "Type of the entity (e.g. repository, artifact, pull_request)")
	deleteCmd.Flags().String("provider", "", "Provider of the entity (e.g. github)")
	deleteCmd.Flags().String("profile", "", "Name of the profile containing the rule")
	deleteCmd.Flags().String("rule", "", "Name of the rule covered by the exception")
	deleteCmd.MarkFlagsOneRequired("id", entityNameFlag)
	deleteCmd.MarkFlagsMutuallyExclusive("id", entityNameFlag)
	deleteCmd.MarkFlagsRequiredTogether(entityNameFlag, "entity-type", "provider", "profile", "rule")
}
