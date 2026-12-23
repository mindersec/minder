// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package set_project provides the version command for the minder CLI
package set_project

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/config"
	clientconfig "github.com/mindersec/minder/pkg/config/client"
)

// SetProjectCmd is the cd command
var SetProjectCmd = &cobra.Command{
	Use:     "set-project",
	Aliases: []string{"sp", "cd"},
	Short:   "Move the current context to another project",
	Long: `The minder set-project command moves the current context to another project.
Passing a UUID will move the context to the project with that UUID. This is akin to
using an absolute path in a filesystem.`,
	Args: cobra.ExactArgs(1),
	RunE: spCommand,
}

// spCommand is the command for changing the current project
func spCommand(cmd *cobra.Command, args []string) error {
	project := args[0]

	projectID, err := uuid.Parse(project)
	if err != nil {
		projectID, err = resolveProjectByName(cmd, project)
		if err != nil {
			return err
		}
	}

	configFile := viper.GetViper().ConfigFileUsed()
	if configFile == "" {
		cfgDir, err := cli.GetConfigDirPath()
		if err != nil {
			cfgDir = "."
		}
		configFile = filepath.Join(cfgDir, "config.yaml")
		if err := os.MkdirAll(cfgDir, 0700); err != nil {
			return cli.MessageAndError("Error creating config directory", err)
		}
	}

	viper.SetConfigFile(configFile)
	if err := viper.ReadInConfig(); err != nil {
		return cli.MessageAndError("Error reading config file", err)
	}

	_, err = config.ReadConfigFromViper[clientconfig.Config](viper.GetViper())
	if err != nil {
		return fmt.Errorf("unable to read config: %w", err)
	}

	return writeProjectConfig(configFile, projectID.String())
}

func writeProjectConfig(configFile, projectID string) error {
	path := filepath.Clean(configFile)
	contents, err := os.ReadFile(path)
	if err != nil {
		return cli.MessageAndError("Error reading config file", err)
	}

	var document yaml.Node
	if err := yaml.Unmarshal(contents, &document); err != nil {
		return cli.MessageAndError("Error decoding config file", err)
	}
	if document.Kind == 0 {
		document = yaml.Node{
			Kind:        yaml.DocumentNode,
			HeadComment: strings.TrimSpace(string(contents)),
			Content:     []*yaml.Node{{Kind: yaml.MappingNode}},
		}
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config file must contain a YAML mapping")
	}

	configRoot := document.Content[0]
	found := false
	for i := 0; i < len(configRoot.Content); i += 2 {
		if strings.EqualFold(configRoot.Content[i].Value, "project") {
			configRoot.Content[i+1].Kind = yaml.ScalarNode
			configRoot.Content[i+1].Tag = "!!str"
			configRoot.Content[i+1].Value = projectID
			found = true
			break
		}
	}
	if !found {
		configRoot.Content = append(configRoot.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "project"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: projectID})
	}

	var output bytes.Buffer
	enc := yaml.NewEncoder(&output)
	enc.SetIndent(2)
	if err := enc.Encode(&document); err != nil {
		return cli.MessageAndError("Error encoding config to file", err)
	}
	if err := enc.Close(); err != nil {
		return cli.MessageAndError("Error encoding config to file", err)
	}
	if err := os.WriteFile(path, output.Bytes(), 0o600); err != nil {
		return cli.MessageAndError("Error writing config file", err)
	}
	return nil
}

// resolveProjectByName is the CLI entry point, creates a real gRPC client
// and delegates to resolveProjectByNameFromClient
func resolveProjectByName(cmd *cobra.Command, name string) (uuid.UUID, error) {
	client, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewProjectsServiceClient)
	if err != nil {
		return uuid.UUID{}, cli.MessageAndError("Error creating client", err)
	}
	defer cleanup()

	return resolveProjectByNameFromClient(cmd.Context(), client, name)
}

// resolveProjectByNameFromClient contains the pure resolution logic.
// It is split out from resolveProjectByName so it can be tested with a mock client.
func resolveProjectByNameFromClient(ctx context.Context, client minderv1.ProjectsServiceClient, name string) (uuid.UUID, error) {
	resp, err := client.ListProjects(ctx, &minderv1.ListProjectsRequest{})
	if err != nil {
		return uuid.UUID{}, cli.MessageAndError("Error listing projects", err)
	}

	var matches []*minderv1.Project
	for _, p := range resp.Projects {
		if p.Name == name || p.DisplayName == name {
			matches = append(matches, p)
		}
	}

	if len(matches) == 0 {
		return uuid.UUID{}, fmt.Errorf("no project found with name %q", name)
	}
	id, err := uuid.Parse(matches[0].ProjectId)
	if err != nil {
		return uuid.UUID{}, cli.MessageAndError("Error parsing project ID from server", err)
	}

	return id, nil
}

func init() {
	app.RootCmd.AddCommand(SetProjectCmd)
}
