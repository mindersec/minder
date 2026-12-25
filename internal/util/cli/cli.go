// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package cli contains utility for the cli
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/erikgeiser/promptkit/confirmation"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/util"
)

// ErrWrappedCLIError is an error that wraps another error and provides a message used from within the CLI
type ErrWrappedCLIError struct {
	Message string
	Err     error
}

func (e *ErrWrappedCLIError) Error() string {
	return e.Err.Error()
}

// PrintYesNoPrompt prints a yes/no prompt to the user and returns false if the user did not respond with yes or y
func PrintYesNoPrompt(cmd *cobra.Command, promptMsg, confirmMsg, fallbackMsg string, defaultYes bool) bool {
	// Print the warning banner with the prompt message to stderr
	cmd.PrintErrln(WarningBanner.Render(promptMsg))

	// Determine the default confirmation value
	defConf := confirmation.No
	if defaultYes {
		defConf = confirmation.Yes
	}

	// Prompt the user for confirmation
	input := confirmation.New(confirmMsg, defConf)
	ok, err := input.RunPrompt()
	if err != nil {
		cmd.PrintErrln(WarningBanner.Render(fmt.Sprintf("Error reading input: %v", err)))
		ok = false
	}

	// If the user did not confirm, print the fallback message
	if !ok {
		cmd.PrintErrln(Header.Render(fallbackMsg))
	}
	return ok
}

// GetAppContext is a helper for getting the cmd app context
func GetAppContext(ctx context.Context, v *viper.Viper) (context.Context, context.CancelFunc) {
	return GetAppContextWithTimeoutDuration(ctx, v, 20)
}

// GetAppContextWithTimeoutDuration is a helper for getting the cmd app context with a custom timeout
func GetAppContextWithTimeoutDuration(ctx context.Context, v *viper.Viper, tout int) (context.Context, context.CancelFunc) {
	v.SetDefault("cli.context_timeout", tout)
	timeout := v.GetInt("cli.context_timeout")

	//nolint:gosec // See https://github.com/securego/gosec/pull/1585, should be fixed in next gosec
	return context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
}

// GRPCClientWrapRunE is a wrapper for cobra commands that sets up the grpc client and context
func GRPCClientWrapRunE(
	runEFunc func(ctx context.Context, cmd *cobra.Command, args []string, c *grpc.ClientConn) error,
) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %s", err)
		}

		c, err := GrpcForCommand(cmd, viper.GetViper())
		if err != nil {
			return err
		}

		ctx, cancel := GetAppContext(cmd.Context(), viper.GetViper())
		defer cancel()
		defer c.Close()

		return runEFunc(ctx, cmd, args, c)
	}
}

// MessageAndError prints a message and returns an error.
func MessageAndError(msg string, err error) error {
	return &ErrWrappedCLIError{Message: msg, Err: err}
}

// ExitNicelyOnError print a message and exit with the right code
func ExitNicelyOnError(err error, userMsg string) {
	var message string
	var details string
	exitCode := 1 // Default to 1
	if err != nil {
		if userMsg != "" {
			// This handles the case where we want to print an explicit message before processing the error
			fmt.Fprintf(os.Stderr, "Message: %s\n", userMsg)
		}
		// Check if the error is wrapped
		var wrappedErr *ErrWrappedCLIError
		if errors.As(err, &wrappedErr) {
			// Print the wrapped message
			message = wrappedErr.Message
			// Continue processing the wrapped error
			err = wrappedErr.Err
		}
		// Check if the error is a grpc status
		if rpcStatus, ok := status.FromError(err); ok {
			nice := util.FromRpcError(rpcStatus)
			// If the error is unauthenticated, we want to print a helpful message and exit, no need to print details
			if rpcStatus.Code() == codes.Unauthenticated {
				message = "It seems you are logged out. Please run \"minder auth login\" first."
			} else {
				details = nice.Details
			}
			exitCode = int(nice.Code)
		} else {
			details = err.Error()
		}
		// Print the message, if any
		if message != "" {
			fmt.Fprintf(os.Stderr, "Message: %s\n", message)
		}
		// Print the details, if any
		if details != "" && details != message {
			fmt.Fprintf(os.Stderr, "Details: %s\n", details)
		}
		// Exit with the right code
		os.Exit(exitCode)
	}
}

// GetRepositoryName returns the repository name in the format owner/name
func GetRepositoryName(owner, name string) string {
	if owner == "" {
		return name
	}
	return fmt.Sprintf("%s/%s", owner, name)
}

var validRepoSlugRe = regexp.MustCompile(`(?i)^[-a-z0-9_\.]+\/[-a-z0-9_\.]+$`)

// ValidateRepositoryName checks if a repository name is valid
func ValidateRepositoryName(repository string) error {
	if !validRepoSlugRe.MatchString(repository) {
		return fmt.Errorf("invalid repository name: %s", repository)
	}
	return nil
}

// GetConfigDirPath returns the path to the config directory
func GetConfigDirPath() (string, error) {
	// Get the XDG_CONFIG_HOME environment variable
	xdgConfigHome := os.Getenv("XDG_CONFIG_HOME")

	// If XDG_CONFIG_HOME is not set or empty, use $HOME/.config as the base directory
	if xdgConfigHome == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("error getting home directory: %v", err)
		}
		xdgConfigHome = filepath.Join(homeDir, ".config")
	}

	filePath := filepath.Join(xdgConfigHome, "minder")
	return filePath, nil
}

// IsYAMLFileAndNotATest checks if a file is a YAML file and not a test file.
// HTTP(S) URLs are handled by extracting the extension from the URL path,
// so query parameters such as "?ref=main" do not affect the result.
func IsYAMLFileAndNotATest(path string) bool {
	ext := strings.ToLower(util.FileArgExt(path))
	return ext == ".yaml" || ext == ".yml"
}
