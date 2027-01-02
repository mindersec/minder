// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"buf.build/go/protovalidate"
	"github.com/spf13/cobra"

	"github.com/mindersec/minder/internal/api"
	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/selectors"
	"github.com/mindersec/minder/pkg/fileconvert"
	"github.com/mindersec/minder/pkg/profiles"
)

// CmdLint is the command for linting a profile definition.
func CmdLint() *cobra.Command {
	lintCmd := &cobra.Command{
		Use:          "lint",
		Short:        "lint a profile definition",
		Long:         `The 'profile lint' subcommand allows you to lint a profile definition.`,
		Args:         cobra.NoArgs,
		RunE:         lintCmdRun,
		SilenceUsage: true,
	}

	lintCmd.Flags().StringP("profile", "p", "", "file or directory to read profile definitions from")

	if err := lintCmd.MarkFlagRequired("profile"); err != nil {
		fmt.Fprintf(os.Stderr, "Error marking flag as required: %s\n", err)
		os.Exit(1)
	}

	return lintCmd
}

func lintCmdRun(cmd *cobra.Command, _ []string) error {
	ppath := cmd.Flag("profile").Value.String()

	files, err := util.ExpandFileArgs(nil, ppath)
	if err != nil {
		return fmt.Errorf("error expanding file args: %w", err)
	}

	protoValidator, err := api.NewValidator()
	if err != nil {
		return fmt.Errorf("error creating validator: %w", err)
	}
	profValidator := profiles.NewValidator(selectors.NewEnv())

	// Rule-type cross-checks (-r) are not implemented yet; keep output explicit about what ran.
	fmt.Fprintln(cmd.OutOrStdout(), "Skipping rule type checks (no rule types provided)")

	var lintErrors []error
	for _, f := range files {
		if lintErr := lintProfileFile(cmd, f, protoValidator, profValidator); lintErr != nil {
			lintErrors = append(lintErrors, lintErr)
		}
	}

	if len(lintErrors) > 0 {
		for _, lintErr := range lintErrors {
			cmd.PrintErrf("%s\n", lintErr)
		}
		return fmt.Errorf("failed linting profile")
	}

	return nil
}

func lintProfileFile(
	cmd *cobra.Command,
	f util.ExpandedFile,
	protoValidator protovalidate.Validator,
	profValidator *profiles.Validator,
) error {
	if shouldSkipFile(f.Path) {
		if f.Expanded {
			cmd.PrintErrf("Skipping file %s: not a yaml or json file\n", f.Path)
			return nil
		}
		return fmt.Errorf("error reading profile from file %s: unsupported file type", f.Path)
	}

	decoder, closer := fileconvert.DecoderForFile(nil, f.Path)
	if decoder == nil {
		return fmt.Errorf("error reading profile from file %s: error opening file", f.Path)
	}
	defer func() {
		if closeErr := closer.Close(); closeErr != nil {
			cmd.PrintErrf("error closing file %s: %s\n", f.Path, closeErr)
		}
	}()

	for docIdx := 0; ; docIdx++ {
		prof, err := fileconvert.ReadResourceTyped[*minderv1.Profile](decoder)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if docIdx == 0 {
					return fmt.Errorf("error reading profile from file %s: %w", f.Path, err)
				}
				return nil
			}
			if f.Expanded && isNotProfile(err) {
				if docIdx == 0 {
					cmd.PrintErrf("Skipping file %s: not a profile\n", f.Path)
				}
				continue
			}
			return fmt.Errorf("error reading profile from file %s: %w", f.Path, err)
		}

		if err := validateLintedProfile(f.Path, prof, protoValidator, profValidator); err != nil {
			return err
		}
	}
}

func validateLintedProfile(
	fpath string,
	prof *minderv1.Profile,
	protoValidator protovalidate.Validator,
	profValidator *profiles.Validator,
) error {
	if err := protoValidator.Validate(prof); err != nil {
		return fmt.Errorf("error validating profile from file %s: %w", fpath, err)
	}

	if err := profiles.ValidateRuleNames(prof); err != nil {
		return fmt.Errorf("error validating profile rule names from file %s: %w", fpath, err)
	}

	if err := profValidator.ValidateSelection(prof.GetSelection()); err != nil {
		return fmt.Errorf("error validating profile selectors from file %s: %w", fpath, err)
	}

	return nil
}

func shouldSkipFile(f string) bool {
	ext := strings.ToLower(filepath.Ext(f))
	switch ext {
	case ".yaml", ".yml", ".json":
		return false
	default:
		return true
	}
}

func isNotProfile(err error) bool {
	return errors.Is(err, fileconvert.ErrResourceTypeNotFound) ||
		errors.Is(err, fileconvert.ErrUnknownResourceType) ||
		errors.Is(err, fileconvert.ErrUnexpectedResourceType) ||
		minderv1.YouMayHaveTheWrongResource(err)
}
