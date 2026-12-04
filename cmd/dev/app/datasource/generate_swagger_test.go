// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-openapi/loads"
	"github.com/go-openapi/spec"
	"github.com/spf13/cobra"
	uritemplate "github.com/std-uritemplate/std-uritemplate/go/v2"
	"github.com/stretchr/testify/require"
)

// swaggerDoc builds a Swagger 2.0 document with the given title and a
// GET operation (without parameters) for each path.
func swaggerDoc(t *testing.T, title string, paths ...string) *spec.Swagger {
	t.Helper()

	ops := make([]string, 0, len(paths))
	for _, p := range paths {
		ops = append(ops, fmt.Sprintf(`%q: {"get": {"responses": {"200": {"description": "ok"}}}}`, p))
	}
	doc := fmt.Sprintf(`{"swagger": "2.0", "info": {"title": %q, "version": "1.0"}, "basePath": "/v1", "paths": {%s}}`,
		title, strings.Join(ops, ","))

	analyzed, err := loads.Analyzed([]byte(doc), "2.0")
	require.NoError(t, err)
	return analyzed.Spec()
}

func TestSwaggerTitleToDataSourceName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		title    string
		expected string
	}{
		{"petstore", "petstore"},
		{"My API", "my-api"},
		{"Pet Store v2", "pet-store-v2"},
		{"snake_case_api", "snake_case_api"},
		{"  --Weird!!  Title--  ", "weird-title"},
		{strings.Repeat("a", 70), strings.Repeat("a", 63)},
		{strings.Repeat("a", 62) + " b", strings.Repeat("a", 62)},
		{"!!!", ""},
		{"", ""},
	}

	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, swaggerTitleToDataSourceName(tt.title))
		})
	}
}

func TestGenerateDataSourceName(t *testing.T) {
	t.Parallel()

	for _, title := range []string{"petstore", "My API", "Pet Store v2"} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			ds, err := generateDataSource(&cobra.Command{}, swaggerDoc(t, title, "/pets"), "json")
			require.NoError(t, err)
			require.NoError(t, ds.Validate())
		})
	}

	t.Run("no usable title", func(t *testing.T) {
		t.Parallel()

		_, err := generateDataSource(&cobra.Command{}, swaggerDoc(t, "!!!", "/pets"), "json")
		require.ErrorContains(t, err, "cannot derive a data source name")
	})
}

func TestGenerateDataSourceEndpoints(t *testing.T) {
	t.Parallel()

	ds, err := generateDataSource(&cobra.Command{}, swaggerDoc(t, "petstore", "/pets", "/pets/{id}", "/pets/{id}/owners/{ownerId}"), "json")
	require.NoError(t, err)

	endpoints := map[string]string{}
	for name, def := range ds.GetRest().GetDef() {
		endpoints[name] = def.GetEndpoint()
	}
	require.Equal(t, map[string]string{
		"get_pets":                    "/v1/pets",
		"get_pets_id_":                "/v1/pets/{id}",
		"get_pets_id_owners_ownerid_": "/v1/pets/{id}/owners/{ownerId}",
	}, endpoints)
}

func TestGeneratedEndpointExpandsPathParameters(t *testing.T) {
	t.Parallel()

	ds, err := generateDataSource(&cobra.Command{}, swaggerDoc(t, "petstore", "/pets/{id}"), "json")
	require.NoError(t, err)

	// This is how the REST data source handler builds the request URL.
	endpoint := ds.GetRest().GetDef()["get_pets_id_"].GetEndpoint()
	got, err := uritemplate.Expand(endpoint, map[string]any{"id": "42"})
	require.NoError(t, err)
	require.Equal(t, "/v1/pets/42", got)
}
