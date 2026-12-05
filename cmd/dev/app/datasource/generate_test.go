// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"buf.build/go/protoyaml"
	"github.com/stretchr/testify/require"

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

// runGenerate writes spec to a temporary file, runs `datasource generate` on it
// with the given extra args, and returns what the command wrote to its output.
func runGenerate(t *testing.T, spec string, extraArgs ...string) (string, error) {
	t.Helper()

	specPath := filepath.Join(t.TempDir(), "swagger.json")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o600))

	var out, errOut bytes.Buffer
	cmd := CmdGenerate()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{specPath}, extraArgs...))

	err := cmd.Execute()
	return out.String(), err
}

// generateDataSource runs the generate command and parses its output as a DataSource.
func generateDataSource(t *testing.T, spec string, extraArgs ...string) *minderv1.DataSource {
	t.Helper()

	out, err := runGenerate(t, spec, extraArgs...)
	require.NoError(t, err)

	ds := &minderv1.DataSource{}
	require.NoError(t, protoyaml.Unmarshal([]byte(out), ds), "output should be a valid DataSource:\n%s", out)
	require.Equal(t, minderv1.VersionV1, ds.GetVersion())
	require.Equal(t, "data-source", ds.GetType())
	require.NotNil(t, ds.GetRest(), "expected a REST data source")
	return ds
}

func TestGenerateCommand(t *testing.T) {
	t.Parallel()

	t.Run("single endpoint without parameters", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/status": {"get": {"responses": {"200": {"description": "ok"}}}}
  }
}`)

		defs := ds.GetRest().GetDef()
		require.Len(t, defs, 1)
		def := defs["get_status"]
		require.NotNil(t, def)
		require.Equal(t, "GET", def.GetMethod())
		require.Equal(t, "/v1/status", def.GetEndpoint())
		require.Equal(t, "json", def.GetParse())
		require.Empty(t, def.GetInputSchema().AsMap())
		require.Nil(t, def.GetBody())
	})

	t.Run("parse flag is applied to endpoints", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/status": {"get": {"responses": {"200": {"description": "ok"}}}}
  }
}`, "--parse=")

		require.Equal(t, "", ds.GetRest().GetDef()["get_status"].GetParse())
	})

	t.Run("endpoint with path parameter", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/users/{id}": {
      "get": {
        "parameters": [{"name": "id", "in": "path", "required": true, "type": "string"}],
        "responses": {"200": {"description": "ok"}}
      }
    }
  }
}`)

		defs := ds.GetRest().GetDef()
		require.Len(t, defs, 1)
		def := defs["get_users_id_"]
		require.NotNil(t, def)
		require.Equal(t, "GET", def.GetMethod())
		// TODO: url.JoinPath escapes {id} to %7Bid%7D; this should be /v1/users/{id}
		require.Equal(t, "/v1/users/%7Bid%7D", def.GetEndpoint())

		schema := def.GetInputSchema().AsMap()
		require.Equal(t, "object", schema["type"])
		require.Contains(t, schema["properties"], "id")
		require.Equal(t, []any{"id"}, schema["required"])
	})

	t.Run("optional parameter is not required", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/search": {
      "get": {
        "parameters": [{"name": "q", "in": "query", "type": "string"}],
        "responses": {"200": {"description": "ok"}}
      }
    }
  }
}`)

		schema := ds.GetRest().GetDef()["get_search"].GetInputSchema().AsMap()
		require.Contains(t, schema["properties"], "q")
		require.NotContains(t, schema, "required")
	})

	t.Run("header parameter becomes an input property", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/status": {
      "get": {
        "parameters": [{"name": "X-Api-Key", "in": "header", "type": "string"}],
        "responses": {"200": {"description": "ok"}}
      }
    }
  }
}`)

		// Headers are not sent as headers; they are only exposed as input fields.
		schema := ds.GetRest().GetDef()["get_status"].GetInputSchema().AsMap()
		require.Contains(t, schema["properties"], "X-Api-Key")
	})

	for _, method := range []string{"post", "put"} {
		t.Run(method+" endpoint reads the body from the body field", func(t *testing.T) {
			t.Parallel()

			ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/items": {
      "`+method+`": {
        "parameters": [{"name": "body", "in": "body", "schema": {"type": "object"}}],
        "responses": {"200": {"description": "ok"}}
      }
    }
  }
}`)

			defs := ds.GetRest().GetDef()
			require.Len(t, defs, 1)
			def := defs[method+"_items"]
			require.NotNil(t, def)
			require.Equal(t, "/v1/items", def.GetEndpoint())
			require.Equal(t, "body", def.GetBodyFromField())

			schema := def.GetInputSchema().AsMap()
			require.Equal(t, "object", schema["type"])
			props, ok := schema["properties"].(map[string]any)
			require.True(t, ok)
			require.Equal(t, map[string]any{"type": "object"}, props["body"])
		})
	}

	t.Run("multiple endpoints and methods", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {
    "/items": {
      "get": {"responses": {"200": {"description": "ok"}}},
      "post": {"responses": {"200": {"description": "ok"}}}
    },
    "/items/all": {"delete": {"responses": {"200": {"description": "ok"}}}}
  }
}`)

		defs := ds.GetRest().GetDef()
		require.Len(t, defs, 3)
		require.Equal(t, "GET", defs["get_items"].GetMethod())
		require.Equal(t, "POST", defs["post_items"].GetMethod())
		require.Equal(t, "DELETE", defs["delete_items_all"].GetMethod())
		require.Equal(t, "/v1/items/all", defs["delete_items_all"].GetEndpoint())
	})

	t.Run("document without paths produces no definitions", func(t *testing.T) {
		t.Parallel()

		ds := generateDataSource(t, `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {}
}`)

		require.Empty(t, ds.GetRest().GetDef())
	})
}

func TestGenerateCommandErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		spec    string
		args    []string
		wantErr string
	}{
		{
			name:    "empty document",
			spec:    ``,
			wantErr: "failed to parse OpenAPI spec",
		},
		{
			name:    "empty object",
			spec:    `{}`,
			wantErr: "info section is required",
		},
		{
			name: "missing base path",
			spec: `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "paths": {"/status": {"get": {"responses": {"200": {"description": "ok"}}}}}
}`,
			wantErr: "base path is required",
		},
		{
			name: "missing paths",
			spec: `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1"
}`,
			wantErr: "paths section is required",
		},
		{
			name: "unsupported parse format",
			spec: `{
  "swagger": "2.0",
  "info": {"title": "example", "version": "1.0"},
  "basePath": "/v1",
  "paths": {}
}`,
			args:    []string{"--parse=xml"},
			wantErr: "unsupported parse format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out, err := runGenerate(t, tt.spec, tt.args...)
			require.ErrorContains(t, err, tt.wantErr)
			require.Empty(t, out, "nothing should be written on error")
		})
	}
}

func TestGenerateCommandRequiresOneArgument(t *testing.T) {
	t.Parallel()

	cmd := CmdGenerate()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{})
	require.Error(t, cmd.Execute())
}
