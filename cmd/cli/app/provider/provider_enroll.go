// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pkg/browser"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"gopkg.in/yaml.v3"

	"github.com/mindersec/minder/internal/util"
	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/internal/util/rand"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// Response is the response from the OAuth callback server.
type Response struct {
	Status string `json:"status"`
}

const (
	// MAX_WAIT is the maximum number of calls to the gRPC server before stopping.
	MAX_WAIT = time.Duration(5 * time.Minute)

	// legacyGitHubProvider is the legacy GitHub OAuth provider class
	legacyGitHubProvider = minderv1.ProviderClass_PROVIDER_CLASS_GITHUB

	// githubAppProvider is the name used to identify the new GitHub App provider class
	githubAppProvider = minderv1.ProviderClass_PROVIDER_CLASS_GITHUB_APP
)

var enrollCmd = &cobra.Command{
	Use:   "enroll",
	Short: "Enroll a provider within the minder control plane",
	Long: `The minder provider enroll command allows a user to enroll a provider
such as GitHub into the minder control plane. Once enrolled, users can perform
actions such as adding repositories.`,
	Args: cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		return viper.BindPFlags(cmd.Flags())
	},
	RunE: EnrollProviderCmd,
}

// EnrollProviderCmd is the cobra command function for enrolling a provider.
func EnrollProviderCmd(cmd *cobra.Command, _ []string) error {
	providerClient, provCleanup, err := cli.GetCLIClient(cmd, minderv1.NewProvidersServiceClient)
	if err != nil {
		return err
	}
	defer provCleanup()

	oauthClient, oauthCleanup, err := cli.GetCLIClient(cmd, minderv1.NewOAuthServiceClient)
	if err != nil {
		return err
	}
	defer oauthCleanup()

	return enrollProviderWithClients(cmd.Context(), cmd, providerClient, oauthClient)
}

func enrollProviderWithClients(
	ctx context.Context,
	cmd *cobra.Command,
	providerClient minderv1.ProvidersServiceClient,
	oauthClient minderv1.OAuthServiceClient,
) error {
	// TODO: get rid of provider flag, only use class
	provider := cmp.Or(viper.GetString("provider"), viper.GetString("class"))
	providerName := viper.GetString("name")
	if providerName == "" {
		providerName = provider
	}
	project := viper.GetString("project")
	token := viper.GetString("token")
	owner := viper.GetString("owner")
	yesFlag := viper.GetBool("yes")
	skipBrowser := viper.GetBool("skip-browser")
	cfgFlag := viper.GetString("provider-config")

	// No longer print usage on returned error, since we've parsed our inputs
	// See https://github.com/spf13/cobra/issues/340#issuecomment-374617413
	cmd.SilenceUsage = true

	// Ask for confirmation if an owner is set on purpose
	ownerPromptStr := "your personal account"
	if owner != "" {
		ownerPromptStr = fmt.Sprintf("the %s organisation", owner)
	}

	// Only show this option for the legacy flow
	// TODO: split this into multiple subcommands so we do not need to have
	// checks like this per flag
	// The Github App flow will ask these questions in the browser
	if !yesFlag && provider == legacyGitHubProvider.ToString() {
		yes := cli.PrintYesNoPrompt(cmd,
			fmt.Sprintf("You are about to enroll repositories from %s.", ownerPromptStr),
			"Do you confirm?",
			"Enroll operation cancelled.",
			true)
		if !yes {
			return nil
		}
	}

	config, err := providerConfigFromArg(ctx, cfgFlag, cmd.InOrStdin())
	if err != nil {
		return cli.MessageAndError("Error reading provider configuration", err)
	}

	// the token only applies to the old flow
	// TODO: allow for token to be passed in if the provider allows it, don't hardcode
	userFlow, err := supportsToken(ctx, providerClient, provider, project)
	if err != nil {
		return cli.MessageAndError("Error checking provider support", err)
	}

	if token != "" && userFlow {
		return enrollUsingToken(ctx, cmd, oauthClient, providerClient, providerName, provider, project, token, owner, config)
	}

	// This will have a different timeout
	enrollemntCtx := cmd.Context()

	return enrollUsingOAuth2Flow(
		enrollemntCtx, cmd, oauthClient, providerClient, providerName, provider, project, owner, skipBrowser, config)
}

func enrollUsingToken(
	ctx context.Context,
	cmd *cobra.Command,
	client minderv1.OAuthServiceClient,
	provClient minderv1.ProvidersServiceClient,
	providerName string,
	providerClass string,
	project string,
	token string,
	owner string,
	providerConfig *structpb.Struct,
) error {
	_, err := provClient.CreateProvider(ctx, &minderv1.CreateProviderRequest{
		Context: &minderv1.Context{Provider: &providerName, Project: &project},
		Provider: &minderv1.Provider{
			Name:   providerName,
			Class:  providerClass,
			Config: providerConfig,
		},
	})
	st, ok := status.FromError(err)
	if !ok {
		// We can't parse the error, so just return it
		return err
	}

	if st.Code() != codes.AlreadyExists && st.Code() != codes.OK {
		return err
	}

	// the provider already exists, turn this call into an update of the token
	_, err = client.StoreProviderToken(ctx, &minderv1.StoreProviderTokenRequest{
		Context:     &minderv1.Context{Provider: &providerName, Project: &project},
		AccessToken: token,
		Owner:       &owner,
	})
	if err != nil {
		return cli.MessageAndError("Error storing token", err)
	}

	cmd.PrintErrln("Provider enrolled successfully")
	return nil
}

func enrollUsingOAuth2Flow(
	ctx context.Context,
	cmd *cobra.Command,
	oauthClient minderv1.OAuthServiceClient,
	providerClient minderv1.ProvidersServiceClient,
	providerName string,
	providerClass string,
	project string,
	owner string,
	skipBrowser bool,
	providerConfig *structpb.Struct,
) error {
	oAuthCallbackCtx, oAuthCancel := context.WithTimeout(ctx, MAX_WAIT+5*time.Second)
	defer oAuthCancel()
	legacyProviderEnrolled, err := hasLegacyProvider(ctx, providerClient, project)
	if err != nil {
		return cli.MessageAndError("Error getting existing providers", err)
	}

	// If the user is using the legacy GitHub provider, don't let them enroll a new provider.
	// However, they may update the credentials for the existing provider.
	if legacyProviderEnrolled && providerName != legacyGitHubProvider.ToString() {
		return fmt.Errorf("it seems you are using the legacy github provider. " +
			"If you would like to enroll a new provider, please delete your existing provider by " +
			"running \"minder provider delete --name github\"")
	}

	// Get random port
	port, err := rand.GetRandomPort()
	if err != nil {
		return cli.MessageAndError("Error getting random port", err)
	}

	resp, err := oauthClient.GetAuthorizationURL(ctx, &minderv1.GetAuthorizationURLRequest{
		Context:       &minderv1.Context{Provider: &providerName, Project: &project},
		Cli:           true,
		Owner:         &owner,
		Config:        providerConfig,
		ProviderClass: providerClass,
	})
	if err != nil {
		return cli.MessageAndError("error getting authorization URL", err)
	}

	cmd.PrintErrf("Your browser will now be opened to: %s\n", resp.GetUrl())
	cmd.PrintErrln("Please follow the instructions on the page to complete the enrollment flow.")
	cmd.PrintErrln("Once the flow is complete, the CLI will close")
	cmd.PrintErrln("If this is a headless environment, please copy and paste the URL into a browser on a different machine.")
	cmd.PrintErrf("Enrollment will time out after %.1f minutes.\n", MAX_WAIT.Minutes())

	if !skipBrowser {
		if err := browser.OpenURL(resp.GetUrl()); err != nil {
			fmt.Fprintf(os.Stderr, "Error opening browser: %s\n", err)
			cmd.PrintErrln("Please copy and paste the URL into a browser.")
		}
	}
	openTime := time.Now()

	done := make(chan bool)

	go callBackServer(oAuthCallbackCtx, cmd, project, int(port), done, oauthClient, openTime, resp.GetState())

	success := <-done

	if success {
		cmd.PrintErrln("Provider enrolled successfully")
	} else {
		cmd.PrintErrln("Failed to enroll provider")
	}
	return nil
}

func hasLegacyProvider(ctx context.Context, providerClient minderv1.ProvidersServiceClient, project string) (bool, error) {
	cursor := ""

	for {
		resp, err := providerClient.ListProviders(ctx, &minderv1.ListProvidersRequest{
			Context: &minderv1.Context{
				Project: &project,
			},
			Cursor: cursor,
		})
		if err != nil {
			return false, err
		}

		// check if a legacy GitHub provider is already enrolled
		for _, p := range resp.Providers {
			if p.GetClass() == legacyGitHubProvider.ToString() &&
				p.GetCredentialsState() == minderv1.CredentialsState_CREDENTIALS_STATE_SET.ToString() {
				return true, nil
			}
		}

		if resp.Cursor == "" {
			break
		}

		cursor = resp.Cursor
	}
	return false, nil
}

// callBackServer starts a server and handler to listen for the OAuth callback.
// It will wait for either a success or failure response from the server.
func callBackServer(ctx context.Context, cmd *cobra.Command, project string, port int, done chan bool,
	client minderv1.OAuthServiceClient, openTime time.Time, state string) {
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		ReadHeaderTimeout: time.Second * 10, // Set an appropriate timeout value
	}

	// Start the server in a goroutine
	cmd.PrintErrln("Listening for enrollment flow to complete on port", port)
	go func() {
		_ = server.ListenAndServe()
	}()

	// Start a goroutine for periodic gRPC calls
	defer func() {
		if err := server.Close(); err != nil {
			// Handle the error appropriately, such as logging or returning an error message.
			cmd.PrintErrf("Error closing server: %s", err)
		}
		close(done)
	}()

	for {
		time.Sleep(time.Second)

		// create a shorter lived context for any client calls
		clientCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		res, err := client.VerifyProviderCredential(clientCtx, &minderv1.VerifyProviderCredentialRequest{
			// do not set the provider because it may not be created yet
			Context:         &minderv1.Context{Project: &project},
			EnrollmentNonce: state,
		})
		if err == nil && res.Created {
			done <- true
			return
		}
		if err != nil || res.Created {
			cmd.PrintErrf("Error calling server: %s\n", err)
			done <- false
			break
		}
		if time.Now().After(openTime.Add(MAX_WAIT)) {
			cmd.PrintErrf("Timeout waiting for enrollment flow to complete...\n")
			done <- false
			break
		}
	}
}

func providerConfigFromArg(ctx context.Context, configSource string, dashReader io.Reader) (*structpb.Struct, error) {
	if configSource == "" {
		return nil, nil
	}

	reader, closer, err := util.OpenFileArgContext(ctx, configSource, dashReader)
	if err != nil {
		return nil, fmt.Errorf("error opening file arg: %w", err)
	}
	defer closer()

	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("error reading provider configuration: %w", err)
	}

	var config map[string]any
	switch configSource {
	case "-":
		if jsonErr := json.Unmarshal(data, &config); jsonErr != nil {
			config = nil
			if yamlErr := yaml.NewDecoder(bytes.NewReader(data)).Decode(&config); yamlErr != nil {
				err = fmt.Errorf("JSON: %w; YAML: %w", jsonErr, yamlErr)
			}
		}
	default:
		switch ext := strings.ToLower(filepath.Ext(configSource)); ext {
		case ".json":
			err = json.Unmarshal(data, &config)
		case ".yaml", ".yml":
			err = yaml.NewDecoder(bytes.NewReader(data)).Decode(&config)
		default:
			return nil, fmt.Errorf("unsupported provider configuration extension %q: use .json, .yaml, or .yml", ext)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("error parsing provider configuration: %w", err)
	}

	return structpb.NewStruct(config)
}

func supportsToken(
	ctx context.Context,
	providerClient minderv1.ProvidersServiceClient,
	providerClass string,
	project string,
) (bool, error) {
	resp, err := providerClient.ListProviderClasses(ctx, &minderv1.ListProviderClassesRequest{
		Context: &minderv1.Context{Project: &project},
	})
	if err != nil {
		return false, err
	}

	for _, info := range resp.GetProviderClassInfos() {
		if info.GetClass() != providerClass {
			continue
		}

		return slices.Contains(
			info.GetSupportedAuthFlows(),
			minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
		), nil
	}

	return false, fmt.Errorf("provider class %s not supported", providerClass)
}

func init() {
	ProviderCmd.AddCommand(enrollCmd)
	// Flags
	enrollCmd.Flags().StringP("token", "t", "", "Personal Access Token (PAT) to use for enrollment (Legacy GitHub only)")
	enrollCmd.Flags().StringP("owner", "o", "", "Owner to filter on for provider resources (Legacy GitHub only)")
	enrollCmd.Flags().BoolP("yes", "y", false, "Bypass any yes/no prompts when enrolling a new provider")
	enrollCmd.Flags().StringP("class", "c", githubAppProvider.ToString(), "Provider class, defaults to github-app")
	enrollCmd.Flags().StringP("provider-config", "f", "", "Path to a JSON or YAML provider configuration (or - for stdin)")
	enrollCmd.Flags().StringP("name", "n", "", "Name of the new provider. (Only when using a token)")

	// Bind flags
	if err := viper.BindPFlag("token", enrollCmd.Flags().Lookup("token")); err != nil {
		enrollCmd.Printf("Error binding flag: %s", err)
		os.Exit(1)
	}
	if err := viper.BindPFlag("owner", enrollCmd.Flags().Lookup("owner")); err != nil {
		enrollCmd.Printf("Error binding flag: %s", err)
		os.Exit(1)
	}

	// hidden flags
	enrollCmd.Flags().BoolP("skip-browser", "", false, "Skip opening the browser for OAuth flow")
}
