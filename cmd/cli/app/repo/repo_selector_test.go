// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"context"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Viper and command state are shared
func TestRepositoryCommandsRejectConflictingConfiguredID(t *testing.T) {
	t.Setenv("MINDER_ID", "12345678-1234-1234-1234-123456789012")
	setupRepoClient := func(_ *testing.T, ctrl *gomock.Controller) context.Context {
		return cli.WithRPCClient[minderv1.RepositoryServiceClient](
			context.Background(), mockv1.NewMockRepositoryServiceClient(ctrl))
	}
	cli.RunCmdTests(t, []cli.CmdTestCase{
		{
			Name:          "delete by name with configured ID",
			Args:          []string{"repo", "delete", "--name", "owner/repo"},
			MockSetup:     setupRepoClient,
			ExpectedError: "one may be set in the config file or environment",
		},
		{
			Name:          "get by name with configured ID",
			Args:          []string{"repo", "get", "--name", "owner/repo"},
			MockSetup:     setupRepoClient,
			ExpectedError: "one may be set in the config file or environment",
		},
		{
			Name: "reconcile by name with configured ID",
			Args: []string{"repo", "reconcile", "--name", "owner/repo"},
			MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
				return cli.WithRPCClient[minderv1.ProjectsServiceClient](
					context.Background(), mockv1.NewMockProjectsServiceClient(ctrl))
			},
			ExpectedError: "one may be set in the config file or environment",
		},
	}, RepoCmd)
}

//nolint:paralleltest // Viper and command state are shared
func TestRepositoryDeleteRejectsConflictingConfiguredName(t *testing.T) {
	t.Setenv("MINDER_NAME", "owner/other")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "delete by ID with configured name",
		Args: []string{"repo", "delete", "--id", "12345678-1234-1234-1234-123456789012"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.RepositoryServiceClient](
				context.Background(), mockv1.NewMockRepositoryServiceClient(ctrl))
		},
		ExpectedError: "one may be set in the config file or environment",
	}}, RepoCmd)
}
