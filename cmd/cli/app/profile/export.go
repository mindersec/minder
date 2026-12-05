// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"context"
	"errors"
	"fmt"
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

// getCommand is the profile "get" subcommand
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

	output, err := getOutput(cmd)
	if err != nil {
		return cli.MessageAndError("Error opening output", err)
	}
	defer output.Abort()
	encoder := output.Encoder()

	profileClient, closeProf, err := cli.GetCLIClient(cmd, minderv1.NewProfileServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to profile service", err)
	}
	defer closeProf()

	prof, err := getProfileByNameOrId(cmd.Context(), profileClient, project, id, name)
	if err != nil {
		return cli.MessageAndError("Error getting profile", err)
	}
	if err := fileconvert.WriteResource(encoder, prof); err != nil {
		return cli.MessageAndError("Error encoding profile", err)
	}

	// Fetch associated Rule Types
	rulesClient, closeRules, err := cli.GetCLIClient(cmd, minderv1.NewRuleTypeServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to rule service", err)
	}
	defer closeRules()

	datasources, err := exportRuleTypes(cmd.Context(), rulesClient, encoder, project, prof)
	if err != nil {
		return cli.MessageAndError("Error exporting rule types", err)
	}

	datasourceClient, closeDS, err := cli.GetCLIClient(cmd, minderv1.NewDataSourceServiceClient)
	if err != nil {
		return cli.MessageAndError("Error connecting to datasource service", err)
	}
	defer closeDS()

	if err := exportDataSources(cmd.Context(), datasourceClient, encoder, project, datasources); err != nil {
		return cli.MessageAndError("Error exporting data sources", err)
	}

	if err := output.Commit(); err != nil {
		return cli.MessageAndError("Error writing output", err)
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

// outputTarget writes the exported resources to stdout or to a file.
//
// When writing to a regular file, the resources are first written to a
// temporary file in the same directory and only moved into place by Commit.
// That way a failed export leaves any existing output file untouched.
type outputTarget struct {
	encoder *yaml.Encoder
	file    *os.File
	dest    string
	tmp     string
	done    bool
}

// Encoder returns the encoder that resources should be written to.
func (o *outputTarget) Encoder() *yaml.Encoder {
	return o.encoder
}

// Commit finalizes the output and, for file destinations, replaces the
// destination with the completed export.
func (o *outputTarget) Commit() error {
	if o.done {
		return nil
	}
	o.done = true

	encErr := o.encoder.Close()
	if o.file == nil {
		return encErr
	}
	fileErr := o.file.Close()
	if encErr != nil || fileErr != nil {
		o.cleanup()
		return errors.Join(encErr, fileErr)
	}
	if o.tmp == "" {
		return nil
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(o.dest); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.Chmod(o.tmp, mode); err != nil {
		o.cleanup()
		return fmt.Errorf("setting output permissions: %w", err)
	}
	if err := os.Rename(o.tmp, o.dest); err != nil {
		o.cleanup()
		return fmt.Errorf("replacing %s: %w", o.dest, err)
	}
	return nil
}

// Abort discards the temporary file, leaving any existing destination
// untouched. It is safe to call after Commit.
func (o *outputTarget) Abort() {
	if o.done {
		return
	}
	o.done = true
	_ = o.encoder.Close()
	if o.file != nil {
		_ = o.file.Close()
	}
	o.cleanup()
}

func (o *outputTarget) cleanup() {
	if o.tmp != "" {
		_ = os.Remove(o.tmp)
	}
}

func getOutput(cmd *cobra.Command) (*outputTarget, error) {
	outputFlag := viper.GetString("output")
	if outputFlag == "" || outputFlag == "-" {
		return &outputTarget{encoder: yaml.NewEncoder(cmd.OutOrStdout())}, nil
	}

	dest := filepath.Clean(outputFlag)

	// Non-regular destinations such as devices and pipes cannot be replaced
	// atomically, so write to them directly.
	if info, err := os.Lstat(dest); err == nil && !info.Mode().IsRegular() {
		file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, cli.MessageAndError("Error opening file", err)
		}
		return &outputTarget{encoder: yaml.NewEncoder(file), file: file}, nil
	}

	file, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".tmp-*")
	if err != nil {
		return nil, cli.MessageAndError("Error opening file", err)
	}
	return &outputTarget{
		encoder: yaml.NewEncoder(file),
		file:    file,
		dest:    dest,
		tmp:     file.Name(),
	}, nil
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
