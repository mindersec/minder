// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/config"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

const (
	sesHint = "email.aws_ses is no longer supported; configure email.smtp " +
		"(host email-smtp.<region>.amazonaws.com, port 587, with SES SMTP credentials)"
	sendGridHint = "email.sendgrid is no longer supported; configure email.smtp " +
		"(host smtp.sendgrid.net, port 587, username apikey, password_file = your SendGrid API key file)"
)

func readEmailConfig(t *testing.T, cfgYAML string) serverconfig.EmailConfig {
	t.Helper()

	v := viper.New()
	serverconfig.SetViperDefaults(v)
	v.AutomaticEnv()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(bytes.NewBufferString(cfgYAML)))

	cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
	require.NoError(t, err)
	return cfg.Email
}

func TestEmailConfigValidate(t *testing.T) {
	t.Parallel()

	const (
		sesBlock = `
  aws_ses:
    sender: noreply@example.com
    region: us-east-1`
		sendGridBlock = `
  sendgrid:
    sender: noreply@example.com
    api_key_file: /secrets/sendgrid-api-key`
		smtpBlock = `
  smtp:
    sender: noreply@example.com
    host: smtp.example.com`
	)

	tests := []struct {
		name             string
		emailYAML        string
		wantErrIs        error
		wantErrContains  []string
		wantRemovedInUse []string
	}{
		{
			name:      "no email provider is valid and uses the noop sender",
			emailYAML: "",
		},
		{
			name:      "SMTP only is valid",
			emailYAML: smtpBlock,
		},
		{
			name:             "AWS SES without SMTP fails with the SES migration settings",
			emailYAML:        sesBlock,
			wantErrIs:        serverconfig.ErrUnsupportedEmailProvider,
			wantErrContains:  []string{sesHint},
			wantRemovedInUse: []string{"email.aws_ses"},
		},
		{
			name:             "SendGrid without SMTP fails with the SendGrid migration settings",
			emailYAML:        sendGridBlock,
			wantErrIs:        serverconfig.ErrUnsupportedEmailProvider,
			wantErrContains:  []string{sendGridHint},
			wantRemovedInUse: []string{"email.sendgrid"},
		},
		{
			name:             "AWS SES and SendGrid without SMTP report both",
			emailYAML:        sesBlock + sendGridBlock,
			wantErrIs:        serverconfig.ErrUnsupportedEmailProvider,
			wantErrContains:  []string{sesHint, sendGridHint},
			wantRemovedInUse: []string{"email.aws_ses", "email.sendgrid"},
		},
		{
			name:             "AWS SES with SMTP is valid and reported as unused",
			emailYAML:        sesBlock + smtpBlock,
			wantRemovedInUse: []string{"email.aws_ses"},
		},
		{
			name:             "SendGrid with SMTP is valid and reported as unused",
			emailYAML:        sendGridBlock + smtpBlock,
			wantRemovedInUse: []string{"email.sendgrid"},
		},
		{
			name:             "AWS SES and SendGrid with SMTP are both reported as unused",
			emailYAML:        sesBlock + sendGridBlock + smtpBlock,
			wantRemovedInUse: []string{"email.aws_ses", "email.sendgrid"},
		},
		{
			name: "AWS SES without a region was never used and is not reported",
			emailYAML: `
  aws_ses:
    sender: noreply@example.com`,
		},
		{
			name: "SMTP without a sender does not replace AWS SES",
			emailYAML: sesBlock + `
  smtp:
    host: smtp.example.com`,
			wantErrIs:        serverconfig.ErrUnsupportedEmailProvider,
			wantErrContains:  []string{sesHint},
			wantRemovedInUse: []string{"email.aws_ses"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := readEmailConfig(t, "email:\n  minder_url_base: https://minder.example.com"+tt.emailYAML+"\n")

			err := cfg.Validate()
			if tt.wantErrIs == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tt.wantErrIs)
				for _, want := range tt.wantErrContains {
					require.ErrorContains(t, err, want)
				}
			}
			require.Equal(t, tt.wantRemovedInUse, cfg.RemovedProvidersInUse())
		})
	}
}

// Not parallel: t.Setenv changes the process environment.
func TestEmailConfigValidateDetectsRemovedProviderFromEnv(t *testing.T) {
	t.Setenv("MINDER_EMAIL_AWS_SES_SENDER", "noreply@example.com")
	t.Setenv("MINDER_EMAIL_AWS_SES_REGION", "us-east-1")

	cfg := readEmailConfig(t, "email:\n  minder_url_base: https://minder.example.com\n")

	err := cfg.Validate()
	require.ErrorIs(t, err, serverconfig.ErrUnsupportedEmailProvider)
	require.ErrorContains(t, err, sesHint)
}

func TestEmailConfigValidateChecksSMTPPasswordFile(t *testing.T) {
	t.Parallel()

	writePasswordFile := func(perm os.FileMode) func(t *testing.T) string {
		return func(t *testing.T) string {
			t.Helper()
			path := filepath.Join(t.TempDir(), "smtp-password")
			require.NoError(t, os.WriteFile(path, []byte("secret"), perm))
			return path
		}
	}

	tests := []struct {
		name         string
		passwordFile func(t *testing.T) string
		needsNonRoot bool
		wantErrIs    error
	}{
		{
			name:         "unset password_file is valid",
			passwordFile: func(*testing.T) string { return "" },
		},
		{
			name:         "existing password_file is valid",
			passwordFile: writePasswordFile(0o600),
		},
		{
			name: "missing password_file fails",
			passwordFile: func(t *testing.T) string {
				t.Helper()
				return filepath.Join(t.TempDir(), "missing")
			},
			wantErrIs: fs.ErrNotExist,
		},
		{
			name:         "unreadable password_file fails",
			passwordFile: writePasswordFile(0o000),
			needsNonRoot: true,
			wantErrIs:    fs.ErrPermission,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.needsNonRoot && (os.Geteuid() == 0 || runtime.GOOS == "windows") {
				t.Skip("file permissions do not stop root or Windows from reading the file")
			}

			path := tt.passwordFile(t)
			cfg := serverconfig.EmailConfig{SMTP: serverconfig.SMTP{
				Sender:       "noreply@example.com",
				Host:         "smtp.example.com",
				Username:     "minder",
				PasswordFile: path,
			}}

			err := cfg.Validate()
			if tt.wantErrIs == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tt.wantErrIs)
			require.ErrorContains(t, err, fmt.Sprintf("smtp password_file %q", path))
		})
	}
}
