// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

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

	var entityID string
	if cmd.Flags().Changed(entityNameFlag) {
		for _, flag := range []string{"profile", "rule"} {
			if viper.GetString(flag) == "" {
				return fmt.Errorf("--%s must not be empty", flag)
			}
		}

		resolvedID, err := resolveEntityID(cmd, project)
		if err != nil {
			return err
		}
		entityID = resolvedID
	} else if id == "" {
		return fmt.Errorf("--id must not be empty")
	}

	client, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewExceptionServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to server", err)
	}
	defer closeConn()

	if entityID != "" {
		id, err = findExceptionID(cmd, client, project, entityID, profile, rule)
		if err != nil {
			return err
		}
	}

	_, err = client.DeleteException(cmd.Context(), &minderv1.DeleteExceptionRequest{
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
	project, entityID, profile, rule string,
) (string, error) {
	resp, err := client.ListExceptions(cmd.Context(), &minderv1.ListExceptionsRequest{
		Context: &minderv1.Context{Project: &project},
	})
	if err != nil {
		return "", cli.MessageAndError("Error listing exceptions", err)
	}

	name := viper.GetString(entityNameFlag)
	var match, caseMatch *minderv1.Exception
	caseMatches := 0
	for _, exception := range resp.GetExceptions() {
		if exception.GetEntity().GetId() != entityID {
			continue
		}
		if exception.GetProfileName() != profile || exception.GetRuleName() != rule {
			if strings.EqualFold(exception.GetProfileName(), profile) && strings.EqualFold(exception.GetRuleName(), rule) {
				caseMatch = exception
				caseMatches++
			}
			continue
		}
		if match != nil {
			return "", fmt.Errorf("multiple active exceptions match entity %q, profile %q, and rule %q", name, profile, rule)
		}
		match = exception
	}
	if match == nil {
		if caseMatches == 1 {
			return "", fmt.Errorf(
				"no active exception found for entity %q, profile %q, and rule %q. Did you mean profile %q and rule %q?",
				name, profile, rule, caseMatch.GetProfileName(), caseMatch.GetRuleName(),
			)
		}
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
	addEntitySelectorFlags(deleteCmd, "id")
	deleteCmd.Flags().String("profile", "", "Name of the profile containing the rule")
	deleteCmd.Flags().String("rule", "", "Name of the rule covered by the exception")
	deleteCmd.MarkFlagsRequiredTogether(entityNameFlag, "profile", "rule")
}
