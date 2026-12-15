// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package quickstart provides the quickstart command for the minder CLI
// which is used to provide the means to quickly get started with minder.
package quickstart

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/template"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/cmd/cli/app/auth"
	minderprov "github.com/mindersec/minder/cmd/cli/app/provider"
	"github.com/mindersec/minder/cmd/cli/app/repo"
	ghclient "github.com/mindersec/minder/internal/providers/github/clients"
	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/pkg/api"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/fileconvert"
	"github.com/mindersec/minder/pkg/profiles"
)

const (
	// DefaultPolicyURL points to the self-contained OpenSSF security-baseline
	// bundle in minder-rules-and-profiles. The bundle carries the profile, its
	// rule types, and the data sources the rule types need, which quickstart
	// applies together.
	// nolint:lll
	DefaultPolicyURL = "https://github.com/mindersec/minder-rules-and-profiles?security-baseline"

	// nolint:lll
	stepPromptMsgWelcome = `
Welcome! 👋 

You are about to go through the quickstart process for Minder. Throughout this, you will: 

* Authenticate and initialize your account
* Review the baseline security policy to apply
* Enroll your provider (e.g. GitHub)
* Register your repositories
* Apply the security policy and profiles

Let's get started!
`
	// nolint:lll
	stepPromptMsgEnroll = `
Step 2 - Enroll your provider.

This will enroll the provider for your repositories.

Currently Minder works with GitHub, GitLab, and OCI registries, with more providers planned!

The command we are about to run is:

minder provider enroll
`
	// nolint:lll
	stepPromptMsgRegister = `
Step 3 - Register your repositories.

Now that you have enrolled your provider successfully, you can register your repositories with Minder.

The command we are about to run is:

minder repo register
`
	// nolint:lll
	stepPromptMsgFinishBase = `
You can now continue to explore Minder's features by adding or removing repositories, configuring custom profiles, and reviewing evaluation status.

For more information about Minder, see the following resources:

GitHub:
* https://github.com/mindersec/minder
Official documentation:
* https://docs.mindersec.dev
CLI commands:
* https://docs.mindersec.dev/ref/cli/minder
Minder Rules & profiles:
* https://github.com/mindersec/minder-rules-and-profiles

Thank you for using Minder!
`
	// nolint:lll
	stepPromptMsgFinishOK = `
Congratulations! 🎉 You've now successfully configured your baseline security posture in Minder!

`
	// nolint:lll
	stepCancelMsgPolicyApplied = "Stopped here. The security policy has already been applied to your project; run minder quickstart again to enroll a provider and register repositories."
	// nolint:lll
	stepCancelMsgProviderEnrolled = "Stopped here. Your security policy is applied and your provider is enrolled; run minder quickstart again to register repositories."
)

// RuleTypeDetail holds descriptive info about a rule type
type RuleTypeDetail struct {
	Name        string
	DisplayName string
	Description string
}

// ProfileDetail holds descriptive info and remediation setting for a profile
type ProfileDetail struct {
	Name        string
	DisplayName string
	Remediate   string
	Alert       string
}

// PolicySummary describes the resources contained in a policy
type PolicySummary struct {
	RuleTypes []RuleTypeDetail
	Profiles  []ProfileDetail
}

var cmd = &cobra.Command{
	Use:    "quickstart",
	Short:  "Quickstart minder",
	Long:   "The quickstart command provides the means to quickly get started with minder",
	Args:   cobra.NoArgs,
	Hidden: true,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		return viper.BindPFlag("class", cmd.Flags().Lookup("provider"))
	},
	RunE: cli.GRPCClientWrapRunE(quickstartCommand),
}

func quickstartCommand(
	_ context.Context,
	cmd *cobra.Command,
	_ []string,
	conn *grpc.ClientConn,
) error {
	return runQuickstart(cmd, conn, cli.PrintYesNoPrompt)
}

//nolint:gocyclo
func runQuickstart(
	cmd *cobra.Command,
	conn *grpc.ClientConn,
	confirm func(*cobra.Command, string, string, string, bool) bool,
) error {
	var err error
	profileClient := minderv1.NewProfileServiceClient(conn)
	ruleClient := minderv1.NewRuleTypeServiceClient(conn)
	dataSourceClient := minderv1.NewDataSourceServiceClient(conn)

	project := viper.GetString("project")
	policyURL := viper.GetString("policy-url")
	if policyURL == "" {
		policyURL = DefaultPolicyURL
	}

	// No longer print usage on returned error, since we've parsed our inputs
	// See https://github.com/spf13/cobra/issues/340#issuecomment-374617413
	cmd.SilenceUsage = true

	// Confirm user wants to go through the quickstart process
	yes := confirm(cmd,
		stepPromptMsgWelcome,
		"Proceed?",
		"Quickstart operation cancelled.",
		true)
	if !yes {
		return nil
	}

	// Ensure user is logged in
	userClient := minderv1.NewUserServiceClient(conn)
	_, err = userClient.GetUser(cmd.Context(), &minderv1.GetUserRequest{})
	if err != nil {
		err = loginPromptErrWrapper(cmd, conn, err)
		if err != nil {
			return cli.MessageAndError("", err)
		}
		// User logged in successfully - re-create gRPC connection
		newConn, err := cli.GrpcForCommand(cmd, viper.GetViper())
		if err != nil {
			return err
		}
		defer newConn.Close()

		conn = newConn
		profileClient = minderv1.NewProfileServiceClient(conn)
		ruleClient = minderv1.NewRuleTypeServiceClient(conn)
		dataSourceClient = minderv1.NewDataSourceServiceClient(conn)
	}

	// Step 1: Fetch and describe policy up-front
	cmd.PrintErrln("Fetching baseline security policy from:", policyURL)
	resources, summary, err := fetchPolicyResources(cmd.Context(), cmd.PrintErrf, policyURL)
	if err != nil {
		return cli.MessageAndError("Error fetching security policy", err)
	}

	describeMsg, err := describePolicy(policyURL, summary)
	if err != nil {
		return cli.MessageAndError("Error describing security policy", err)
	}
	yes = confirm(cmd,
		describeMsg,
		"Accept policy and proceed?",
		"Quickstart operation cancelled.",
		true)
	if !yes {
		return nil
	}

	if err := applyPolicyResources(cmd, ruleClient, profileClient, dataSourceClient, project, resources); err != nil {
		return err
	}

	// Step 2: Enroll provider
	yes = confirm(cmd,
		stepPromptMsgEnroll,
		"Proceed?",
		stepCancelMsgPolicyApplied,
		true)
	if !yes {
		return nil
	}

	quickstartCtx := cmd.Context()
	defer cmd.SetContext(quickstartCtx)
	ctx, cancel := getQuickstartContext(quickstartCtx, viper.GetViper())

	ctx = cli.WithRPCClient[minderv1.ProvidersServiceClient](ctx, minderv1.NewProvidersServiceClient(conn))
	ctx = cli.WithRPCClient[minderv1.OAuthServiceClient](ctx, minderv1.NewOAuthServiceClient(conn))
	cmd.SetContext(ctx)
	err = minderprov.EnrollProviderCmd(cmd, []string{})
	cancel()
	// Enrollment leaves a canceled RPC context on the command.
	cmd.SetContext(quickstartCtx)
	if err != nil {
		return cli.MessageAndError("Error enrolling provider", err)
	}

	// Step 3: Register repositories
	yes = confirm(cmd,
		stepPromptMsgRegister,
		"Proceed?",
		stepCancelMsgProviderEnrolled,
		true)
	if !yes {
		return nil
	}

	ctx, cancel = getQuickstartContext(cmd.Context(), viper.GetViper())
	defer cancel()

	cmd.SetContext(ctx)
	err = repo.RegisterCmd(cmd, []string{})
	if err != nil {
		return cli.MessageAndError("Error registering repositories", err)
	}

	cmd.PrintErrln(cli.SuccessBanner.Render(stepPromptMsgFinishOK + stepPromptMsgFinishBase))
	return nil
}

// fetchPolicyResources retrieves resources from a remote git URL, HTTP URL, or local path
func fetchPolicyResources(
	ctx context.Context,
	printer fileconvert.Printer,
	rawURL string,
) ([]minderv1.ResourceMeta, PolicySummary, error) {
	var resources []minderv1.ResourceMeta
	var err error

	// Clone Git repositories; fetch direct resource URLs as files.
	if fileconvert.IsGitRepositoryURL(rawURL) {
		resources, err = fileconvert.ResourcesFromGit(ctx, printer, rawURL)
	} else {
		resources, err = fileconvert.ResourcesFromPaths(ctx, nil, printer, rawURL)
	}

	if err != nil {
		return nil, PolicySummary{}, err
	}
	if len(resources) == 0 {
		return nil, PolicySummary{}, fmt.Errorf("no resources found at %s", rawURL)
	}

	summary := summarizeResources(resources)
	if len(summary.Profiles) == 0 {
		return nil, PolicySummary{}, fmt.Errorf("no profiles found at %s", rawURL)
	}
	if err := validateProfileRuleTypes(resources); err != nil {
		return nil, PolicySummary{}, fmt.Errorf("%s: %w", rawURL, err)
	}
	return resources, summary, nil
}

// validateProfileRuleTypes verifies that every rule type referenced by the
// fetched profiles is part of the same source. A raw profile URL only carries
// the profile, so applying it to a fresh project would fail later with
// "cannot find rule type". The same check catches a repository subdirectory
// that has profiles but not the rule types they use.
func validateProfileRuleTypes(resources []minderv1.ResourceMeta) error {
	available := make(map[string]struct{})
	for _, res := range resources {
		if rt, ok := res.(*minderv1.RuleType); ok {
			available[rt.GetName()] = struct{}{}
		}
	}

	missing := make(map[string]struct{})
	for _, res := range resources {
		prof, ok := res.(*minderv1.Profile)
		if !ok {
			continue
		}
		// The callback never fails, so the traversal error can be ignored.
		_ = profiles.TraverseAllRulesForPipeline(prof, func(rule *minderv1.Profile_Rule) error {
			if _, ok := available[rule.GetType()]; !ok {
				missing[rule.GetType()] = struct{}{}
			}
			return nil
		})
	}

	if len(missing) == 0 {
		return nil
	}

	names := make([]string, 0, len(missing))
	for name := range missing {
		names = append(names, name)
	}
	slices.Sort(names)
	return fmt.Errorf(
		"profiles reference rule types that are missing from the source: %s; "+
			"a raw profile file must also contain its rule types, or point at a directory or repository subdirectory that does",
		strings.Join(names, ", "),
	)
}

// summarizeResources extracts rule types and profiles for human review
func summarizeResources(resources []minderv1.ResourceMeta) PolicySummary {
	var summary PolicySummary
	for _, res := range resources {
		switch r := res.(type) {
		case *minderv1.RuleType:
			detail := RuleTypeDetail{
				Name:        r.GetName(),
				DisplayName: cmp.Or(r.GetDisplayName(), r.GetName()),
				Description: r.GetDescription(),
			}
			summary.RuleTypes = append(summary.RuleTypes, detail)
		case *minderv1.Profile:
			detail := ProfileDetail{
				Name:        r.GetName(),
				DisplayName: cmp.Or(r.GetDisplayName(), r.GetName()),
				Remediate:   cmp.Or(r.GetRemediate(), "off"),
				Alert:       cmp.Or(r.GetAlert(), "on"),
			}
			summary.Profiles = append(summary.Profiles, detail)
		}
	}
	return summary
}

var policyDescTmpl = template.Must(template.New("policyDesc").Parse(`
Step 1 - Review Security Baseline Policy.

Source: {{.PolicyURL}}

The following baseline controls will be configured in your project:
{{- if .Summary.RuleTypes}}

Rule Types:
{{- range .Summary.RuleTypes}}
{{- if .Description}}
  • {{.DisplayName}}: {{.Description}}
{{- else}}
  • {{.DisplayName}}
{{- end}}
{{- end}}
{{- end}}
{{- if .Summary.Profiles}}

Profiles:
{{- range .Summary.Profiles}}
  • {{.DisplayName}} (Remediate: {{.Remediate}}, Alert: {{.Alert}})
{{- end}}
{{- end}}

These rules continuously evaluate your repositories and alert or remediate non-compliant settings.
`))

// describePolicy formats rule types and profiles using policyDescTmpl.
func describePolicy(policyURL string, s PolicySummary) (string, error) {
	var b bytes.Buffer
	if err := policyDescTmpl.Execute(&b, struct {
		PolicyURL string
		Summary   PolicySummary
	}{
		PolicyURL: policyURL,
		Summary:   s,
	}); err != nil {
		return "", fmt.Errorf("failed to render policy summary: %w", err)
	}
	return b.String(), nil
}

// applyPolicyResources re-uses Upsert helpers from api package to apply resources
func applyPolicyResources(
	cmd *cobra.Command,
	ruleClient minderv1.RuleTypeServiceClient,
	profileClient minderv1.ProfileServiceClient,
	dataSourceClient minderv1.DataSourceServiceClient,
	project string,
	resources []minderv1.ResourceMeta,
) error {
	cmd.PrintErrln("Applying baseline security policy...")

	v1Context := &minderv1.Context{
		Project: &project,
	}
	v2Context := &minderv1.ContextV2{
		ProjectId: project,
	}

	var dataSources []*minderv1.DataSource
	var ruleTypes []*minderv1.RuleType
	var profileResources []*minderv1.Profile

	for _, res := range resources {
		switch r := res.(type) {
		case *minderv1.DataSource:
			r.Context = v2Context
			dataSources = append(dataSources, r)
		case *minderv1.RuleType:
			r.Context = v1Context
			ruleTypes = append(ruleTypes, r)
		case *minderv1.Profile:
			r.Context = v1Context
			profileResources = append(profileResources, r)
		}
	}

	// Each resource upsert gets its own timeout budget because baseline policies contain dozens of resources.
	// 1. DataSources
	for _, ds := range dataSources {
		if err := withQuickstartContext(cmd.Context(), func(ctx context.Context) error {
			return api.UpsertDataSource(ctx, dataSourceClient, ds)
		}); err != nil {
			return cli.MessageAndError(fmt.Sprintf("Unable to apply data source %s", ds.GetName()), err)
		}
		cmd.PrintErrf("Applied data source: %s\n", ds.GetName())
	}

	// 2. RuleTypes
	for _, rt := range ruleTypes {
		if err := withQuickstartContext(cmd.Context(), func(ctx context.Context) error {
			return api.UpsertRuleType(ctx, ruleClient, rt)
		}); err != nil {
			return cli.MessageAndError(fmt.Sprintf("Unable to apply rule type %s", rt.GetName()), err)
		}
		cmd.PrintErrf("Applied rule type: %s\n", rt.GetName())
	}

	// 3. Profiles
	for _, p := range profileResources {
		if err := withQuickstartContext(cmd.Context(), func(ctx context.Context) error {
			return api.UpsertProfile(ctx, profileClient, p)
		}); err != nil {
			return cli.MessageAndError(fmt.Sprintf("Unable to apply profile %s", p.GetName()), err)
		}
		cmd.PrintErrf("Applied profile: %s\n", p.GetName())
	}

	return nil
}

func init() {
	app.RootCmd.AddCommand(cmd)
	// Flags
	cmd.Flags().StringP("provider", "p", ghclient.Github, "Name of the provider, i.e. github")
	cmd.Flags().StringP("project", "j", "", "ID of the project")
	cmd.Flags().StringP("token", "t", "", "Personal Access Token (PAT) to use for enrollment")
	cmd.Flags().StringP("owner", "o", "", "Owner to filter on for provider resources")
	cmd.Flags().String(
		"policy-url",
		DefaultPolicyURL,
		"URL or path to fetch baseline policy from (a raw file must contain the profile and its rule types)",
	)

	// Bind flags
	if err := viper.BindPFlag("token", cmd.Flags().Lookup("token")); err != nil {
		cmd.PrintErrf("error: %s", err)
		os.Exit(1)
	}
	if err := viper.BindPFlag("owner", cmd.Flags().Lookup("owner")); err != nil {
		cmd.PrintErrf("error: %s", err)
		os.Exit(1)
	}
	if err := viper.BindPFlag("policy-url", cmd.Flags().Lookup("policy-url")); err != nil {
		cmd.PrintErrf("error: %s", err)
		os.Exit(1)
	}
}

func withQuickstartContext(parent context.Context, fn func(context.Context) error) error {
	ctx, cancel := getQuickstartContext(parent, viper.GetViper())
	defer cancel()
	return fn(ctx)
}

func getQuickstartContext(ctx context.Context, v *viper.Viper) (context.Context, context.CancelFunc) {
	return cli.GetAppContextWithTimeoutDuration(ctx, v, 30)
}

func loginPromptErrWrapper(
	cmnd *cobra.Command,
	conn *grpc.ClientConn,
	inErr error,
) error {
	// Check if the error is unauthenticated, if so, prompt the user to log in
	if rpcStatus, ok := status.FromError(inErr); ok {
		if rpcStatus.Code() == codes.Unauthenticated {
			// Prompt to log in
			yes := cli.PrintYesNoPrompt(cmnd,
				"It seems you are logged out. Would you like to log in now?",
				"Proceed?",
				"Quickstart operation cancelled.",
				true)
			if yes {
				// Run the login command
				err := auth.LoginCommand(cmnd, []string{})
				if err != nil {
					return err
				}
				// Logged in successfully, return nil, so we can continue forward
				return nil
			}
			// User chose not to log in, return the original error
			return inErr
		}
		if rpcStatus.Code() == codes.NotFound {
			// User is authenticated but not yet registered; auto-register so quickstart can proceed.
			userClient := minderv1.NewUserServiceClient(conn)
			quickstartCtx, cancel := getQuickstartContext(cmnd.Context(), viper.GetViper())
			defer cancel()
			if _, err := userClient.CreateUser(quickstartCtx, &minderv1.CreateUserRequest{}); err != nil {
				return cli.MessageAndError("Error registering user", err)
			}
			cmnd.PrintErrln(cli.SuccessBanner.Render("You have been successfully registered. Welcome!"))
			return nil
		}
	}
	// Not a grpc status error, return the original error
	return inErr
}
