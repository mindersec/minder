// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state
func TestRunCmdTests_StdoutAndStderrSeparation(t *testing.T) {

	rootCmd := &cobra.Command{Use: "root"}
	subCmd := &cobra.Command{
		Use:          "testcmd",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && args[0] == "error" {
				cmd.PrintErrln("standard error output")
				return errors.New("command failed")
			}
			cmd.Println("standard out output")
			cmd.PrintErrln("warning message on stderr")
			return nil
		},
	}
	rootCmd.AddCommand(subCmd)

	tests := []CmdTestCase{
		{
			Name:           "stdout and stderr captured independently",
			Args:           []string{"testcmd"},
			ExpectedStderr: "warning message on stderr",
		},
		{
			Name:              "command returns error and stderr with empty stdout",
			Args:              []string{"testcmd", "error"},
			ExpectedStderr:    "standard error output",
			ExpectedError:     "command failed",
			ExpectEmptyStdout: true,
		},
	}

	RunCmdTests(t, tests, rootCmd)
}

//nolint:paralleltest // RunCmdTests resets global Viper and Cobra state.
func TestRunCmdTestsPostCheck(t *testing.T) {
	var commandRan bool
	checks := 0
	root := &cobra.Command{Use: "root", SilenceUsage: true, RunE: func(_ *cobra.Command, args []string) error {
		commandRan = true
		if len(args) > 0 {
			return errors.New("expected failure")
		}
		return nil
	}}
	check := func(t *testing.T) {
		t.Helper()
		require.True(t, commandRan)
		commandRan = false
		checks++
	}
	RunCmdTests(t, []CmdTestCase{
		{
			Name:      "success",
			PostCheck: check,
		},
		{
			Name:          "expected failure",
			Args:          []string{"failure"},
			ExpectedError: "expected failure",
			PostCheck:     check,
		},
	}, root)
	require.Equal(t, 2, checks)
}
