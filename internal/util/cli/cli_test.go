// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mindersec/minder/internal/util/cli"
)

// TestIsYAMLFileAndNotATest tests the IsYAMLFileAndNotATest function
//
//nolint:paralleltest
func TestIsYAMLFileAndNotATest(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected bool
	}{
		{name: "local yaml file", path: "profile.yaml", expected: true},
		{name: "local yml file", path: "profile.yml", expected: true},
		{name: "uppercase extension", path: "PROFILE.YAML", expected: true},
		{name: "local json file", path: "profile.json", expected: false},
		{name: "no extension", path: "profile", expected: false},
		{name: "http yaml url", path: "http://127.0.0.1:8080/profile.yaml", expected: true},
		{name: "https yml url", path: "https://example.com/profile.yml", expected: true},
		{name: "https yaml url with query", path: "https://example.com/profile.yaml?ref=main", expected: true},
		{name: "http yml url with token query", path: "http://127.0.0.1:8080/profile.yml?token=abc", expected: true},
		{name: "https uppercase url with query", path: "https://example.com/PROFILE.YAML?ref=main", expected: true},
		{name: "https json url with query", path: "https://example.com/profile.json?ref=main", expected: false},
		{name: "https url without extension", path: "https://example.com/profile?ref=main", expected: false},
	}

	for _, tt := range tests {
		//nolint:paralleltest
		t.Run(tt.name, func(t *testing.T) {
			if got := cli.IsYAMLFileAndNotATest(tt.path); got != tt.expected {
				t.Errorf("IsYAMLFileAndNotATest(%q) = %v, expected %v", tt.path, got, tt.expected)
			}
		})
	}
}

// TestGetConfigDirPath tests the GetConfigDirPath function
//
//nolint:paralleltest
func TestGetConfigDirPath(t *testing.T) {
	tests := []struct {
		name           string
		envVar         string
		expectedPath   string
		expectingError bool
	}{
		{
			name:           "XDG_CONFIG_HOME set",
			envVar:         "/custom/config",
			expectedPath:   "/custom/config/minder",
			expectingError: false,
		},
		{
			name:           "XDG_CONFIG_HOME is not set",
			envVar:         "",
			expectedPath:   filepath.Join(os.Getenv("HOME"), ".config", "minder"),
			expectingError: false,
		},
	}

	for _, tt := range tests {
		//nolint:paralleltest
		t.Run(tt.name, func(t *testing.T) {
			setEnvVar(t, XdgConfigHomeEnvVar, tt.envVar)
			path, err := cli.GetConfigDirPath()
			if (err != nil) != tt.expectingError {
				t.Errorf("expected error: %v, got: %v", tt.expectingError, err)
			}
			if path != tt.expectedPath {
				t.Errorf("expected path: %s, got: %s", tt.expectedPath, path)
			}
		})
	}
}
