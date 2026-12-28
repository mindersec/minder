// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package artifact

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestBuildFilter(t *testing.T) {
	t.Parallel()
	simpleRegex := `^simpleregex$`
	compiledSimpleRegex := regexp.MustCompile(simpleRegex)
	for _, tc := range []struct {
		name     string
		tags     []string
		regex    string
		mode     TagMatchMode
		expected *filter
		mustErr  bool
	}{
		{
			name:    "tags",
			tags:    []string{"hello", "bye"},
			mustErr: false,
			expected: &filter{
				tagMatcher:      &tagListMatcher{tags: []string{"hello", "bye"}, mode: MatchAllTags},
				retentionPeriod: time.Time{},
			},
		},
		{
			name:    "tags-any",
			tags:    []string{"hello", "bye"},
			mode:    MatchAnyTag,
			mustErr: false,
			expected: &filter{
				tagMatcher:      &tagListMatcher{tags: []string{"hello", "bye"}, mode: MatchAnyTag},
				retentionPeriod: time.Time{},
			},
		},
		{
			name:    "empty-tag",
			tags:    []string{"hello", ""},
			mustErr: true,
		},
		{
			name:    "regex",
			tags:    []string{},
			regex:   simpleRegex,
			mustErr: false,
			expected: &filter{
				tagMatcher: &tagRegexMatcher{
					re: compiledSimpleRegex,
				},
			},
		},
		{
			name:    "invalidregexp",
			tags:    []string{},
			regex:   `$(invalid^`,
			mustErr: true,
		},
		{
			name:    "valid-long-regexp",
			tags:    []string{},
			regex:   `^` + strings.Repeat("A", 1000) + `$`,
			mustErr: true,
		},
		{
			name:    "no-tags",
			tags:    []string{},
			mustErr: false,
			expected: &filter{
				tagMatcher: &tagAllMatcher{},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, err := BuildFilter(tc.tags, tc.regex, tc.mode)
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, f.tagMatcher)
			require.Equal(t, tc.expected.tagMatcher, f.tagMatcher)
		})
	}
}

func Test_filter_IsSkippable(t *testing.T) {
	t.Parallel()

	type fieldsArgs struct {
		tags     []string
		tagRegex string
		mode     TagMatchMode
	}
	type args struct {
		createdAt time.Time
		tags      []string
	}
	tests := []struct {
		name         string
		fieldsArgs   fieldsArgs
		args         args
		wantBuildErr bool
		wantSkip     bool
	}{
		{
			name: "tags and regex is not allowed",
			fieldsArgs: fieldsArgs{
				tags:     []string{"tag1", "tag2"},
				tagRegex: "tag.*",
			},
			args:         args{},
			wantBuildErr: true,
		},
		{
			name: "empty tag is not allowed",
			fieldsArgs: fieldsArgs{
				tags:     []string{""},
				tagRegex: "",
			},
			args:         args{},
			wantBuildErr: true,
		},
		{
			name: "invalid regex is not allowed",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "[",
			},
			args:         args{},
			wantBuildErr: true,
		},
		{
			name: "no tags specified, match all",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"tag1", "tag2"},
			},
		},
		{
			name: "artifact is older than retention period",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "",
			},
			args: args{
				createdAt: provifv1.ArtifactContainerRetentionCutoff().AddDate(0, 0, -1),
				tags:      []string{"tag1", "tag2"},
			},
			wantSkip: true,
		},
		{
			name: "artifact has no tags",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      nil,
			},
			wantSkip: true,
		},
		{
			name: "artifact has empty tag",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{""},
			},
			wantSkip: true,
		},
		{
			name: "artifact is a signature",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{".sig"},
			},
			wantSkip: true,
		},
		{
			name: "artifact tags does not match",
			fieldsArgs: fieldsArgs{
				tags:     []string{"tag1", "tag2"},
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"tag3", "tag4"},
			},
			wantSkip: true,
		},
		{
			name: "artifact tags does match",
			fieldsArgs: fieldsArgs{
				tags:     []string{"tag1", "tag2"},
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"tag1", "tag2"},
			},
		},
		{
			name: "artifact tag subset does match",
			fieldsArgs: fieldsArgs{
				tags:     []string{"tag1"},
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"tag1", "tag2"},
			},
		},
		{
			name: "artifact tag superset does not match",
			fieldsArgs: fieldsArgs{
				tags:     []string{"tag1", "tag2"},
				tagRegex: "",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"tag1"},
			},
			wantSkip: true,
		},
		{
			name: "artifact tags does match with regex",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "tag.*",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"tag1", "tag2"},
			},
		},
		{
			name: "artifact tags does not match with regex",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "tag.*",
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"teg3", "teg4"},
			},
			wantSkip: true,
		},
		{
			name: "artifact with no tags does not match with regex",
			fieldsArgs: fieldsArgs{
				tags:     nil,
				tagRegex: "tag.*",
			},
			args: args{
				createdAt: time.Now(),
				tags:      nil,
			},
			wantSkip: true,
		},
		{
			name: "all-match tags list skips artifact with only one listed tag",
			fieldsArgs: fieldsArgs{
				tags: []string{"latest", "stable"},
				mode: MatchAllTags,
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"latest"},
			},
			wantSkip: true,
		},
		{
			name: "any-match tags list matches artifact with one listed tag",
			fieldsArgs: fieldsArgs{
				tags: []string{"latest", "stable"},
				mode: MatchAnyTag,
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"stable"},
			},
			wantSkip: false,
		},
		{
			name: "any-match tags list skips artifact with no listed tag",
			fieldsArgs: fieldsArgs{
				tags: []string{"latest", "stable"},
				mode: MatchAnyTag,
			},
			args: args{
				createdAt: time.Now(),
				tags:      []string{"dev"},
			},
			wantSkip: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f, err := BuildFilter(tt.fieldsArgs.tags, tt.fieldsArgs.tagRegex, tt.fieldsArgs.mode)
			if tt.wantBuildErr {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)

			if err := f.IsSkippable(tt.args.createdAt, tt.args.tags); tt.wantSkip {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
		})
	}
}

// The retention cutoff must be relative to when the filter is built, not to
// when the process started, or it falls further behind the longer the
// server runs.
func TestBuildFilter_RetentionCutoffIsCurrent(t *testing.T) {
	t.Parallel()

	before := time.Now()
	f, err := BuildFilter(nil, "", MatchAllTags)
	require.NoError(t, err)
	after := time.Now()

	assert.False(t, f.retentionPeriod.Before(before.AddDate(0, -6, 0)),
		"cutoff %s is older than six months before the filter was built", f.retentionPeriod)
	assert.False(t, f.retentionPeriod.After(after.AddDate(0, -6, 0)),
		"cutoff %s is newer than six months before the filter was built", f.retentionPeriod)
}
