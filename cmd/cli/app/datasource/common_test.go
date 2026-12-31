// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestFormatDataSourceFunctions(t *testing.T) {
	t.Parallel()

	mustStruct := func(m map[string]any) *structpb.Struct {
		t.Helper()
		s, err := structpb.NewStruct(m)
		require.NoError(t, err)
		return s
	}

	tests := []struct {
		name string
		ds   *minderv1.DataSource
		want []string
	}{
		{
			name: "nil data source",
			ds:   nil,
			want: nil,
		},
		{
			name: "rest data source with required and optional args",
			ds: &minderv1.DataSource{
				Driver: &minderv1.DataSource_Rest{
					Rest: &minderv1.RestDataSource{
						Def: map[string]*minderv1.RestDataSource_Def{
							"query": {
								InputSchema: mustStruct(map[string]any{
									"type":     "object",
									"required": []any{"package", "version"},
									"properties": map[string]any{
										"version": map[string]any{"type": "string"},
										"package": map[string]any{"type": "string"},
										"tag":     map[string]any{"type": "string"},
									},
								}),
							},
							"health": {},
						},
					},
				},
			},
			want: []string{"health", "query(package*, tag, version*)"},
		},
		{
			name: "rest data source with empty input schema properties",
			ds: &minderv1.DataSource{
				Driver: &minderv1.DataSource_Rest{
					Rest: &minderv1.RestDataSource{
						Def: map[string]*minderv1.RestDataSource_Def{
							"ping": {
								InputSchema: mustStruct(map[string]any{
									"type":       "object",
									"properties": map[string]any{},
								}),
							},
						},
					},
				},
			},
			want: []string{"ping"},
		},
		{
			name: "structured data source",
			ds: &minderv1.DataSource{
				Driver: &minderv1.DataSource_Structured{
					Structured: &minderv1.StructDataSource{
						Def: map[string]*minderv1.StructDataSource_Def{
							"security_policy": {},
							"codeowners":      {},
						},
					},
				},
			},
			want: []string{"codeowners", "security_policy"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, formatDataSourceFunctions(tc.ds))
		})
	}
}
