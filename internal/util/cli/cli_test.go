// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mindersec/minder/internal/util/cli"
)

// TestGetConfigDirPath tests the GetConfigDirPath function
//
//nolint:paralleltest
func TestGetConfigDirPath(t *testing.T) {
	configHome := t.TempDir()
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}

	tests := []struct {
		name           string
		envVar         string
		expectedPath   string
		expectingError bool
	}{
		{
			name:           "XDG_CONFIG_HOME set",
			envVar:         configHome,
			expectedPath:   filepath.Join(configHome, "minder"),
			expectingError: false,
		},
		{
			name:           "XDG_CONFIG_HOME is not set",
			envVar:         "",
			expectedPath:   filepath.Join(home, ".config", "minder"),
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
