// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package role

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var denyCmd = &cobra.Command{
	Use:   "deny",
	Short: "Deny a role to a subject on a project within the minder control plane",
	Long: `The minder project role deny command removes a user from a role grant
on a particular project.`,
	Args: cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return err
		}
		return cli.ValidateExclusiveSelectors(cmd, "sub", "email")
	},
	RunE: DenyCommand,
}

// DenyCommand is the command for removing a role assignment from a project
func DenyCommand(cmd *cobra.Command, _ []string) error {
	sub := viper.GetString("sub")
	r := viper.GetString("role")
	project := viper.GetString("project")
	email := viper.GetString("email")

	// No longer print usage on returned error, since we've parsed our inputs
	// See https://github.com/spf13/cobra/issues/340#issuecomment-374617413
	cmd.SilenceUsage = true

	client, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewPermissionsServiceClient)
	if err != nil {
		return err
	}
	defer cleanup()

	roleAssignment := &minderv1.RoleAssignment{
		Role:    r,
		Subject: sub,
	}
	failMsg := "Error denying role"
	successMsg := "Denied role successfully."
	// Only send an email if one is provided
	if email != "" {
		roleAssignment = &minderv1.RoleAssignment{
			Role:  r,
			Email: email,
		}
		failMsg = "Error deleting an invite"
		successMsg = "Invite deleted successfully."
	}

	_, err = client.RemoveRole(cmd.Context(), &minderv1.RemoveRoleRequest{
		Context: &minderv1.Context{
			Project: &project,
		},
		RoleAssignment: roleAssignment,
	})
	if err != nil {
		return cli.MessageAndError(failMsg, err)
	}

	cmd.PrintErrln(successMsg)
	return nil
}

func init() {
	RoleCmd.AddCommand(denyCmd)

	denyCmd.Flags().StringP("role", "r", "", "the role to grant")
	denyCmd.Flags().StringP("sub", "s", "", "subject to grant access to")
	denyCmd.Flags().StringP("email", "e", "", "email to send invitation to")
	denyCmd.MarkFlagsOneRequired("sub", "email")
	denyCmd.MarkFlagsMutuallyExclusive("sub", "email")
	if err := denyCmd.MarkFlagRequired("role"); err != nil {
		denyCmd.Print("Error marking `role` flag as required.")
		os.Exit(1)
	}
}
