// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package jsonyaml_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/util/jsonyaml"
)

func TestConvertJSONToOrderedYAML_Profile(t *testing.T) {
	t.Parallel()

	input := `{
		"remediate": "off",
		"repository": [
			{
				"def": {"branch": "main"},
				"params": {"env": "prod"},
				"name": "Protect main",
				"type": "branch_protection"
			}
		],
		"alert": "on",
		"display_name": "Security Profile",
		"context": {"provider": "github"},
		"id": "11111111-1111-1111-1111-111111111111",
		"name": "sec-profile",
		"type": "profile",
		"version": "v1"
	}`

	got, err := jsonyaml.ConvertJSONToOrderedYAML(json.RawMessage(input), jsonyaml.ProfileFieldOrder)
	require.NoError(t, err)

	want := `version: v1
type: profile
name: sec-profile
context:
  provider: github
id: 11111111-1111-1111-1111-111111111111
display_name: Security Profile
alert: "on"
remediate: "off"
repository:
  - type: branch_protection
    name: Protect main
    params:
      env: prod
    def:
      branch: main
`
	assert.Equal(t, want, got)
}

func TestConvertJSONToOrderedYAML_RuleType(t *testing.T) {
	t.Parallel()

	input := `{
		"version": "v1",
		"type": "rule-type",
		"short_failure_message": "Not enabled",
		"severity": {"value": "high"},
		"release_phase": "beta",
		"name": "secret_scanning",
		"guidance": "Enable it.",
		"display_name": "Secret Scanning",
		"description": "Checks secret scanning.",
		"def": {
			"alert": {"security_advisory": {}, "type": "security_advisory"},
			"remediate": {
				"pull_request": {"body": "PR body", "title": "PR title"},
				"type": "pull_request"
			},
			"eval": {
				"rego": {"def": "package minder", "type": "deny-by-default"},
				"data_sources": [{"name": "ghapi"}],
				"type": "rego"
			},
			"ingest": {
				"rest": {"parse": "json", "endpoint": "/repos"},
				"type": "rest"
			},
			"rule_schema": {"type": "object"},
			"param_schema": {"type": "object"},
			"in_entity": "repository",
			"provider_traits": ["github"]
		},
		"context": {"provider": "github"}
	}`

	got, err := jsonyaml.ConvertJSONToOrderedYAML(json.RawMessage(input), jsonyaml.RuleTypeFieldOrder)
	require.NoError(t, err)

	want := `version: v1
type: rule-type
name: secret_scanning
context:
  provider: github
display_name: Secret Scanning
release_phase: beta
short_failure_message: Not enabled
severity:
  value: high
description: Checks secret scanning.
guidance: Enable it.
def:
  provider_traits:
    - github
  in_entity: repository
  param_schema:
    type: object
  rule_schema:
    type: object
  ingest:
    type: rest
    rest:
      endpoint: /repos
      parse: json
  eval:
    type: rego
    data_sources:
      - name: ghapi
    rego:
      type: deny-by-default
      def: package minder
  remediate:
    type: pull_request
    pull_request:
      title: PR title
      body: PR body
  alert:
    type: security_advisory
    security_advisory: {}
`
	assert.Equal(t, want, got)
}

func TestConvertJSONToOrderedYAML_DataSource(t *testing.T) {
	t.Parallel()

	input := `{
		"rest": {
			"def": {
				"lookup": {
					"input_schema": {"type": "object"},
					"parse": "json",
					"method": "GET",
					"endpoint": "https://example.com/api"
				}
			}
		},
		"name": "example-ds",
		"context": {"project_id": "proj-1"},
		"type": "data-source",
		"version": "v1"
	}`

	got, err := jsonyaml.ConvertJSONToOrderedYAML(json.RawMessage(input), jsonyaml.DataSourceFieldOrder)
	require.NoError(t, err)

	want := `version: v1
type: data-source
name: example-ds
context:
  project_id: proj-1
rest:
  def:
    lookup:
      endpoint: https://example.com/api
      method: GET
      parse: json
      input_schema:
        type: object
`
	assert.Equal(t, want, got)
}

func TestConvertJSONToOrderedYAML_UnknownFieldsPreservedAlphabetically(t *testing.T) {
	t.Parallel()

	input := `{
		"zebra_future": "last-unlisted",
		"alpha_future": "first-unlisted",
		"def": {
			"z_custom": true,
			"a_custom": false,
			"eval": {"type": "jq"},
			"ingest": {"type": "rest"}
		},
		"name": "future-rule",
		"type": "rule-type",
		"version": "v1"
	}`

	got, err := jsonyaml.ConvertJSONToOrderedYAML(json.RawMessage(input), jsonyaml.RuleTypeFieldOrder)
	require.NoError(t, err)

	want := `version: v1
type: rule-type
name: future-rule
alpha_future: first-unlisted
zebra_future: last-unlisted
def:
  ingest:
    type: rest
  eval:
    type: jq
  a_custom: false
  z_custom: true
`
	assert.Equal(t, want, got)
}

func TestConvertJSONToOrderedYAML_EdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		order   *jsonyaml.FieldOrder
		want    string
		wantErr bool
	}{
		{
			name:  "nil order falls back to alphabetical",
			input: `{"z":1,"a":2}`,
			order: nil,
			want:  "a: 2\nz: 1\n",
		},
		{
			name:  "empty object",
			input: `{}`,
			order: jsonyaml.ProfileFieldOrder,
			want:  "{}\n",
		},
		{
			name:  "null value",
			input: `null`,
			order: jsonyaml.ProfileFieldOrder,
			want:  "null\n",
		},
		{
			name:    "invalid json",
			input:   `{invalid`,
			order:   jsonyaml.ProfileFieldOrder,
			wantErr: true,
		},
		{
			name:  "array root applies order to elements",
			input: `[{"name":"p1","type":"profile","version":"v1"}]`,
			order: jsonyaml.ProfileFieldOrder,
			want:  "- version: v1\n  type: profile\n  name: p1\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := jsonyaml.ConvertJSONToOrderedYAML(json.RawMessage(tt.input), tt.order)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestOrderedObject_MarshalJSON(t *testing.T) {
	t.Parallel()

	t.Run("ordered object with nested array and unknown keys", func(t *testing.T) {
		t.Parallel()

		val := map[string]any{
			"repository": []any{
				map[string]any{"def": map[string]any{}, "name": "r1", "type": "secret_scanning"},
			},
			"zebra_ext": "z",
			"alpha_ext": "a",
			"name":      "my-profile",
			"type":      "profile",
			"version":   "v1",
		}

		var buf bytes.Buffer
		err := json.NewEncoder(&buf).Encode(&jsonyaml.OrderedObject{
			Value: val,
			Order: jsonyaml.ProfileFieldOrder,
		})
		require.NoError(t, err)

		want := `{"version":"v1","type":"profile","name":"my-profile","alpha_ext":"a","zebra_ext":"z","repository":[{"type":"secret_scanning","name":"r1","def":{}}]}`
		assert.Equal(t, want, strings.TrimSpace(buf.String()))
	})

	t.Run("nil map and nil slice serialize as null", func(t *testing.T) {
		t.Parallel()

		var nilMap map[string]any
		b, err := json.Marshal(&jsonyaml.OrderedObject{Value: nilMap, Order: jsonyaml.ProfileFieldOrder})
		require.NoError(t, err)
		assert.Equal(t, "null", string(b))

		var nilSlice []any
		b, err = json.Marshal(&jsonyaml.OrderedObject{Value: nilSlice, Order: jsonyaml.ProfileFieldOrder})
		require.NoError(t, err)
		assert.Equal(t, "null", string(b))
	})

	t.Run("nil order falls back to standard json", func(t *testing.T) {
		t.Parallel()

		b, err := json.Marshal(&jsonyaml.OrderedObject{Value: map[string]any{"b": 2, "a": 1}, Order: nil})
		require.NoError(t, err)
		assert.Equal(t, `{"a":1,"b":2}`, string(b))
	})
}

func TestOrderForProto(t *testing.T) {
	t.Parallel()

	assert.Same(t, jsonyaml.ProfileFieldOrder, jsonyaml.OrderForProto("minder.v1.Profile"))
	assert.Same(t, jsonyaml.RuleTypeFieldOrder, jsonyaml.OrderForProto("minder.v1.RuleType"))
	assert.Same(t, jsonyaml.DataSourceFieldOrder, jsonyaml.OrderForProto("minder.v1.DataSource"))
	assert.NotNil(t, jsonyaml.OrderForProto("minder.v1.ListProfilesResponse"))
	assert.NotNil(t, jsonyaml.OrderForProto("minder.v1.ListRuleTypesResponse"))
	assert.NotNil(t, jsonyaml.OrderForProto("minder.v1.ListDataSourcesResponse"))
	assert.Nil(t, jsonyaml.OrderForProto("minder.v1.Repository"))
	assert.Nil(t, jsonyaml.OrderForProto(""))
}
