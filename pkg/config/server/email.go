// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"os"
)

// EmailConfig is the configuration for the email sending service
type EmailConfig struct {
	// MinderURLBase is the base URL to use for minder invite URLs, e.g. https://cloud.stacklok.com
	MinderURLBase string `mapstructure:"minder_url_base"`
	// AWSSES is the AWS SES configuration.
	//
	// Deprecated: no longer supported; use SMTP. It is only read so that Validate
	// can report it.
	AWSSES AWSSES `mapstructure:"aws_ses"`
	// SendGrid is configuration for sending mail with Twilio's SendGrid.
	//
	// Deprecated: no longer supported; use SMTP. It is only read so that Validate
	// can report it.
	SendGrid SendGrid `mapstructure:"sendgrid"`
	// SMTP is the SMTP relay configuration
	SMTP SMTP `mapstructure:"smtp"`
}

// ErrUnsupportedEmailProvider is returned by Validate when an email provider
// that is no longer supported is configured and SMTP is not.
var ErrUnsupportedEmailProvider = errors.New("unsupported email provider")

// smtpMigrationHints says how to send through SMTP instead, for each email
// provider that is no longer supported.
var smtpMigrationHints = map[string]string{
	"email.aws_ses":  "host email-smtp.<region>.amazonaws.com, port 587, with SES SMTP credentials",
	"email.sendgrid": "host smtp.sendgrid.net, port 587, username apikey, password_file = your SendGrid API key file",
}

// Validate checks that invitation emails can still be sent. AWS SES and
// SendGrid were removed in favour of SMTP. Without this check, a configuration
// that still uses one of them would fall back to the noop sender, and
// invitations would be dropped without any error.
func (cfg *EmailConfig) Validate() error {
	if cfg.SMTP.Host != "" && cfg.SMTP.Sender != "" {
		return cfg.SMTP.checkPasswordFile()
	}

	var errs []error
	for _, key := range cfg.RemovedProvidersInUse() {
		errs = append(errs, fmt.Errorf("%w: %s is no longer supported; configure email.smtp (%s)",
			ErrUnsupportedEmailProvider, key, smtpMigrationHints[key]))
	}
	return errors.Join(errs...)
}

// RemovedProvidersInUse returns the configuration keys of email providers that
// are no longer supported but are still configured, so that they can be
// reported when SMTP is used instead. A provider counts as configured under the
// same conditions the server used to select it.
func (cfg *EmailConfig) RemovedProvidersInUse() []string {
	var keys []string
	if cfg.AWSSES.Region != "" && cfg.AWSSES.Sender != "" {
		keys = append(keys, "email.aws_ses")
	}
	if cfg.SendGrid.Sender != "" && cfg.SendGrid.ApiKeyFile != "" {
		keys = append(keys, "email.sendgrid")
	}
	return keys
}

// AWSSES is the AWS SES configuration.
//
// Deprecated: no longer supported; use SMTP.
type AWSSES struct {
	// Sender is the email address of the sender
	Sender string `mapstructure:"sender"`
	// Region is the AWS region to use for AWS SES
	Region string `mapstructure:"region"`
}

// SendGrid is the configuration for Twilio SendGrid.
//
// Deprecated: no longer supported; use SMTP.
type SendGrid struct {
	// Sender is the email address of the sender
	Sender string `mapstructure:"sender"`
	// ApiKeyFile is a file containing the Twilio API key
	ApiKeyFile string `mapstructure:"api_key_file"`
}

// SMTP is the configuration for SMTP relay
type SMTP struct {
	// Sender is the email address of the sender
	Sender string `mapstructure:"sender"`
	// Host is the SMTP server hostname
	Host string `mapstructure:"host"`
	// Port is the SMTP server port
	Port int `mapstructure:"port" default:"0"`
	// Username is the SMTP username
	Username string `mapstructure:"username"`
	// PasswordFile is a file containing the SMTP password
	PasswordFile string `mapstructure:"password_file"`
}

// Validate checks the SMTP configuration for validity
func (cfg *SMTP) Validate() error {
	if cfg.Sender == "" {
		return fmt.Errorf("sender email address cannot be empty")
	}
	if cfg.Host == "" {
		return fmt.Errorf("SMTP host cannot be empty")
	}
	// 0 port means to use default (587 or 465)
	// If username/password are empty, we assume no authentication is required

	return nil
}

// checkPasswordFile checks that the password file, if set, can be opened, so
// that a wrong path or permissions fail at startup rather than on the first
// invitation. It does not keep the password: that is read each time an email
// is sent, so it can be rotated without a restart.
func (cfg *SMTP) checkPasswordFile() error {
	if cfg.PasswordFile == "" {
		return nil
	}
	f, err := os.Open(cfg.PasswordFile)
	if err != nil {
		return fmt.Errorf("smtp password_file %q: %w", cfg.PasswordFile, err)
	}
	return f.Close()
}
