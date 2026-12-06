// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package mindpak

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestVerify(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		bundle      func() *Bundle
		expectError string
	}{
		{
			name: "valid bundle",
			bundle: func() *Bundle {
				return validTestBundle()
			},
		},
		{
			name: "nil bundle",
			bundle: func() *Bundle {
				return nil
			},
			expectError: "bundle is nil",
		},
		{
			name: "missing manifest",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Manifest = nil
				return b
			},
			expectError: "bundle manifest is missing",
		},
		{
			name: "unread bundle",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Files = nil
				return b
			},
			expectError: "bundle contents have not been loaded",
		},
		{
			name: "manifest without files",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Manifest.Files = &Files{}
				return b
			},
			expectError: "does not declare any files",
		},
		{
			name: "missing declared file",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Files.Profiles = nil
				return b
			},
			expectError: `file "profile.yaml" is declared in the manifest but missing from the bundle`,
		},
		{
			name: "undeclared file",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Files.Profiles = append(b.Files.Profiles, &File{
					Name:   "extra.yaml",
					Hashes: map[HashAlgorithm]string{SHA256: "extra"},
				})
				return b
			},
			expectError: `file "extra.yaml" is present in the bundle but not declared in the manifest`,
		},
		{
			name: "hash mismatch",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Files.Profiles[0].Hashes[SHA256] = "tampered"
				return b
			},
			expectError: `file "profile.yaml" hash mismatch`,
		},
		{
			name: "missing hashes",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Manifest.Files.RuleTypes[0].Hashes = nil
				return b
			},
			expectError: `file "rule-type.yaml" has no hashes in the manifest`,
		},
		{
			name: "unsupported hash algorithm",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Manifest.Files.DataSources[0].Hashes = map[HashAlgorithm]string{"md5": "hash"}
				return b
			},
			expectError: `file "data-source.yaml" uses unsupported hash algorithm "md5"`,
		},
		{
			name: "empty hash",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Manifest.Files.Profiles[0].Hashes[SHA256] = ""
				return b
			},
			expectError: `file "profile.yaml" has an empty "sha-256" hash in the manifest`,
		},
		{
			name: "duplicate declared file",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Manifest.Files.Profiles = append(b.Manifest.Files.Profiles, &File{
					Name:   "profile.yaml",
					Hashes: map[HashAlgorithm]string{SHA256: "profile"},
				})
				return b
			},
			expectError: `manifest declares file "profile.yaml" more than once`,
		},
		{
			name: "duplicate file in bundle",
			bundle: func() *Bundle {
				b := validTestBundle()
				b.Files.Profiles = append(b.Files.Profiles, &File{
					Name:   "profile.yaml",
					Hashes: map[HashAlgorithm]string{SHA256: "profile"},
				})
				return b
			},
			expectError: `bundle contains duplicate file "profile.yaml"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.bundle().Verify()
			if tc.expectError == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.expectError)
		})
	}
}

func TestVerifyAfterUpdateManifest(t *testing.T) {
	t.Parallel()

	source := fstest.MapFS{
		PathProfiles + "/profile.yaml":        &fstest.MapFile{Data: []byte("profile")},
		PathRuleTypes + "/rule_type.yaml":     &fstest.MapFile{Data: []byte("rule type")},
		PathDataSources + "/data_source.yaml": &fstest.MapFile{Data: []byte("data source")},
	}
	bundle := &Bundle{Source: source}
	require.NoError(t, bundle.ReadSource())

	// A bundle without a manifest does not declare its files and is rejected.
	require.ErrorContains(t, bundle.Verify(), "does not declare any files")

	require.NoError(t, bundle.UpdateManifest())
	require.NoError(t, bundle.Verify())
}

func TestVerifyTestdataBundle(t *testing.T) {
	t.Parallel()

	bundle, err := NewBundleFromDirectory("testdata/t2")
	require.NoError(t, err)
	require.NoError(t, bundle.Verify())
}

func validTestBundle() *Bundle {
	return &Bundle{
		Manifest: &Manifest{
			Files: &Files{
				Profiles: []*File{
					{
						Name:   "profile.yaml",
						Hashes: map[HashAlgorithm]string{SHA256: "profile"},
					},
				},
				RuleTypes: []*File{
					{
						Name:   "rule-type.yaml",
						Hashes: map[HashAlgorithm]string{SHA256: "rule-type"},
					},
				},
				DataSources: []*File{
					{
						Name:   "data-source.yaml",
						Hashes: map[HashAlgorithm]string{SHA256: "data-source"},
					},
				},
			},
		},
		Files: &Files{
			Profiles: []*File{
				{
					Name:   "profile.yaml",
					Hashes: map[HashAlgorithm]string{SHA256: "profile"},
				},
			},
			RuleTypes: []*File{
				{
					Name:   "rule-type.yaml",
					Hashes: map[HashAlgorithm]string{SHA256: "rule-type"},
				},
			},
			DataSources: []*File{
				{
					Name:   "data-source.yaml",
					Hashes: map[HashAlgorithm]string{SHA256: "data-source"},
				},
			},
		},
	}
}
