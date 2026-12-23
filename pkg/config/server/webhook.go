// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WebhookConfig is the configuration for our webhook capabilities
type WebhookConfig struct {
	// WebhookSecrets is the configuration for the webhook secrets.
	// This is embedded in the WebhookConfig so that the secrets can be
	// used in the WebhookConfig, as the GitHub provider needs for now.
	WebhookSecrets `mapstructure:",squash"`
	// ExternalWebhookURL is the URL that we will send our webhook to
	ExternalWebhookURL string `mapstructure:"external_webhook_url"`
	// ExternalPingURL is the URL that we will send our ping to
	ExternalPingURL string `mapstructure:"external_ping_url"`
}

// WebhookSecrets is the configuration for the webhook secrets. this is useful
// to import in whatever provider configuration that needs to use some webhook
// secrets.
type WebhookSecrets struct {
	// WebhookSecret is the secret that we will use to sign our webhook
	WebhookSecret string `mapstructure:"webhook_secret"`
	// WebhookSecretFile is the location of the file containing the webhook secret
	WebhookSecretFile string `mapstructure:"webhook_secret_file"`
	// PreviousWebhookSecretFile is a reference to a file that contains previous webhook secrets. This is used
	// in case we are rotating secrets and the external service is still using the old secret. These will not
	// be used when creating new webhooks.
	PreviousWebhookSecretFile string `mapstructure:"previous_webhook_secret_file"`
	// PreviousWebhookSecretBase64File is like PreviousWebhookSecretFile, but with one base64-encoded
	// secret per line, so secrets may contain any bytes.
	PreviousWebhookSecretBase64File string `mapstructure:"previous_webhook_secret_base64_file"`
}

// GetPreviousWebhookSecrets retrieves the previous webhook secrets from the configured files.
// Secrets from files that could be read are returned even if another file fails.
func (wc *WebhookSecrets) GetPreviousWebhookSecrets() ([]string, error) {
	var secrets []string
	var errs []error
	if wc.PreviousWebhookSecretFile != "" {
		parsed, err := readPreviousWebhookSecretFile(wc.PreviousWebhookSecretFile, splitOnWhitespace)
		if err != nil {
			errs = append(errs, err)
		}
		secrets = append(secrets, parsed...)
	}
	if wc.PreviousWebhookSecretBase64File != "" {
		parsed, err := readPreviousWebhookSecretFile(wc.PreviousWebhookSecretBase64File, decodeBase64Lines)
		if err != nil {
			errs = append(errs, err)
		}
		secrets = append(secrets, parsed...)
	}
	return secrets, errors.Join(errs...)
}

func readPreviousWebhookSecretFile(path string, parse func(string) ([]string, error)) ([]string, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("failed to read previous webhook secrets from file: %w", err)
	}
	return parse(string(data))
}

func splitOnWhitespace(data string) ([]string, error) {
	return strings.Fields(data), nil
}

// decodeBase64Lines decodes one standard base64 secret per line, skipping blank lines.
// Errors name the line number but never its content, so secrets are not logged.
func decodeBase64Lines(data string) ([]string, error) {
	var secrets []string
	var errs []error
	for i, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		secret, err := base64.StdEncoding.DecodeString(line)
		if err != nil {
			errs = append(errs, fmt.Errorf("previous webhook secret on line %d is not valid base64", i+1))
			continue
		}
		secrets = append(secrets, string(secret))
	}
	return secrets, errors.Join(errs...)
}

// GetWebhookSecret returns the GitHub App's webhook secret
func (wc *WebhookSecrets) GetWebhookSecret() (string, error) {
	return fileOrArg(wc.WebhookSecretFile, wc.WebhookSecret, "webhook secret")
}
