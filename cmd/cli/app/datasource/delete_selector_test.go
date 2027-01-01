// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"context"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Viper and command state are shared
func TestDeleteDataSourceRejectsConfiguredIDWithName(t *testing.T) {
	t.Setenv("MINDER_ID", "12345678-1234-1234-1234-123456789012")
	cli.RunCmdTests(t, []cli.CmdTestCase{{
		Name: "reject configured ID with explicit name",
		Args: []string{"datasource", "delete", "--name", "example"},
		MockSetup: func(_ *testing.T, ctrl *gomock.Controller) context.Context {
			return cli.WithRPCClient[minderv1.DataSourceServiceClient](
				context.Background(), mockv1.NewMockDataSourceServiceClient(ctrl))
		},
		ExpectedError: "one may be set in the config file or environment",
	}}, DataSourceCmd)
}
