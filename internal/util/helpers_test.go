// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package util_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	_ "github.com/lib/pq"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// TestGetJsonFromProto tests the GetJsonFromProto function
func TestGetJsonFromProto(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		input         proto.Message
		expectedJson  string
		expectedError bool
	}{
		{
			name: "Valid proto message",
			input: &pb.Repository{
				Owner: "repoOwner",
				Name:  "repoName",
			},
			expectedJson: `{
  "owner": "repoOwner",
  "name": "repoName"
}`,
			expectedError: false,
		},
		{
			name:          "Nil proto message",
			input:         nil,
			expectedJson:  `{}`,
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			jsonStr, err := util.GetJsonFromProto(tt.input)

			if (err != nil) != tt.expectedError {
				t.Errorf("GetJsonFromProto() error = %v, expectedError %v", err, tt.expectedError)
				return
			}

			// Normalize JSON strings by removing all whitespaces and new lines
			normalizedResult := strings.Join(strings.Fields(jsonStr), "")
			normalizedExpected := strings.Join(strings.Fields(tt.expectedJson), "")

			if normalizedResult != normalizedExpected {
				t.Errorf("GetJsonFromProto() = %v, expected %v", normalizedResult, normalizedExpected)
			}
		})
	}
}

// TestGetYamlFromProto tests the GetYamlFromProto function
func TestGetYamlFromProto(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		input         proto.Message
		expectedYaml  string
		expectedError bool
	}{
		{
			name: "Valid proto message",
			input: &pb.Repository{
				Owner: "repoOwner",
				Name:  "repoName",
			},
			expectedYaml: `name: repoName
owner: repoOwner
`,
			expectedError: false,
		},
		{
			name:  "Nil proto message",
			input: nil,
			expectedYaml: `{}
`,
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			yamlResult, err := util.GetYamlFromProto(tt.input)
			if (err != nil) != tt.expectedError {
				t.Errorf("GetYamlFromProto() error = %v, expectedError %v", err, tt.expectedError)
				return
			}
			// Normalize JSON strings by removing all whitespaces and new lines
			normalizedResult := strings.Join(strings.Fields(yamlResult), "")
			normalizedExpected := strings.Join(strings.Fields(tt.expectedYaml), "")

			if normalizedResult != normalizedExpected {
				t.Errorf("GetYamlFromProto() = %v, expected %v", normalizedResult, normalizedExpected)
			}
		})
	}
}

func TestGetYamlFromProtoFieldOrdering(t *testing.T) {
	t.Parallel()

	provider := "github"
	alertOff := "off"
	remediateOff := "off"

	tests := []struct {
		name  string
		input proto.Message
		want  string
	}{
		{
			name: "Profile orders version, type, name, context before settings and rules",
			input: &pb.Profile{
				Version:     "v1",
				Type:        "profile",
				Name:        "sec-profile",
				DisplayName: "Security Profile",
				Context:     &pb.Context{Provider: &provider},
				Alert:       &alertOff,
				Remediate:   &remediateOff,
				Repository: []*pb.Profile_Rule{
					{Type: "secret_scanning", Name: "Secret scanning"},
				},
			},
			want: `version: v1
type: profile
name: sec-profile
context:
  provider: github
displayName: Security Profile
alert: "off"
remediate: "off"
repository:
  - type: secret_scanning
    name: Secret scanning
`,
		},
		{
			name: "RuleType orders header fields and def pipeline stages",
			input: &pb.RuleType{
				Version:             "v1",
				Type:                "rule-type",
				Name:                "secret_scanning",
				DisplayName:         "Secret scanning",
				ShortFailureMessage: "Secret scanning disabled",
				Description:         "Verifies secret scanning.",
				Guidance:            "Enable secret scanning.",
				Def: &pb.RuleType_Definition{
					InEntity: "repository",
					Ingest:   &pb.RuleType_Definition_Ingest{Type: "rest"},
					Eval:     &pb.RuleType_Definition_Eval{Type: "rego"},
					Remediate: &pb.RuleType_Definition_Remediate{
						Type: "rest",
					},
					Alert: &pb.RuleType_Definition_Alert{
						Type: "security_advisory",
					},
				},
			},
			want: `version: v1
type: rule-type
name: secret_scanning
displayName: Secret scanning
shortFailureMessage: Secret scanning disabled
description: Verifies secret scanning.
guidance: Enable secret scanning.
def:
  inEntity: repository
  ingest:
    type: rest
  eval:
    type: rego
  remediate:
    type: rest
  alert:
    type: security_advisory
`,
		},
		{
			name: "ListDataSourcesResponse orders each nested DataSource",
			input: &pb.ListDataSourcesResponse{
				DataSources: []*pb.DataSource{
					{
						Version: "v1",
						Type:    "data-source",
						Name:    "ghapi",
						Context: &pb.ContextV2{ProjectId: "proj-1"},
						Driver: &pb.DataSource_Rest{
							Rest: &pb.RestDataSource{
								Def: map[string]*pb.RestDataSource_Def{
									"repo": {
										Endpoint: "https://api.github.com/repos/{owner}/{repo}",
										Parse:    "json",
									},
								},
							},
						},
					},
				},
			},
			want: `dataSources:
  - version: v1
    type: data-source
    name: ghapi
    context:
      projectId: proj-1
    rest:
      def:
        repo:
          endpoint: https://api.github.com/repos/{owner}/{repo}
          parse: json
`,
		},
		{
			name:  "Typed nil Profile returns empty object",
			input: (*pb.Profile)(nil),
			want:  "{}\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := util.GetYamlFromProto(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestOpenFileArgContext tests the OpenFileArgContext function.
func TestOpenFileArgContext(t *testing.T) {
	t.Parallel()

	testDir := t.TempDir()
	tempFilePath := filepath.Join(testDir, "testfile.txt")
	err := os.WriteFile(tempFilePath, []byte("test content"), 0600)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	testCases := []struct {
		name         string
		filePath     string
		dashOpen     io.Reader
		expectedDesc string
		expectError  bool
	}{
		{
			name:         "Dash as file path",
			filePath:     "-",
			dashOpen:     strings.NewReader("dash input"),
			expectedDesc: "dash input",
			expectError:  false,
		},
		{
			name:         "Valid file path",
			filePath:     tempFilePath,
			dashOpen:     nil,
			expectedDesc: "test content",
			expectError:  false,
		},
		{
			name:         "Invalid file path",
			filePath:     "nonexistent.txt",
			dashOpen:     nil,
			expectedDesc: "",
			expectError:  true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			desc, closer, err := util.OpenFileArgContext(context.Background(), tc.filePath, tc.dashOpen)
			if closer != nil {
				defer closer()
			}

			if tc.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)

				buf := new(strings.Builder)
				_, err := io.Copy(buf, desc)
				assert.NoError(t, err)
				assert.Equal(t, tc.expectedDesc, buf.String())
			}
		})
	}
}

func TestExpandFileArgsHTTPURL(t *testing.T) {
	t.Parallel()
	const input = "https://example.com/policy.yaml?raw=1"

	got, err := util.ExpandFileArgs(nil, input)
	require.NoError(t, err)
	assert.Equal(t, []util.ExpandedFile{{Path: input, Expanded: false}}, got)
	assert.Equal(t, ".yaml", util.FileArgExt(input))
}

func TestIsHTTPURLValidatesHTTPURLs(t *testing.T) {
	t.Parallel()

	assert.True(t, util.IsHTTPURL("https://example.com/policy.yaml"))
	assert.True(t, util.IsHTTPURL("HTTPS://example.com/policy.yaml"))
	assert.False(t, util.IsHTTPURL("http:policy.yaml"))
	assert.False(t, util.IsHTTPURL("https:/policy.yaml"))
}

// TestExpandFileArgs tests the ExpandFileArgs function.
func TestExpandFileArgs(t *testing.T) {
	t.Parallel()
	testDir := t.TempDir()
	assert.NoError(t, os.MkdirAll(fmt.Sprintf("%s/testdir", testDir), 0750))

	files := map[string]string{
		"testfile.txt":      "test file",
		"testdir/file1.txt": "file 1",
		"testdir/file2.txt": "file 2",
		"-":                 "dash file",
	}
	for filePath, contents := range files {
		assert.NoError(t, os.WriteFile(fmt.Sprintf("%s/%s", testDir, filePath), []byte(contents), 0600))
	}
	cwd, err := os.Getwd()
	require.NoError(t, err)
	relTestDir, err := filepath.Rel(cwd, testDir)
	require.NoError(t, err)

	tests := []struct {
		name     string
		files    []string
		expected []util.ExpandedFile
		wantErr  bool
	}{
		{
			name:     "Single file",
			files:    []string{"testfile.txt"},
			expected: []util.ExpandedFile{{Path: "testfile.txt", Expanded: false}},
			wantErr:  false,
		},

		{
			name:     "Single directory",
			files:    []string{"testdir"},
			expected: []util.ExpandedFile{{Path: "testdir/file1.txt", Expanded: true}, {Path: "testdir/file2.txt", Expanded: true}},
			wantErr:  false,
		},
		{
			name:     "File and directory",
			files:    []string{"testfile.txt", "testdir"},
			expected: []util.ExpandedFile{{Path: "testfile.txt", Expanded: false}, {Path: "testdir/file1.txt", Expanded: true}, {Path: "testdir/file2.txt", Expanded: true}},
			wantErr:  false,
		},
		{
			name:     "File with '-'",
			files:    []string{"-"},
			expected: []util.ExpandedFile{{Path: "-", Expanded: false}},
			wantErr:  false,
		},
		{
			name:  "Parent-relative", // This test does not actually use the testDir
			files: []string{relTestDir + "/testdir", "../engine/executor.go"},
			expected: []util.ExpandedFile{
				{Path: fmt.Sprintf("%s/testdir/file1.txt", relTestDir), Expanded: true},
				{Path: fmt.Sprintf("%s/testdir/file2.txt", relTestDir), Expanded: true},
				{Path: "../engine/executor.go", Expanded: false},
			},
		},
		{
			name:     "Non-existent file",
			files:    []string{"nonexistent.txt"},
			expected: nil,
			wantErr:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for i, file := range tt.files {
				if file[0] != '.' {
					tt.files[i] = fmt.Sprintf("%s/%s", testDir, file)
				}
			}
			for i, file := range tt.expected {
				if file.Path[0] != '.' {
					tt.expected[i].Path = fmt.Sprintf("%s/%s", testDir, file.Path)
				}
			}
			got, err := util.ExpandFileArgs(nil, tt.files...)
			if (err != nil) != tt.wantErr {
				t.Errorf("ExpandFileArgs() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(got, tt.expected) {
				t.Errorf("ExpandFileArgs() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestGetConfigValue(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name         string
		key          string
		flagName     string
		defaultValue interface{}
		flagValue    interface{}
		flagSet      bool
		expected     interface{}
	}{
		{
			name:         "string flag set",
			key:          "testString",
			flagName:     "test-string",
			defaultValue: "default",
			flagValue:    "newValue",
			flagSet:      true,
			expected:     "newValue",
		},
		{
			name:         "int flag set",
			key:          "testInt",
			flagName:     "test-int",
			defaultValue: 1,
			flagValue:    42,
			flagSet:      true,
			expected:     42,
		},
		{
			name:         "flag not set",
			key:          "testFlagNotSet",
			flagName:     "test-notset",
			defaultValue: "default",
			flagValue:    "",
			flagSet:      false,
			expected:     "default",
		},
	}

	for _, tc := range testCases {

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			v := viper.New()

			v.SetDefault(tc.key, tc.defaultValue)

			cmd := &cobra.Command{}
			switch tc.defaultValue.(type) {
			case string:
				cmd.Flags().String(tc.flagName, tc.defaultValue.(string), "")
			case int:
				cmd.Flags().Int(tc.flagName, tc.defaultValue.(int), "")
			}
			// bind the flag to viper
			err := v.BindPFlag(tc.key, cmd.Flags().Lookup(tc.flagName))
			if err != nil {
				t.Fatalf("Error binding flag %s: %v", tc.flagName, err)
			}
			if tc.flagSet {
				switch tc.flagValue.(type) {
				case string:
					err := cmd.Flags().Set(tc.flagName, tc.flagValue.(string))
					if err != nil {
						t.Fatalf("Error setting flag %s: %v", tc.flagName, err)
					}
				case int:
					err := cmd.Flags().Set(tc.flagName, strconv.Itoa(tc.flagValue.(int)))
					if err != nil {
						t.Fatalf("Error setting flag %s: %v", tc.flagName, err)
					}
				}
			}

			result := v.Get(tc.key)
			assert.Equal(t, tc.expected, result)
		})
	}
}
