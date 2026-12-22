// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package test provides the test command for mindev
package test

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/mindersec/minder/pkg/ruletest"
)

// CmdTest returns the test cobra command
func CmdTest() *cobra.Command {
	var outputFormat string
	var junitFile string

	cmd := &cobra.Command{
		Use:   "test [paths...]",
		Short: "Run Minder rule tests",
		Long: "Run Starlark-based tests for Minder rules. Each path may be a file or directory. " +
			"If no paths are provided, tests the current directory.",
		RunE: func(cmd *cobra.Command, args []string) (finalErr error) {
			if outputFormat != "text" && outputFormat != "junit" {
				return fmt.Errorf("unsupported output format %q: must be \"text\" or \"junit\"", outputFormat)
			}

			cmd.SilenceUsage = true

			if len(args) == 0 {
				args = []string{"."}
			}

			runner := ruletest.NewRunner()
			results, err := runner.RunPaths(args)
			if err != nil {
				cmd.PrintErrf("Error(s) running tests:\n%v\n", err)
				// Record this as the final error message if no tests failed.
				finalErr = errors.New("one or more test files failed to load")
			}

			switch outputFormat {
			case "text":
				formatFailuresHuman(cmd, results)
			case "junit":
				if err := writeJUnit(cmd.OutOrStdout(), results); err != nil {
					return err
				}
			default:
				return fmt.Errorf("unsupported output format %q: must be \"text\" or \"junit\"", outputFormat)
			}

			if junitFile != "" {
				if err := writeJUnitFile(junitFile, results); err != nil {
					return err
				}
			}

			for _, run := range results {
				for _, res := range run.Results {
					if len(res.Failures)+len(res.Errors) > 0 {
						return errors.New("one or more tests failed")
					}
				}
			}
			return finalErr
		},
	}

	cmd.Flags().StringVarP(&outputFormat, "output", "o", "text", "Output format (text, junit)")
	cmd.Flags().StringVar(&junitFile, "junit-file", "", "File to write JUnit report to (in addition to standard output)")
	cmd.Flags().Bool("coverage", false, "Show uncovered rules in the output")

	return cmd
}

func formatFailuresHuman(cmd *cobra.Command, results []ruletest.TestRun) {
	if len(results) == 0 {
		cmd.Printf("No tests found\n")
	}
	coverage, _ := cmd.Flags().GetBool("coverage")
	for _, run := range results {
		cmd.Printf("Test run in %s:\n", run.BaseDir)
		for _, res := range run.Results {
			if len(res.Failures) > 0 {
				cmd.Printf("FAIL: %s/%s\n", res.Filename, res.Name)
				for _, f := range res.Failures {
					cmd.Printf("  - %s\n", f)
				}
				if len(res.Output) > 0 {
					cmd.Printf("  output:\n")
					for _, line := range res.Output {
						cmd.Printf("    %s\n", line)
					}
				}
			} else if len(res.Errors) > 0 {
				cmd.Printf("ERROR: %s/%s\n", res.Filename, res.Name)
				for _, e := range res.Errors {
					cmd.Printf("  - %s\n", e)
				}
				if len(res.Output) > 0 {
					cmd.Printf("  output:\n")
					for _, line := range res.Output {
						cmd.Printf("    %s\n", line)
					}
				}
			} else {
				cmd.Printf("PASS: %s/%s\n", res.Filename, res.Name)
			}
		}
		if uncovered := run.UncoveredRules(); coverage && len(uncovered) > 0 {
			cmd.Printf("UNCOVERED RULES:\n")
			for _, rule := range uncovered {
				cmd.Printf("  - %s\n", rule)
			}
		}
	}
}

func writeJUnitFile(path string, results []ruletest.TestRun) error {
	//nolint:gosec // path is provided by the user via a flag
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("failed to create junit file: %w", err)
	}
	return writeAndCloseJUnit(f, results)
}

func writeAndCloseJUnit(dst io.WriteCloser, results []ruletest.TestRun) error {
	if err := writeJUnit(dst, results); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return fmt.Errorf("failed to close junit file: %w", err)
	}
	return nil
}

func writeJUnit(w io.Writer, results []ruletest.TestRun) error {
	suites := ruletest.AsJUnit(results)
	if _, err := fmt.Fprint(w, xml.Header); err != nil {
		return fmt.Errorf("failed to write XML header: %w", err)
	}
	encoder := xml.NewEncoder(w)
	encoder.Indent("", "  ")
	if err := encoder.Encode(suites); err != nil {
		return fmt.Errorf("failed to encode JUnit XML: %w", err)
	}
	return nil
}
