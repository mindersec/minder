// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/release-utils/tar"
)

// importLayouts is a utility function that reads OCI layouts from a
// directory and pushed them to the test registry. The directory name
// is used as the tat
func pushImageLayout(t *testing.T, layoutPath, tagPath string) {
	t.Helper()

	tag := fmt.Sprintf("%s/%s", os.Getenv("MINDER_TEST_REGISTRY"), tagPath)

	ref, err := name.ParseReference(tag)
	require.NoError(t, err)

	l, err := layout.ImageIndexFromPath(layoutPath)
	require.NoError(t, err)

	m, err := l.IndexManifest()
	require.NoError(t, err)

	desc := m.Manifests[0]
	require.True(t, desc.MediaType.IsImage(), "layout must be an image")

	i, err := l.Image(desc.Digest)
	require.NoError(t, err)

	// Push the image
	require.NoError(t, remote.Write(ref, i))
}

func TestBundleFromOCIImage(t *testing.T) {
	t.Parallel()
	if os.Getenv("MINDER_TEST_REGISTRY") == "" {
		t.Log("no test registry available, skipping")
		t.SkipNow()
	}

	// Extract the test images
	dir := t.TempDir()
	require.NoError(t, tar.Extract("testdata/images.tar.gz", dir))

	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, tag string)
		err     error
	}{
		{
			name: "normal-signed",
			prepare: func(t *testing.T, tag string) {
				t.Helper()
				pushImageLayout(t, filepath.Join(dir, "signed"), tag)
				pushImageLayout(t, filepath.Join(dir, "signed.sig"), tag+":sha256-992470149ecab5c4f1363b1943cc935dd58e16d833bbab3019949ff77d8b3060.sig")
			},
		},
		{
			name: "no-signature",
			prepare: func(t *testing.T, tag string) {
				t.Helper()
				pushImageLayout(t, filepath.Join(dir, "signed"), tag)
			},
			err: ErrProvenanceNotFoundOrIncomplete,
		},
		{
			name: "invalid-signature",
			prepare: func(t *testing.T, tag string) {
				t.Helper()
				pushImageLayout(t, filepath.Join(dir, "signed"), tag)
				pushImageLayout(t, filepath.Join(dir, "signed"), tag+":sha256-992470149ecab5c4f1363b1943cc935dd58e16d833bbab3019949ff77d8b3060.sig")
			},
			err: ErrProvenanceNotFoundOrIncomplete,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.prepare(t, fmt.Sprintf("bundle-from-oci-image/%s", tc.name))

			bundle, err := bundleFromOCIImage(
				context.Background(),
				fmt.Sprintf("%s/bundle-from-oci-image/%s", os.Getenv("MINDER_TEST_REGISTRY"), tc.name),
				authn.Anonymous,
			)

			if tc.err != nil {
				require.Error(t, err)
				require.True(t, errors.Is(err, tc.err))
				return
			}

			require.NoError(t, err)
			require.Len(t, bundle, 1)
		})
	}
}

func TestGetVerificationMaterialTlogEntries(t *testing.T) {
	t.Parallel()

	validBodyBytes := []byte(`{"apiVersion":"0.0.1","kind":"hashedrekord"}`)
	validBodyB64 := base64.StdEncoding.EncodeToString(validBodyBytes)
	validSET := []byte("signed-entry-timestamp")
	validSETB64 := base64.StdEncoding.EncodeToString(validSET)
	validLogIDHex := "deadbeef01234567"
	validLogID, err := hex.DecodeString(validLogIDHex)
	require.NoError(t, err)

	makeBundleJSON := func(mutator func(map[string]any)) string {
		doc := map[string]any{
			"SignedEntryTimestamp": validSETB64,
			"Payload": map[string]any{
				"body":           validBodyB64,
				"integratedTime": float64(1700000000),
				"logIndex":       float64(42),
				"logID":          validLogIDHex,
			},
		}
		if mutator != nil {
			mutator(doc)
		}
		raw, mErr := json.Marshal(doc)
		require.NoError(t, mErr)
		return string(raw)
	}

	t.Run("valid cosign bundle", func(t *testing.T) {
		t.Parallel()

		layer := v1.Descriptor{
			Annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(nil),
			},
		}
		entries, err := getVerificationMaterialTlogEntries(layer)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, int64(42), entries[0].GetLogIndex())
		assert.Equal(t, validLogID, entries[0].GetLogId().GetKeyId())
		assert.Equal(t, "hashedrekord", entries[0].GetKindVersion().GetKind())
		assert.Equal(t, "0.0.1", entries[0].GetKindVersion().GetVersion())
		assert.Equal(t, int64(1700000000), entries[0].GetIntegratedTime())
		assert.Equal(t, validSET, entries[0].GetInclusionPromise().GetSignedEntryTimestamp())
		assert.Equal(t, validBodyBytes, entries[0].GetCanonicalizedBody())
	})

	malformedCases := []struct {
		name        string
		annotations map[string]string
	}{
		{
			name:        "nil annotations",
			annotations: nil,
		},
		{
			name:        "null json bundle",
			annotations: map[string]string{"dev.sigstore.cosign/bundle": "null"},
		},
		{
			name: "missing Payload",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					delete(d, "Payload")
				}),
			},
		},
		{
			name: "non-object Payload",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"] = "not-an-object"
				}),
			},
		},
		{
			name: "null Payload",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"] = nil
				}),
			},
		},
		{
			name: "body decodes to null",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"].(map[string]any)["body"] = base64.StdEncoding.EncodeToString([]byte("null"))
				}),
			},
		},
		{
			name: "body missing apiVersion",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"].(map[string]any)["body"] = base64.StdEncoding.EncodeToString([]byte(`{"kind":"hashedrekord"}`))
				}),
			},
		},
		{
			name: "body non-string apiVersion",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"].(map[string]any)["body"] = base64.StdEncoding.EncodeToString(
						[]byte(`{"apiVersion":123,"kind":"hashedrekord"}`),
					)
				}),
			},
		},
		{
			name: "body missing kind",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"].(map[string]any)["body"] = base64.StdEncoding.EncodeToString([]byte(`{"apiVersion":"0.0.1"}`))
				}),
			},
		},
		{
			name: "body non-string kind",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["Payload"].(map[string]any)["body"] = base64.StdEncoding.EncodeToString(
						[]byte(`{"apiVersion":"0.0.1","kind":456}`),
					)
				}),
			},
		},
		{
			name: "outer keys do not leak into body fields",
			annotations: map[string]string{
				"dev.sigstore.cosign/bundle": makeBundleJSON(func(d map[string]any) {
					d["apiVersion"] = "0.0.1"
					d["kind"] = "hashedrekord"
					d["Payload"].(map[string]any)["body"] = base64.StdEncoding.EncodeToString([]byte(`{}`))
				}),
			},
		},
	}

	for _, tc := range malformedCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			layer := v1.Descriptor{Annotations: tc.annotations}
			assert.NotPanics(t, func() {
				entries, gotErr := getVerificationMaterialTlogEntries(layer)
				assert.Error(t, gotErr)
				assert.Nil(t, entries)
			})
		})
	}
}
