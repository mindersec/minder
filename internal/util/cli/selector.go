// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// ValidateExclusiveSelectors checks effective flag values, including configuration
// and environment variables. Commands should also mark the flags mutually exclusive
// so Cobra keeps its usual error when both are supplied explicitly.
func ValidateExclusiveSelectors(cmd *cobra.Command, first, second string) error {
	if cmd.Flags().Changed(first) && cmd.Flags().Changed(second) {
		return nil
	}
	if viper.GetString(first) != "" && viper.GetString(second) != "" {
		return fmt.Errorf("cannot use --%s and --%s together (one may be set in the config file or environment)", first, second)
	}
	return nil
}
