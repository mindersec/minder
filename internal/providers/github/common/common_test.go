// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package common provides common utilities for the GitHub provider
package common

import (
	"testing"

	go_github "github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/providers/github/properties"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestConvertRepositories(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		repos    []*go_github.Repository
		expected []*minderv1.Repository
	}{
		{
			name: "Convert non-archived github repositories to minder repositories",
			repos: []*go_github.Repository{
				{
					Name:           new("minder"),
					Owner:          &go_github.User{Login: new("owner")},
					ID:             new(int64(12345)),
					FullName:       new("mindersec/minder"),
					HTMLURL:        new("https://github.com/mindersec/minder"),
					HooksURL:       new("https://github.com/mindersec/minder/hooks"),
					DeploymentsURL: new("https://github.com/mindersec/minder/deploy"),
					CloneURL:       new("https://github.com/mindersec/minder/clone"),
					Private:        new(false),
					Fork:           new(false),
					Archived:       new(false),
				},
			},
			expected: []*minderv1.Repository{
				{
					Name:      "minder",
					Owner:     "owner",
					RepoId:    12345,
					HookUrl:   "https://github.com/mindersec/minder/hooks",
					DeployUrl: "https://github.com/mindersec/minder/deploy",
					CloneUrl:  "https://github.com/mindersec/minder/clone",
					IsPrivate: false,
					IsFork:    false,
					Properties: gitHubRepoToMap(&go_github.Repository{
						Name:           new("minder"),
						Owner:          &go_github.User{Login: new("owner")},
						ID:             new(int64(12345)),
						FullName:       new("mindersec/minder"),
						HTMLURL:        new("https://github.com/mindersec/minder"),
						HooksURL:       new("https://github.com/mindersec/minder/hooks"),
						DeploymentsURL: new("https://github.com/mindersec/minder/deploy"),
						CloneURL:       new("https://github.com/mindersec/minder/clone"),
						Private:        new(false),
						Fork:           new(false),
						Archived:       new(false),
					}),
				},
			},
		},
		{
			name: "Skip archived github repositories",
			repos: []*go_github.Repository{
				{
					Name:           new("feedback"),
					Owner:          &go_github.User{Login: new("owner")},
					ID:             new(int64(2)),
					HooksURL:       new("https://github.com/stacklok/feedback/hooks"),
					DeploymentsURL: new("https://github.com/stacklok/feedback/deploy"),
					CloneURL:       new("https://github.com/stacklok/feedback/clone"),
					Private:        new(false),
					Fork:           new(false),
					Archived:       new(true),
				},
			},
			expected: []*minderv1.Repository(nil),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			actual := ConvertRepositories(tt.repos)
			assert.Equal(t, tt.expected, actual)
		})
	}
}

// function to get properties.GitHubRepoToMap as structpb.Struct
func gitHubRepoToMap(repo *go_github.Repository) *structpb.Struct {
	propsMap := properties.GitHubRepoToMap(repo)
	props, err := structpb.NewStruct(propsMap)
	if err != nil {
		panic(err)
	}
	return props
}
