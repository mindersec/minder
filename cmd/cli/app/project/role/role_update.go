// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package role

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "update a role to a subject on a project",
	Long: `The minder project role update command allows one to update a role
to a user (subject) on a particular project, or update an existing invitation.

Note: Invitation codes are one-time bearer tokens. Anyone with access to the code
or URL can use it to join the project. Share invitation codes only over trusted channels.`,
	Args: cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %w", err)
		}

		format := viper.GetString("output")

		if err := app.IsOutputFormatSupported(format); err != nil {
			return err
		}
		return cli.ValidateExclusiveSelectors(cmd, "sub", "email")
	},
	RunE: UpdateCommand,
}

// UpdateCommand is the command for granting roles
func UpdateCommand(cmd *cobra.Command, _ []string) error {
	role := viper.GetString("role")
	project := viper.GetString("project")
	sub := viper.GetString("sub")
	email := viper.GetString("email")
	format := viper.GetString("output")

	// No longer print usage on returned error, since we've parsed our inputs
	// See https://github.com/spf13/cobra/issues/340#issuecomment-374617413
	cmd.SilenceUsage = true

	client, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewPermissionsServiceClient)
	if err != nil {
		return err
	}
	defer cleanup()

	req := &minderv1.UpdateRoleRequest{
		Context: &minderv1.Context{
			Project: &project,
		},
		Roles:   []string{role},
		Subject: sub,
	}
	failMsg := "Error updating role"
	successMsg := "Updated role successfully."
	if email != "" {
		req.Email = email
		failMsg = "Error updating an invite"
		successMsg = "Invite updated successfully."
	}

	resp, err := client.UpdateRole(cmd.Context(), req)
	if err != nil {
		return cli.MessageAndError(failMsg, err)
	}

	switch format {
	case app.JSON, app.YAML:
		if err := cli.PrintProto(cmd, format, resp); err != nil {
			return err
		}
	case app.Table:
		cmd.PrintErrln(successMsg)
		// If it was an invitation, print the invite details
		if len(resp.Invitations) != 0 {
			for _, r := range resp.Invitations {
				cmd.PrintErrf(
					"Updated an invite for %s to %s on %s\n\n"+
						"The invitee can accept it by running: \n\nminder auth invite accept %s\n",
					r.Email, r.Role, r.Project, r.Code,
				)
				if r.InviteUrl != "" {
					cmd.PrintErrf("\nOr by visiting: %s\n", r.InviteUrl)
				}
			}
		} else {
			// Otherwise, print the role assignments if it was about updating a role
			t := initializeTableForGrantListRoleAssignments(cmd.OutOrStdout())
			for _, r := range resp.RoleAssignments {
				t.AddRow(fmt.Sprintf("%s / %s", r.DisplayName, r.Subject), r.Role, *r.Project)
			}
			t.Render()
		}
	}

	if len(resp.Invitations) != 0 {
		cmd.PrintErrf("\n%s\n", inviteBearerWarning)
	}
	return nil
}

func init() {
	RoleCmd.AddCommand(updateCmd)

	updateCmd.Flags().StringP("role", "r", "", "the role to update it to")
	updateCmd.Flags().StringP("sub", "s", "", "subject to update role access for")
	updateCmd.Flags().StringP("email", "e", "", "email to send invitation to")
	updateCmd.Flags().StringP("output", "o", app.Table,
		fmt.Sprintf("Output format (one of %s)", strings.Join(app.SupportedOutputFormats(), ",")))
	updateCmd.MarkFlagsOneRequired("sub", "email")
	updateCmd.MarkFlagsMutuallyExclusive("sub", "email")
}
