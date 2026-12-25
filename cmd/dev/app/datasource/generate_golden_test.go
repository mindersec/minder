// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"bytes"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"buf.build/go/protoyaml"
	"github.com/go-openapi/loads"
	uritemplate "github.com/std-uritemplate/std-uritemplate/go/v2"
	"github.com/stretchr/testify/require"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var update = flag.Bool("update", false, "update golden files")

// TestGenerateGolden runs the generator on every testdata/generate/*.json
// document and compares the output with the matching .yaml.golden file.
// Run `go test ./cmd/dev/app/datasource/ -run TestGenerateGolden -update`
// to rewrite the golden files after an intended change.
func TestGenerateGolden(t *testing.T) {
	t.Parallel()

	inputs, err := filepath.Glob(filepath.Join("testdata", "generate", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, inputs)

	for _, input := range inputs {
		name := strings.TrimSuffix(filepath.Base(input), ".json")
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := generateFromFile(t, input)

			// The generated definition must be one Minder accepts.
			ds := &minderv1.DataSource{}
			require.NoError(t, protoyaml.Unmarshal([]byte(out), ds))
			require.NoError(t, ds.Validate())

			goldenPath := strings.TrimSuffix(input, ".json") + ".yaml.golden"
			if *update {
				require.NoError(t, os.WriteFile(goldenPath, []byte(out), 0600))
			}
			// #nosec G304 -- test fixture path
			expected, err := os.ReadFile(goldenPath)
			require.NoError(t, err, "missing golden file; run the test with -update")
			require.Equal(t, strings.ReplaceAll(string(expected), "\r\n", "\n"), out)
		})
	}
}

func TestGenerateErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		doc     string
		wantErr string
	}{
		{
			name: "colliding operation names",
			doc: `{"swagger": "2.0", "info": {"title": "api", "version": "1"}, "basePath": "/",
				"paths": {
					"/user-profile": {"get": {"responses": {"200": {"description": "ok"}}}},
					"/user/profile": {"get": {"responses": {"200": {"description": "ok"}}}}}}`,
			wantErr: `"GET /user-profile" and "GET /user/profile" both map to the name "get_user_profile"`,
		},
		{
			name: "title with no usable characters",
			doc: `{"swagger": "2.0", "info": {"title": "!!!", "version": "1"}, "basePath": "/",
				"paths": {"/a": {"get": {"responses": {"200": {"description": "ok"}}}}}}`,
			wantErr: `cannot derive a data source name from title "!!!"`,
		},
		{
			name:    "missing base path",
			doc:     `{"swagger": "2.0", "info": {"title": "api", "version": "1"}, "paths": {}}`,
			wantErr: "base path is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			doc, err := loads.Analyzed([]byte(tt.doc), "")
			require.NoError(t, err)

			cmd := CmdGenerate()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			err = swaggerToDataSource(cmd, doc.Spec(), "json")
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// TestGeneratedEndpointExpands expands a generated endpoint the way the REST
// data source handler does, so a path parameter really reaches the request.
func TestGeneratedEndpointExpands(t *testing.T) {
	t.Parallel()

	ds := &minderv1.DataSource{}
	out := generateFromFile(t, filepath.Join("testdata", "generate", "petstore.json"))
	require.NoError(t, protoyaml.Unmarshal([]byte(out), ds))

	endpoint := ds.GetRest().GetDef()["get_pets_id_"].GetEndpoint()
	expanded, err := uritemplate.Expand(endpoint, uritemplate.Substitutions{"id": "42"})
	require.NoError(t, err)
	require.Equal(t, "/v1/pets/42", expanded)
}

// TestGenerateIsDeterministic checks that operations come out in the same
// order on every run, so golden files and collision errors are stable.
func TestGenerateIsDeterministic(t *testing.T) {
	t.Parallel()

	input := filepath.Join("testdata", "generate", "petstore.json")
	first := generateFromFile(t, input)
	for range 10 {
		require.Equal(t, first, generateFromFile(t, input))
	}
}

func generateFromFile(t *testing.T, path string) string {
	t.Helper()

	swagger, err := parseOpenAPI(path)
	require.NoError(t, err)

	var out bytes.Buffer
	cmd := CmdGenerate()
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	require.NoError(t, swaggerToDataSource(cmd, swagger, "json"))
	return out.String()
}
