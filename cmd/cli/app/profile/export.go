// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/fileconvert"
)

var exportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export profile and associated resources",
	Long:  `The profile export subcommand lets you retrieve the definition of a profile and its associated resources.`,
	Args:  cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %s", err)
		}
		return nil
	},
	RunE: exportCommand,
}

func exportCommand(cmd *cobra.Command, _ []string) error {
	project := viper.GetString("project")
	id := viper.GetString("id")
	name := viper.GetString("name")

	if id == "" && name == "" {
		return cli.MessageAndError("Error getting profile", fmt.Errorf("id or name required"))
	}

	// No longer print usage on returned error, since we've parsed our inputs
	// See https://github.com/spf13/cobra/issues/340#issuecomment-374617413
	cmd.SilenceUsage = true

	var buffer bytes.Buffer
	output := yaml.NewEncoder(&buffer)
	if err := encodeProfileExport(cmd, output, project, id, name); err != nil {
		return err
	}
	if err := output.Close(); err != nil {
		return cli.MessageAndError("Error finishing YAML export", err)
	}

	outputPath, err := cmd.Flags().GetString("output")
	if err != nil {
		return fmt.Errorf("error getting output file: %w", err)
	}
	if outputPath != "" && outputPath != "-" {
		return writeExportFile(outputPath, &buffer)
	}
	if _, err := io.Copy(cmd.OutOrStdout(), &buffer); err != nil {
		return cli.MessageAndError("Error writing output", err)
	}
	return nil
}

func encodeProfileExport(cmd *cobra.Command, output *yaml.Encoder, project, id, name string) error {
	profileClient, closeProf, err := cli.GetCLIClient(cmd, minderv1.NewProfileServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to profile service", err)
	}
	defer closeProf()

	prof, err := getProfileByNameOrId(cmd.Context(), profileClient, project, id, name)
	if err != nil {
		return cli.MessageAndError("Error getting profile", err)
	}
	if err := fileconvert.WriteResource(output, prof); err != nil {
		return cli.MessageAndError("Error encoding profile", err)
	}

	// Fetch associated Rule Types
	rulesClient, closeRules, err := cli.GetCLIClient(cmd, minderv1.NewRuleTypeServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to rule service", err)
	}
	defer closeRules()

	datasources, err := exportRuleTypes(cmd.Context(), rulesClient, output, project, prof)
	if err != nil {
		return cli.MessageAndError("Error exporting rule types", err)
	}

	datasourceClient, closeDS, err := cli.GetCLIClient(cmd, minderv1.NewDataSourceServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to datasource service", err)
	}
	defer closeDS()

	if err := exportDataSources(cmd.Context(), datasourceClient, output, project, datasources); err != nil {
		return cli.MessageAndError("Error exporting data sources", err)
	}

	return nil
}

func exportRuleTypes(
	ctx context.Context,
	client minderv1.RuleTypeServiceClient,
	output *yaml.Encoder,
	project string,
	prof *minderv1.Profile,
) ([]string, error) {

	rules := prof.GetAllRules()

	ruletypes := make([]string, 0, len(rules))
	for _, res := range rules {
		ruletypes = append(ruletypes, res.GetType())
	}
	slices.Sort(ruletypes)
	ruletypes = slices.Compact(ruletypes)

	// Collect the referenced datasources from the rule types as we process them.
	var datasources []string
	for _, rtName := range ruletypes {
		resp, err := client.GetRuleTypeByName(ctx, &minderv1.GetRuleTypeByNameRequest{
			Context: &minderv1.Context{Project: &project},
			Name:    rtName,
		})
		if err != nil {
			return nil, fmt.Errorf("error getting rule type %q: %w", rtName, err)
		}

		rt := resp.GetRuleType()
		for _, ds := range rt.GetDef().GetEval().GetDataSources() {
			datasources = append(datasources, ds.GetName())
		}
		if err := fileconvert.WriteResource(output, rt); err != nil {
			return nil, fmt.Errorf("error encoding rule type %q: %w", rt.GetName(), err)
		}
	}

	return datasources, nil
}

func exportDataSources(
	ctx context.Context,
	client minderv1.DataSourceServiceClient,
	output *yaml.Encoder,
	project string,
	datasources []string,
) error {
	// Remove duplicates from the datasource list
	slices.Sort(datasources)
	datasources = slices.Compact(datasources)

	for _, dsName := range datasources {
		resp, err := client.GetDataSourceByName(ctx, &minderv1.GetDataSourceByNameRequest{
			Context: &minderv1.ContextV2{ProjectId: project},
			Name:    dsName,
		})
		if err != nil {
			return fmt.Errorf("error getting datasource %q: %w", dsName, err)
		}
		if err := fileconvert.WriteResource(output, resp.GetDataSource()); err != nil {
			return fmt.Errorf("error encoding datasource %q: %w", dsName, err)
		}
	}

	return nil
}

func writeExportFile(path string, contents io.Reader) error {
	file, err := os.Create(filepath.Clean(path))
	if err != nil {
		return cli.MessageAndError("Error opening output", err)
	}
	return writeAndCloseExport(file, contents)
}

func writeAndCloseExport(dst io.WriteCloser, contents io.Reader) error {
	if _, err := io.Copy(dst, contents); err != nil {
		_ = dst.Close()
		return cli.MessageAndError("Error writing output", err)
	}
	if err := dst.Close(); err != nil {
		return cli.MessageAndError("Error writing output", err)
	}
	return nil
}

func getProfileByNameOrId(
	ctx context.Context, client minderv1.ProfileServiceClient, project string, id string, name string,
) (*minderv1.Profile, error) {
	if id != "" {
		p, err := client.GetProfileById(ctx, &minderv1.GetProfileByIdRequest{
			Context: &minderv1.Context{Project: &project},
			Id:      id,
		})
		if err != nil {
			return nil, err
		}
		return p.GetProfile(), nil
	}
	p, err := client.GetProfileByName(ctx, &minderv1.GetProfileByNameRequest{
		Context: &minderv1.Context{Project: &project},
		Name:    name,
	})
	if err != nil {
		return nil, err
	}
	return p.GetProfile(), nil
}

func init() {
	ProfileCmd.AddCommand(exportCmd)
	// Flags
	exportCmd.Flags().StringP("id", "i", "", "ID for the profile to query")
	exportCmd.Flags().StringP("name", "n", "", "Name for the profile to query")
	exportCmd.Flags().StringP("output", "o", "-", "Output file (or stdout)")
	exportCmd.MarkFlagsMutuallyExclusive("id", "name")
}
