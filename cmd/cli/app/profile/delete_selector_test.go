// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"context"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Viper and command state are shared
func TestDeleteProfileRejectsConfiguredNameWithID(t *testing.T) {
	t.Setenv("MINDER_NAME", "other-profile")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "reject configured name with explicit ID",
		Args: []string{"profile", "delete", "--id", "12345678-1234-1234-1234-123456789012"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.ProfileServiceClient](
				context.Background(), mockv1.NewMockProfileServiceClient(ctrl))
		},
		ExpectedError: "one may be set in the config file or environment",
	}}, ProfileCmd)
}
