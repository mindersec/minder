// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"os"
	"path/filepath"
	"testing"

	"buf.build/go/protoyaml"
	uritemplate "github.com/std-uritemplate/std-uritemplate/go/v2"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestGenerateOpName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		method   string
		path     string
		expected string
	}{
		{"GET", "/users", "get_users"},
		{"POST", "/users/{id}", "post_users_id_"},
		{"DELETE", "/users/{id}/roles", "delete_users_id_roles"},
	}

	for _, tt := range tests {
		t.Run(tt.method+"_"+tt.path, func(t *testing.T) {
			t.Parallel()
			got := generateOpName(tt.method, tt.path)
			require.Equal(t, tt.expected, got)
		})
	}
}

func TestValidParseFormat(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		parseFormat string
		wantErr     bool
	}{
		{"valid json", "json", false},
		{"valid empty", "", false},
		{"invalid xml", "xml", true},
		{"invalid text", "text", true},
		{"invalid random", "banana", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := validParseFormat(tt.parseFormat)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

//nolint:paralleltest // RunCmdTests swaps global Viper state
func TestGenerateCommand(t *testing.T) {
	writeDoc := func(doc string) string {
		path := filepath.Join(t.TempDir(), "openapi.json")
		require.NoError(t, os.WriteFile(path, []byte(doc), 0600))
		return path
	}

	cli.RunCmdTests(t, []cli.CmdTestCase{
		{
			Name:           "parameters, body and name",
			Args:           []string{filepath.Join("testdata", "generate", "petstore.json")},
			GoldenFileName: filepath.Join("generate", "petstore.yaml"),
			ExpectedStderr: `DELETE /pets/{id}: skipping header parameter "X-Request-Id"`,
		},
		{
			Name:              "base path with trailing slash",
			Args:              []string{filepath.Join("testdata", "generate", "single-endpoint.json")},
			GoldenFileName:    filepath.Join("generate", "single-endpoint.yaml"),
			ExpectEmptyStderr: true,
		},
		{
			Name:           "no base path",
			Args:           []string{filepath.Join("testdata", "generate", "no-base-path.json")},
			GoldenFileName: filepath.Join("generate", "no-base-path.yaml"),
			ExpectedStderr: `skipping query parameter "sort-by", not a valid URI template variable
POST /users: skipping formData parameter "note"`,
		},
		{
			Name: "colliding operation names",
			Args: []string{writeDoc(`{"swagger": "2.0", "info": {"title": "api", "version": "1"},
				"paths": {
					"/user-profile": {"get": {"responses": {"200": {"description": "ok"}}}},
					"/user/profile": {"get": {"responses": {"200": {"description": "ok"}}}}}}`)},
			ExpectedError: `"GET /user-profile" and "GET /user/profile" both map to the name "get_user_profile"`,
		},
		{
			Name: "title with no usable characters",
			Args: []string{writeDoc(`{"swagger": "2.0", "info": {"title": "!!!", "version": "1"},
				"paths": {"/a": {"get": {"responses": {"200": {"description": "ok"}}}}}}`)},
			ExpectedError: `cannot derive a data source name from title "!!!"`,
		},
	}, CmdGenerate())
}

// The golden files are the command output, so check Minder accepts them and
// that the endpoints expand the way the REST data source handler does it.
func TestGeneratedDataSourcesAreValid(t *testing.T) {
	t.Parallel()

	goldens, err := filepath.Glob(filepath.Join("testdata", "generate", "*.golden"))
	require.NoError(t, err)
	require.Len(t, goldens, 3)

	for _, golden := range goldens {
		// #nosec G304 -- test fixture path
		out, err := os.ReadFile(golden)
		require.NoError(t, err)

		ds := &minderv1.DataSource{}
		require.NoError(t, protoyaml.Unmarshal(out, ds))
		require.NoError(t, ds.Validate(), golden)
	}
}

func TestGeneratedEndpointExpands(t *testing.T) {
	t.Parallel()

	out, err := os.ReadFile(filepath.Join("testdata", "generate", "petstore.yaml.golden"))
	require.NoError(t, err)
	ds := &minderv1.DataSource{}
	require.NoError(t, protoyaml.Unmarshal(out, ds))

	for name, want := range map[string]string{
		"get_pets_id_": "/v1/pets/42",
		"get_pets":     "/v1/pets?limit=5",
	} {
		got, err := uritemplate.Expand(ds.GetRest().GetDef()[name].GetEndpoint(),
			uritemplate.Substitutions{"id": "42", "limit": "5"})
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}
