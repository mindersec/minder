// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package schemaupdate_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/util/schemaupdate"
)

const (
	baseSchemaDef = `{
		"type": "object",
		"properties": {
			"foo": {
				"type": "string"
			}
		}
	}`
	requiredSchemaDef = `{
		"type": "object",
		"properties": {
			"foo": {
				"type": "string"
			}
		},
		"required": ["foo"]
	}`
)

func TestValidateSchemaUpdate(t *testing.T) {
	t.Parallel()

	type args struct {
		oldRuleSchemaDef string
		newRuleSchemaDef string
	}
	tests := []struct {
		name      string
		args      args
		wantErr   bool
		wantError string
	}{
		{
			name: "empty schemas should not error",
			args: args{
				oldRuleSchemaDef: "{}",
				newRuleSchemaDef: "{}",
			},
		},
		{
			name: "empty new schema should not error",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: "{}",
			},
		},
		{
			name: "empty old schema should error if new schema has required fields",
			args: args{
				oldRuleSchemaDef: "{}",
				newRuleSchemaDef: requiredSchemaDef,
			},
			wantErr: true,
		},
		{
			name: "empty old schema should not error if new schema has no required fields",
			args: args{
				oldRuleSchemaDef: "{}",
				newRuleSchemaDef: baseSchemaDef,
			},
		},
		{
			name: "old schema should error if new schema has required fields",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: requiredSchemaDef,
			},
			wantErr: true,
		},
		{
			name: "removing required fields is allowed",
			args: args{
				oldRuleSchemaDef: requiredSchemaDef,
				newRuleSchemaDef: baseSchemaDef,
			},
		},
		{
			name: "old schema should error if new schema deletes fields",
			args: args{
				oldRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"foo": {
							"type": "string"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
				newRuleSchemaDef: baseSchemaDef,
			},
			wantErr: true,
		},
		{
			name: "old schema should error if new schema changes type of field",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: `{
					"type": "bool"
				}`,
			},
			wantErr: true,
		},
		{
			name: "update should succeed if new schema is a superset of old schema",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"foo": {
							"type": "string"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
			},
		},
		{
			name: "adding additionalProperties at the schema root is rejected",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: `{"type":"object","properties":{"foo":{"type":"string"}},"additionalProperties":false}`,
			},
			wantError: `added constraint "additionalProperties" at /`,
		},
		{
			name: "adding minItems at the schema root is rejected",
			args: args{
				oldRuleSchemaDef: `{"type":"array","items":{"type":"string"}}`,
				newRuleSchemaDef: `{"type":"array","items":{"type":"string"},"minItems":1}`,
			},
			wantError: `added constraint "minItems" at /`,
		},
		{
			name: "changing root additionalProperties is rejected",
			args: args{
				oldRuleSchemaDef: `{"type":"object","properties":{"foo":{"type":"string"}},"additionalProperties":true}`,
				newRuleSchemaDef: `{"type":"object","properties":{"foo":{"type":"string"}},"additionalProperties":false}`,
			},
			wantError: `changed constraint "additionalProperties" at /`,
		},
		{
			name: "changing root minItems is rejected",
			args: args{
				oldRuleSchemaDef: `{"type":"array","items":{"type":"string"},"minItems":1}`,
				newRuleSchemaDef: `{"type":"array","items":{"type":"string"},"minItems":5}`,
			},
			wantError: `changed constraint "minItems" at /`,
		},
		{
			name: "adding a root schema identifier is allowed",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: `{"$id":"https://example.com/rule-schema","type":"object","properties":{"foo":{"type":"string"}}}`,
			},
		},
		{
			name: "adding a root schema dialect is allowed",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"foo":{"type":"string"}}}`,
			},
		},
		{
			name: "adding a constraint to a scalar schema root is rejected",
			args: args{
				oldRuleSchemaDef: `{"type":"string"}`,
				newRuleSchemaDef: `{"type":"string","minLength":10}`,
			},
			wantError: `added constraint "minLength" at /`,
		},
		{
			name: "adding a root constraint to an empty schema is rejected",
			args: args{
				oldRuleSchemaDef: `{}`,
				newRuleSchemaDef: `{"type":"object","properties":{"foo":{"type":"string"}},"additionalProperties":false}`,
			},
			wantError: `added constraint "additionalProperties" at /`,
		},
		{
			name: "making the inferred root object type explicit is allowed",
			args: args{
				oldRuleSchemaDef: `{"properties":{"foo":{"type":"string"}}}`,
				newRuleSchemaDef: baseSchemaDef,
			},
		},
		{
			name: "Changing the items type of an array should error",
			args: args{
				oldRuleSchemaDef: `{
					"type": "array",
					"items": {
						"type": "string"
					}
				}`,
				newRuleSchemaDef: `{
					"type": "array",
					"items": {
						"type": "bool"
					}
				}`,
			},
			wantErr: true,
		},
		{
			name: "adding a constraint to root array items is rejected",
			args: args{
				oldRuleSchemaDef: `{"type":"array","items":{"type":"string"}}`,
				newRuleSchemaDef: `{"type":"array","items":{"type":"string","pattern":"^a"}}`,
			},
			wantErr: true,
		},
		{
			name: "editing annotations on root array items is allowed",
			args: args{
				oldRuleSchemaDef: `{"type":"array","items":{"type":"string","title":"Old"}}`,
				newRuleSchemaDef: `{"type":"array","items":{"type":"string","title":"New","default":"value"}}`,
			},
		},
		{
			name: "changing the description is allowed",
			args: args{
				oldRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"foo": {
							"type": "string",
							"description": "foo desc original"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
				newRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"foo": {
							"type": "string",
							"description": "foo desc modified"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
			},
			wantErr: false,
		},
		{
			name: "changing a property named description is not allowed",
			args: args{
				oldRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"description": {
							"type": "string"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
				newRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"description": {
							"type": "int"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
			},
			wantErr: true,
		},
		{
			name: "changing the default is allowed",
			args: args{
				oldRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"foo": {
							"type": "string",
							"default": "f-o-o"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
				newRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"foo": {
							"type": "string",
							"default": "o-o-f"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
			},
			wantErr: false,
		},
		{
			name: "changing a property named default is not allowed",
			args: args{
				oldRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"default": {
							"type": "string"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
				newRuleSchemaDef: `{
					"type": "object",
					"properties": {
						"default": {
							"type": "int"
						},
						"bar": {
							"type": "string"
						}
					}
				}`,
			},
			wantErr: true,
		},
		{
			name: "Removing the properties map is not allowed",
			args: args{
				oldRuleSchemaDef: baseSchemaDef,
				newRuleSchemaDef: `{
					"type": "object"
				}`,
			},
			wantErr: true,
		},
		{
			name: "unchanged object without properties is allowed",
			args: args{
				oldRuleSchemaDef: `{"type": "object"}`,
				newRuleSchemaDef: `{"type": "object"}`,
			},
		},
		{
			name: "unchanged array without items is allowed",
			args: args{
				oldRuleSchemaDef: `{"type": "array"}`,
				newRuleSchemaDef: `{"type": "array"}`,
			},
		},
		{
			name: "unchanged nested object without properties is allowed",
			args: args{
				oldRuleSchemaDef: `{"type": "object", "properties": {"foo": {"type": "object"}}}`,
				newRuleSchemaDef: `{"type": "object", "properties": {"foo": {"type": "object"}}}`,
			},
		},
		{
			name: "adding required fields to an object without properties is not allowed",
			args: args{
				oldRuleSchemaDef: `{"type": "object"}`,
				newRuleSchemaDef: `{"type": "object", "required": ["foo"]}`,
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			oldRuleSchema := &structpb.Struct{}
			newRuleSchema := &structpb.Struct{}
			require.NoError(t, protojson.Unmarshal([]byte(tt.args.oldRuleSchemaDef), oldRuleSchema),
				"expected no error parsing old rule schema")
			require.NoError(t, protojson.Unmarshal([]byte(tt.args.newRuleSchemaDef), newRuleSchema),
				"expected no error parsing new rule schema")

			err := schemaupdate.ValidateSchemaUpdate(oldRuleSchema, newRuleSchema)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
			} else if tt.wantErr {
				require.Error(t, err, "expected error validating schema update")
			} else {
				require.NoError(t, err, "expected no error validating schema update")
			}
		})
	}
}

func TestValidateSchemaUpdateAddedConstraints(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		oldProperties string
		newProperties string
		wantError     string
	}{
		{
			name:          "adds a minimum length",
			oldProperties: `{"name":{"type":"string"}}`,
			newProperties: `{"name":{"type":"string","minLength":10}}`,
			wantError:     `added constraint "minLength" at /properties/name`,
		},
		{
			name:          "adds an explicit zero minimum",
			oldProperties: `{"name":{"type":"string"}}`,
			newProperties: `{"name":{"type":"string","minLength":0}}`,
			wantError:     `added constraint "minLength" at /properties/name`,
		},
		{
			name:          "adds an enum",
			oldProperties: `{"mode":{"type":"string"}}`,
			newProperties: `{"mode":{"type":"string","enum":["strict"]}}`,
			wantError:     `added constraint "enum" at /properties/mode`,
		},
		{
			name:          "adds a minimum",
			oldProperties: `{"count":{"type":"integer"}}`,
			newProperties: `{"count":{"type":"integer","minimum":1}}`,
			wantError:     `added constraint "minimum" at /properties/count`,
		},
		{
			name:          "adds a pattern to a nested field",
			oldProperties: `{"settings":{"type":"object","properties":{"name":{"type":"string"}}}}`,
			newProperties: `{"settings":{"type":"object","properties":{"name":{"type":"string","pattern":"^a"}}}}`,
			wantError:     `added constraint "pattern" at /properties/settings/properties/name`,
		},
		{
			name:          "adds a constraint to an array item field",
			oldProperties: `{"rules":{"type":"array","items":{"properties":{"name":{"type":"string"}}}}}`,
			newProperties: `{"rules":{"type":"array","items":{"properties":{"name":{"type":"string","maxLength":10}}}}}`,
			wantError:     `added constraint "maxLength" at /properties/rules/items/properties/name`,
		},
		{
			name:          "adds a constraint to a positional array item",
			oldProperties: `{"rules":{"type":"array","prefixItems":[{"type":"string"}]}}`,
			newProperties: `{"rules":{"type":"array","prefixItems":[{"type":"string","const":"fixed"}]}}`,
			wantError:     `added constraint "const" at /properties/rules/prefixItems/0`,
		},
		{
			name:          "adds an items constraint to an existing array",
			oldProperties: `{"rules":{"type":"array"}}`,
			newProperties: `{"rules":{"type":"array","items":{"type":"string"}}}`,
			wantError:     `added constraint "items" at /properties/rules`,
		},
		{
			name:          "adds constraints to previously unrestricted items",
			oldProperties: `{"rules":{"type":"array","items":true}}`,
			newProperties: `{"rules":{"type":"array","items":{"type":"string"}}}`,
			wantError:     `added constraint "type" at /properties/rules/items`,
		},
		{
			name:          "raises an explicit zero minimum",
			oldProperties: `{"count":{"type":"number","minimum":0}}`,
			newProperties: `{"count":{"type":"number","minimum":5}}`,
			wantError:     `cannot remove properties from rule schema`,
		},
		{
			name:          "enables an explicit false uniqueItems",
			oldProperties: `{"list":{"type":"array","uniqueItems":false}}`,
			newProperties: `{"list":{"type":"array","uniqueItems":true}}`,
			wantError:     `cannot remove properties from rule schema`,
		},
		{
			name:          "keeps an explicit zero minimum",
			oldProperties: `{"count":{"type":"number","minimum":0}}`,
			newProperties: `{"count":{"type":"number","minimum":0}}`,
		},
		{
			name:          "keeps an explicit false uniqueItems",
			oldProperties: `{"list":{"type":"array","uniqueItems":false}}`,
			newProperties: `{"list":{"type":"array","uniqueItems":false}}`,
		},
		{
			name:          "raises an existing minimum length",
			oldProperties: `{"name":{"type":"string","minLength":3}}`,
			newProperties: `{"name":{"type":"string","minLength":10}}`,
			wantError:     `cannot remove properties from rule schema`,
		},
		{
			name:          "keeps an existing constraint",
			oldProperties: `{"name":{"type":"string","minLength":3}}`,
			newProperties: `{"name":{"type":"string","minLength":3}}`,
		},
		{
			name:          "adds and edits metadata on a nested array item",
			oldProperties: `{"rules":{"type":"array","items":{"type":"string","title":"Old","description":"old","default":"old"}}}`,
			newProperties: `{"rules":{"type":"array","items":{"type":"string","title":"New","description":"new","default":"new","examples":["example"]}}}`,
		},
		{
			name:          "adds a constrained optional property",
			oldProperties: `{"name":{"type":"string"}}`,
			newProperties: `{"name":{"type":"string"},"mode":{"type":"string","enum":["strict"]}}`,
		},
		{
			name:          "adds a constrained optional property inside an existing object",
			oldProperties: `{"settings":{"type":"object"}}`,
			newProperties: `{"settings":{"type":"object","properties":{"name":{"type":"string","minLength":10}}}}`,
		},
		{
			name:          "checks a property named title",
			oldProperties: `{"title":{"type":"string"}}`,
			newProperties: `{"title":{"type":"string","minLength":10}}`,
			wantError:     `added constraint "minLength" at /properties/title`,
		},
		{
			name:          "escapes property names in the schema path",
			oldProperties: `{"a~/b":{"type":"string"}}`,
			newProperties: `{"a~/b":{"type":"string","pattern":"^a"}}`,
			wantError:     `added constraint "pattern" at /properties/a~0~1b`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			oldSchema := &structpb.Struct{}
			newSchema := &structpb.Struct{}
			require.NoError(t, protojson.Unmarshal([]byte(`{"type":"object","properties":`+tt.oldProperties+"}"), oldSchema))
			require.NoError(t, protojson.Unmarshal([]byte(`{"type":"object","properties":`+tt.newProperties+"}"), newSchema))

			err := schemaupdate.ValidateSchemaUpdate(oldSchema, newSchema)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
		})
	}
}
