// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"encoding/base64"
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

func TestPreviousWebhookSecretBase64FileKeepsExactBytes(t *testing.T) {
	t.Parallel()

	spaced := "   not a good secret ! \n"
	binary := "\x00\xff\xfe"
	path := writeSecretFile(t, b64(spaced)+"\r\n\n  "+b64("this is a bad idea")+"  \n \t\n"+b64(binary))
	wc := &serverconfig.WebhookSecrets{PreviousWebhookSecretBase64File: path}

	secrets, err := wc.GetPreviousWebhookSecrets()
	require.NoError(t, err)
	require.Equal(t, []string{spaced, "this is a bad idea", binary}, secrets)
}

func TestPreviousWebhookSecretBase64FileInvalidLine(t *testing.T) {
	t.Parallel()

	path := writeSecretFile(t, b64("good")+"\n\nnot base64!\n"+b64("also good")+"\n")
	wc := &serverconfig.WebhookSecrets{PreviousWebhookSecretBase64File: path}

	secrets, err := wc.GetPreviousWebhookSecrets()
	require.ErrorContains(t, err, "line 3")
	require.NotContains(t, err.Error(), "not base64!")
	require.Equal(t, []string{"good", "also good"}, secrets)
}

func TestPreviousWebhookSecretFilesCombineOldThenNew(t *testing.T) {
	t.Parallel()

	oldPath := writeSecretFile(t, "old-1 old-2\n")
	newPath := writeSecretFile(t, b64("this is a bad idea")+"\n")
	wc := &serverconfig.WebhookSecrets{
		PreviousWebhookSecretFile:       oldPath,
		PreviousWebhookSecretBase64File: newPath,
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
	base64Path := writeSecretFile(t, b64("this is a bad idea")+"\n")

	tests := []struct {
		name string
		wc   serverconfig.WebhookSecrets
		want []string
	}{
		{
			name: "only file missing",
			wc:   serverconfig.WebhookSecrets{PreviousWebhookSecretBase64File: missing},
		},
		{
			name: "whitespace file missing",
			wc: serverconfig.WebhookSecrets{
				PreviousWebhookSecretFile:       missing,
				PreviousWebhookSecretBase64File: base64Path,
			},
			want: []string{"this is a bad idea"},
		},
		{
			name: "base64 file missing",
			wc: serverconfig.WebhookSecrets{
				PreviousWebhookSecretFile:       writeSecretFile(t, "old-1 old-2\n"),
				PreviousWebhookSecretBase64File: missing,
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

func TestPreviousWebhookSecretBase64FileConfigKey(t *testing.T) {
	t.Parallel()

	path := writeSecretFile(t, b64("this is a bad idea")+"\n"+b64("plain")+"\n")

	v := viper.New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(bytes.NewBufferString(`---
webhook-config:
  previous_webhook_secret_base64_file: "`+path+`"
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

func b64(secret string) string {
	return base64.StdEncoding.EncodeToString([]byte(secret))
}
