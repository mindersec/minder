// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/grpc"

	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/pkg/config"
	clientconfig "github.com/mindersec/minder/pkg/config/client"
)

// logoutCmd represents the logout command
var logoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Logout from minder control plane.",
	Long:  `Logout from minder control plane. Credentials will be removed from $XDG_CONFIG_HOME/minder/`,
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		clientConfig, err := config.ReadConfigFromViper[clientconfig.Config](viper.GetViper())
		if err != nil {
			return cli.MessageAndError("Unable to read config", err)
		}
		// No longer print usage on returned error, since we've parsed our inputs
		// See https://github.com/spf13/cobra/issues/340#issuecomment-374617413
		cmd.SilenceUsage = true

		if err := cli.RemoveCredentials(clientConfig.GRPCClientConfig.GetGRPCAddress()); err != nil {
			return cli.MessageAndError("Error removing credentials", err)
		}

		// The browser session lives at the identity provider. Use the issuer the server
		// advertises in WWW-Authenticate, falling back to the static configuration, so
		// this works when the public issuer differs from the configured issuer_url.
		grpcCfg := clientConfig.GRPCClientConfig
		opts := []grpc.DialOption{grpcCfg.TransportCredentialsOption()}
		realmURL, err := cli.GetRealmUrl(cmd, grpcCfg.GetGRPCAddress(), opts,
			clientConfig.Identity.CLI.IssuerUrl, clientConfig.Identity.CLI.Realm)
		if err != nil {
			return cli.MessageAndError("Error parsing issuer URL", err)
		}

		cmd.PrintErrln(cli.SuccessBanner.Render("You have successfully logged out of the CLI."))

		// The CLI logout has already succeeded, so a discovery failure only drops the browser hint.
		disc, err := cli.DiscoverOIDCConfig(cmd.Context(), realmURL, nil)
		if err == nil && disc.EndSessionEndpoint != "" {
			cmd.PrintErrf("If you would like to log out of the browser, you can visit %s\n", disc.EndSessionEndpoint)
		}
		return nil
	},
}

func init() {
	AuthCmd.AddCommand(logoutCmd)
}
