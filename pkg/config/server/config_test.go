// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/config"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

func TestReadValidConfig(t *testing.T) {
	t.Parallel()

	cfgstr := `---
http_server:
  host:	"myhost"
  port:	8666
grpc_server:
  host:	"myhost"
  port:	8667
metric_server:
  host:	"myhost"
  port:	8668
features:
  private_repositories_info_url: "https://example.org/access"
data_sources:
  rest:
    request_timeout: 12s
    max_response_bytes: 2MiB
`

	cfgbuf := bytes.NewBufferString(cfgstr)

	v := viper.New()

	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(cfgbuf), "Unexpected error")

	cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
	require.NoError(t, err, "Unexpected error")

	require.Equal(t, "https://example.org/access", cfg.Features.PrivateRepositoriesInfoURL)
	require.Equal(t, "myhost", cfg.HTTPServer.Host)
	require.Equal(t, 8666, cfg.HTTPServer.Port)
	require.Equal(t, "myhost", cfg.GRPCServer.Host)
	require.Equal(t, 8667, cfg.GRPCServer.Port)
	require.Equal(t, "myhost", cfg.MetricServer.Host)
	require.Equal(t, 8668, cfg.MetricServer.Port)
	require.Equal(t, 12*time.Second, cfg.DataSources.REST.RequestTimeout)
	require.Equal(t, "2MiB", cfg.DataSources.REST.MaxResponseBytes)
	maxResponseBytes, err := cfg.DataSources.REST.GetMaxResponseBytes()
	require.NoError(t, err)
	require.Equal(t, int64(2<<20), maxResponseBytes)
}

func TestReadConfigWithDefaults(t *testing.T) {
	t.Parallel()

	cfgstr := `---
http_server:
grpc_server:
metric_server:
`

	cfgbuf := bytes.NewBufferString(cfgstr)

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)

	require.NoError(t, serverconfig.RegisterServerFlags(v, flags), "Unexpected error")

	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(cfgbuf), "Unexpected error")

	cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
	require.NoError(t, err, "Unexpected error")

	require.Equal(t, "", cfg.HTTPServer.Host)
	require.Equal(t, 8080, cfg.HTTPServer.Port)
	require.Equal(t, "", cfg.GRPCServer.Host)
	require.Equal(t, 8090, cfg.GRPCServer.Port)
	require.Equal(t, "", cfg.MetricServer.Host)
	require.Equal(t, 9090, cfg.MetricServer.Port)
}

func TestReadConfigWithCommandLineArgOverrides(t *testing.T) {
	t.Parallel()

	cfgstr := `---
http_server:
  host:	"myhost"
  port:	8666
grpc_server:
  host:	"myhost"
  port:	8667
metric_server:
  host:	"myhost"
  port:	8668
`

	cfgbuf := bytes.NewBufferString(cfgstr)

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)

	require.NoError(t, serverconfig.RegisterServerFlags(v, flags), "Unexpected error")

	require.NoError(t, flags.Parse([]string{"--http-host=foo", "--http-port=1234", "--grpc-host=bar", "--grpc-port=5678", "--metric-host=var", "--metric-port=6679"}))

	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(cfgbuf), "Unexpected error")

	cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
	require.NoError(t, err, "Unexpected error")

	require.Equal(t, "foo", cfg.HTTPServer.Host)
	require.Equal(t, 1234, cfg.HTTPServer.Port)
	require.Equal(t, "bar", cfg.GRPCServer.Host)
	require.Equal(t, 5678, cfg.GRPCServer.Port)
	require.Equal(t, "var", cfg.MetricServer.Host)
	require.Equal(t, 6679, cfg.MetricServer.Port)
}

func TestMergeDBConfig(t *testing.T) {
	t.Parallel()

	cfgstr := `---
events:
  sql:
    connection:
      dbhost: "myhost"
      # dbport is not set
      dbuser: "myuser"
      # Don't set dbpass, etc.
`
	cfgbuf := bytes.NewBufferString(cfgstr)

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	// Without SetViperDefaults calling v.SetDefault on each field, the default
	// values don't merge correctly.
	serverconfig.SetViperDefaults(v)

	require.NoError(t, serverconfig.RegisterServerFlags(v, flags), "Unexpected error")
	require.NoError(t, config.RegisterDatabaseFlags(v, flags), "Unexpected error")

	// Make sure that `database.dbhost` doesn't affect events
	require.NoError(t, flags.Parse([]string{"--db-host=production-host"}))

	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(cfgbuf), "Unexpected error")

	cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
	require.NoError(t, err, "Unexpected error")

	require.Equal(t, "myhost", cfg.Events.SQLPubSub.Connection.Host)
	require.Equal(t, 5432, cfg.Events.SQLPubSub.Connection.Port)
	require.Equal(t, "myuser", cfg.Events.SQLPubSub.Connection.User)
	require.Equal(t, "postgres", cfg.Events.SQLPubSub.Connection.Password)
	// This is set as an override in SQLEventConfig
	require.Equal(t, "watermill", cfg.Events.SQLPubSub.Connection.Name)
	require.Equal(t, "disable", cfg.Events.SQLPubSub.Connection.SSLMode)
}

func TestReadDefaultConfig(t *testing.T) {
	t.Parallel()

	cfg := serverconfig.DefaultConfigForTest()
	require.Empty(t, cfg.Features.PrivateRepositoriesInfoURL)
	require.Equal(t, "debug", cfg.LoggingConfig.Level)
	require.Equal(t, "minder", cfg.Database.Name)
	require.Equal(t, "./.ssh/token_key_passphrase", cfg.Auth.TokenKey)
	require.Zero(t, cfg.DataSources.REST.RequestTimeout)
	require.Empty(t, cfg.DataSources.REST.MaxResponseBytes)
	maxResponseBytes, err := cfg.DataSources.REST.GetMaxResponseBytes()
	require.NoError(t, err)
	require.Zero(t, maxResponseBytes)
	require.Equal(t, 5*time.Minute, cfg.Events.ExecutionTimeout)
}

func TestRESTDataSourceConfigGetMaxResponseBytes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		value   string
		want    int64
		wantErr string
	}{
		{name: "empty uses code default"},
		{name: "IEC size", value: "1.5MiB", want: 1572864},
		{name: "SI size", value: "2MB", want: 2000000},
		{name: "invalid", value: "lots", wantErr: "parse max_response_bytes"},
		{name: "overflow", value: "9EiB", wantErr: "exceeds the supported limit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := serverconfig.RESTDataSourceConfig{MaxResponseBytes: tt.value}
			got, err := cfg.GetMaxResponseBytes()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

const (
	viperPath  = "test.path"
	cmdLineArg = "test-arg"
	help       = "test help"
)

func TestBindConfigFlagStringWithArg(t *testing.T) {
	t.Parallel()

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	defaultValue := "test"

	err := config.BindConfigFlag(
		v, flags, viperPath, cmdLineArg, defaultValue,
		help, flags.String)

	require.NoError(t, err, "Unexpected error")

	// Check that the flags are registered
	require.NoError(t, flags.Parse([]string{"--" + cmdLineArg + "=foo"}))
	require.Equal(t, "foo", v.GetString(viperPath))
}

func TestBindConfigFlagStringWithDefaultArg(t *testing.T) {
	t.Parallel()

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	defaultValue := "test"

	err := config.BindConfigFlag(
		v, flags, viperPath, cmdLineArg, defaultValue,
		help, flags.String)

	require.NoError(t, err, "Unexpected error")

	// Check that the flags are registered
	require.NoError(t, flags.Parse([]string{}))
	require.Equal(t, defaultValue, v.GetString(viperPath))
}

func TestBindConfigFlagIntWithArg(t *testing.T) {
	t.Parallel()

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	defaultValue := 123

	err := config.BindConfigFlag(
		v, flags, viperPath, cmdLineArg, defaultValue,
		help, flags.Int)

	require.NoError(t, err, "Unexpected error")

	// Check that the flags are registered
	require.NoError(t, flags.Parse([]string{"--" + cmdLineArg + "=456"}))
	require.Equal(t, 456, v.GetInt(viperPath))
}

func TestBindConfigFlagIntWithDefaultArg(t *testing.T) {
	t.Parallel()

	v := viper.New()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	defaultValue := 123

	err := config.BindConfigFlag(
		v, flags, viperPath, cmdLineArg, defaultValue,
		help, flags.Int)

	require.NoError(t, err, "Unexpected error")

	// Check that the flags are registered
	require.NoError(t, flags.Parse([]string{}))
	require.Equal(t, 123, v.GetInt(viperPath))
}

// A server config without a github-app section still gets a non-nil GitHubApp
// from the viper defaults, so HasGitHubApp must not rely on a nil check.
func TestHasGitHubApp(t *testing.T) {
	t.Parallel()

	load := func(t *testing.T, cfgstr string) *serverconfig.Config {
		t.Helper()
		v := viper.New()
		serverconfig.SetViperDefaults(v)
		v.SetConfigType("yaml")
		require.NoError(t, v.ReadConfig(bytes.NewBufferString(cfgstr)))
		cfg, err := config.ReadConfigFromViper[serverconfig.Config](v)
		require.NoError(t, err)
		return cfg
	}

	withoutApp := load(t, "---\nprovider: {}\n")
	require.NotNil(t, withoutApp.Provider.GitHubApp)
	require.False(t, withoutApp.Provider.HasGitHubApp())

	withApp := load(t, "---\nprovider:\n  github-app:\n    app_id: 12345\n")
	require.True(t, withApp.Provider.HasGitHubApp())

	require.False(t, (*serverconfig.ProviderConfig)(nil).HasGitHubApp())
	require.False(t, (&serverconfig.ProviderConfig{}).HasGitHubApp())
}
