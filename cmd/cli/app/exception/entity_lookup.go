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

const (
	entityNameFlag     = "entity-name"
	entityTypeFlag     = "entity-type"
	entityProviderFlag = "provider"
)

func addEntitySelectorFlags(cmd *cobra.Command, idFlag string) {
	cmd.Flags().String(entityTypeFlag, "",
		"Type of the entity to look up by name (e.g. repository, artifact, pull_request)")
	cmd.Flags().String(entityProviderFlag, "", "Name of the provider of the entity to look up by name, i.e. github")
	cmd.Flags().String(entityNameFlag, "", "Name of the entity to look up, e.g. mindersec/minder")

	cmd.MarkFlagsOneRequired(idFlag, entityNameFlag)
	cmd.MarkFlagsMutuallyExclusive(idFlag, entityNameFlag)
	cmd.MarkFlagsMutuallyExclusive(idFlag, entityTypeFlag)
	cmd.MarkFlagsMutuallyExclusive(idFlag, entityProviderFlag)
	cmd.MarkFlagsRequiredTogether(entityTypeFlag, entityProviderFlag, entityNameFlag)
}

// resolveEntityID looks up an entity by name, type and provider in the project.
func resolveEntityID(cmd *cobra.Command, project string) (string, error) {
	for _, flag := range []string{entityNameFlag, entityTypeFlag, entityProviderFlag} {
		if viper.GetString(flag) == "" {
			return "", fmt.Errorf("--%s must not be empty", flag)
		}
	}

	entityTypeStr := viper.GetString(entityTypeFlag)
	entityType := minderv1.EntityFromString(entityTypeStr)
	if entityType == minderv1.Entity_ENTITY_UNSPECIFIED {
		return "", fmt.Errorf("invalid entity type %q", entityTypeStr)
	}

	// GetCLIClient replaces the command's context with one that closeConn
	// cancels. Restore the original context for subsequent RPCs.
	origCtx := cmd.Context()
	defer cmd.SetContext(origCtx)

	client, closeConn, err := cli.GetCLIClient(cmd, minderv1.NewEntityInstanceServiceClient)
	if err != nil {
		return "", cli.MessageAndError("Error connecting to server", err)
	}
	defer closeConn()

	name := viper.GetString(entityNameFlag)
	resp, err := client.GetEntityByName(cmd.Context(), &minderv1.GetEntityByNameRequest{
		Context: &minderv1.ContextV2{
			ProjectId: project,
			Provider:  viper.GetString(entityProviderFlag),
		},
		Name:       name,
		EntityType: entityType,
	})
	if err != nil {
		return "", cli.MessageAndError("Error looking up entity by name", err)
	}

	id := resp.GetEntity().GetId()
	if id == "" {
		return "", fmt.Errorf("entity %q has no ID", name)
	}
	return id, nil
}
