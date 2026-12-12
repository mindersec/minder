// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/config"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

func TestPreviousWebhookSecretFileStillSplitsOnWhitespace(t *testing.T) {
	t.Parallel()

	path := writeSecretFile(t, "old-1\nold-2 old-3\n")
	wc := &serverconfig.WebhookSecrets{PreviousWebhookSecretFile: path}

	secrets, err := wc.GetPreviousWebhookSecrets()
	require.NoError(t, err)
	require.Equal(t, []string{"old-1", "old-2", "old-3"}, secrets)
}

func TestPreviousWebhookSecretLinesFileKeepsSpaces(t *testing.T) {
	t.Parallel()

	path := writeSecretFile(t, "this is a bad idea\n\n  kept  \r\n \n\t\nanother\r\n")
	wc := &serverconfig.WebhookSecrets{PreviousWebhookSecretLinesFile: path}

	secrets, err := wc.GetPreviousWebhookSecrets()
	require.NoError(t, err)
	require.Equal(t, []string{"this is a bad idea", "  kept  ", "another"}, secrets)
}

func TestPreviousWebhookSecretFilesCombineOldThenNew(t *testing.T) {
	t.Parallel()

	oldPath := writeSecretFile(t, "old-1 old-2\n")
	newPath := writeSecretFile(t, "this is a bad idea\n")
	wc := &serverconfig.WebhookSecrets{
		PreviousWebhookSecretFile:      oldPath,
		PreviousWebhookSecretLinesFile: newPath,
	}

	secrets, err := wc.GetPreviousWebhookSecrets()
	require.NoError(t, err)
	require.Equal(t, []string{"old-1", "old-2", "this is a bad idea"}, secrets)
}

func TestGetPreviousWebhookSecretsNoFileConfigured(t *testing.T) {
	t.Parallel()

	wc := &serverconfig.WebhookSecrets{}
	secrets, err := wc.GetPreviousWebhookSecrets()
	require.NoError(t, err)
	require.Empty(t, secrets)
}

func TestPreviousWebhookSecretsFileMissing(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	linesPath := writeSecretFile(t, "this is a bad idea\n")

	tests := []struct {
		name string
		wc   serverconfig.WebhookSecrets
		want []string
	}{
		{
			name: "only file missing",
			wc:   serverconfig.WebhookSecrets{PreviousWebhookSecretLinesFile: missing},
		},
		{
			name: "whitespace file missing",
			wc: serverconfig.WebhookSecrets{
				PreviousWebhookSecretFile:      missing,
				PreviousWebhookSecretLinesFile: linesPath,
			},
			want: []string{"this is a bad idea"},
		},
		{
			name: "lines file missing",
			wc: serverconfig.WebhookSecrets{
				PreviousWebhookSecretFile:      writeSecretFile(t, "old-1 old-2\n"),
				PreviousWebhookSecretLinesFile: missing,
			},
			want: []string{"old-1", "old-2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			secrets, err := tt.wc.GetPreviousWebhookSecrets()
			require.ErrorIs(t, err, os.ErrNotExist)
			require.Equal(t, tt.want, secrets)
		})
	}
}

func TestPreviousWebhookSecretLinesFileConfigKey(t *testing.T) {
	t.Parallel()

	path := writeSecretFile(t, "this is a bad idea\nplain\n")

	v := viper.New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(bytes.NewBufferString(`---
webhook-config:
  previous_webhook_secret_lines_file: "`+path+`"
`)))

	cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
	require.NoError(t, err)

	secrets, err := cfg.WebhookConfig.GetPreviousWebhookSecrets()
	require.NoError(t, err)
	require.Equal(t, []string{"this is a bad idea", "plain"}, secrets)
}

func writeSecretFile(t *testing.T, contents string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "secrets")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}
