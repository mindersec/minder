// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package role

import (
	"context"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Viper and command state are shared
func TestRoleCommandsRejectConflictingConfiguredEmail(t *testing.T) {
	t.Setenv("MINDER_EMAIL", "other@example.com")
	setup := func(_ *testing.T, ctrl *gomock.Controller) context.Context {
		return cli.WithRPCClient[minderv1.PermissionsServiceClient](
			context.Background(), mockv1.NewMockPermissionsServiceClient(ctrl))
	}
	cli.RunCmdTests(t, []cli.CmdTestCase{
		{
			Name:          "grant to subject with configured email",
			Args:          []string{"project", "role", "grant", "--sub", "user-id", "--role", "viewer"},
			MockSetup:     setup,
			ExpectedError: "one may be set in the config file or environment",
		},
		{
			Name:          "update subject with configured email",
			Args:          []string{"project", "role", "update", "--sub", "user-id", "--role", "viewer"},
			MockSetup:     setup,
			ExpectedError: "one may be set in the config file or environment",
		},
		{
			Name:          "deny subject with configured email",
			Args:          []string{"project", "role", "deny", "--sub", "user-id", "--role", "viewer"},
			MockSetup:     setup,
			ExpectedError: "one may be set in the config file or environment",
		},
	}, RoleCmd)
}

//nolint:paralleltest // Viper and command state are shared
func TestRoleGrantRejectsConflictingConfiguredSubject(t *testing.T) {
	t.Setenv("MINDER_SUB", "other-user")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "grant to email with configured subject",
		Args: []string{"project", "role", "grant", "--email", "person@example.com", "--role", "viewer"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.PermissionsServiceClient](
				context.Background(), mockv1.NewMockPermissionsServiceClient(ctrl))
		},
		ExpectedError: "one may be set in the config file or environment",
	}}, RoleCmd)
}
