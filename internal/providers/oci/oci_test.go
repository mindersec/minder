// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package oci

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	imgspecv1 "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	artif "github.com/mindersec/minder/internal/providers/artifact"
	"github.com/mindersec/minder/internal/providers/credentials"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestResolveCreatedAt(t *testing.T) {
	t.Parallel()

	buildTime := time.Date(2024, time.January, 2, 3, 4, 5, 0, time.UTC)
	// poison is returned by the config getter for cases where the annotation is
	// present: if the implementation wrongly consulted the config, the assertion
	// against buildTime (or the expected error) would fail.
	poison := time.Date(1999, time.December, 31, 23, 59, 59, 0, time.UTC)
	epoch := time.Unix(0, 0).UTC()

	configReturning := func(created time.Time) func() (*v1.ConfigFile, error) {
		return func() (*v1.ConfigFile, error) {
			return &v1.ConfigFile{Created: v1.Time{Time: created}}, nil
		}
	}
	configFailing := func() (*v1.ConfigFile, error) {
		return nil, errors.New("config blob unavailable")
	}

	tests := []struct {
		name       string
		man        *v1.Manifest
		configFile func() (*v1.ConfigFile, error)
		want       time.Time
		wantErr    bool
	}{
		{
			name: "annotation present is preferred over config",
			man: &v1.Manifest{Annotations: map[string]string{
				imgspecv1.AnnotationCreated: buildTime.Format(time.RFC3339),
			}},
			configFile: configReturning(poison),
			want:       buildTime,
		},
		{
			name: "invalid annotation returns error and does not use config",
			man: &v1.Manifest{Annotations: map[string]string{
				imgspecv1.AnnotationCreated: "not-a-timestamp",
			}},
			configFile: configReturning(poison),
			wantErr:    true,
		},
		{
			name:       "missing annotation falls back to config created",
			man:        &v1.Manifest{},
			configFile: configReturning(buildTime),
			want:       buildTime,
		},
		{
			name:       "epoch config timestamp is preserved",
			man:        &v1.Manifest{Annotations: map[string]string{}},
			configFile: configReturning(epoch),
			want:       epoch,
		},
		{
			name:       "zero config timestamp is preserved",
			man:        &v1.Manifest{},
			configFile: configReturning(time.Time{}),
			want:       time.Time{},
		},
		{
			name:       "config fetch error is propagated",
			man:        &v1.Manifest{},
			configFile: configFailing,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := resolveCreatedAt(tc.man, tc.configFile)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Truef(t, got.Equal(tc.want), "got %s, want %s", got, tc.want)
		})
	}
}

func TestGetDigest(t *testing.T) {
	t.Parallel()

	const namespace = "testns"

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	img, err := random.Image(256, 1)
	require.NoError(t, err)
	imgRef, err := name.NewTag(fmt.Sprintf("%s/%s/myimage:single", host, namespace))
	require.NoError(t, err)
	require.NoError(t, remote.Write(imgRef, img))
	imgDigest, err := img.Digest()
	require.NoError(t, err)
	imgMediaType, err := img.MediaType()
	require.NoError(t, err)

	amd64, err := random.Image(256, 1)
	require.NoError(t, err)
	arm64, err := random.Image(256, 1)
	require.NoError(t, err)
	idx := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{
			Add:        amd64,
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}},
		},
		mutate.IndexAddendum{
			Add:        arm64,
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}},
		},
	)
	idxRef, err := name.NewTag(fmt.Sprintf("%s/%s/myimage:multi", host, namespace))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(idxRef, idx))
	idxDigest, err := idx.Digest()
	require.NoError(t, err)
	amd64Digest, err := amd64.Digest()
	require.NoError(t, err)

	o := New(nil, host, path.Join(host, namespace))

	tests := []struct {
		name          string
		tag           string
		wantDigest    string
		wantMediaType types.MediaType
		notDigest     string
	}{
		{
			name:          "single image",
			tag:           "single",
			wantDigest:    imgDigest.String(),
			wantMediaType: imgMediaType,
		},
		{
			name:          "multi-arch index",
			tag:           "multi",
			wantDigest:    idxDigest.String(),
			wantMediaType: types.OCIImageIndex,
			notDigest:     amd64Digest.String(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dig, err := o.GetDigest(context.Background(), "myimage", tt.tag)
			require.NoError(t, err)
			assert.Equal(t, tt.wantDigest, dig)
			if tt.notDigest != "" {
				assert.NotEqual(t, tt.notDigest, dig)
			}

			raw, err := o.GetRawManifest(context.Background(), "myimage", dig)
			require.NoError(t, err)
			assert.Equal(t, tt.wantMediaType, raw.MediaType)
			assert.Equal(t, dig, raw.Digest.String())
		})
	}
}

// newRegistryWithManifestOverride starts a test registry pre-loaded with v1
// and v2 tags and returns a server that intercepts GET .../manifests/v2,
// responding with the given HTTP status code instead of serving the real
// manifest. Tag listing is passed through unchanged, so v2 always appears
// in the list and getImage is actually reached for that tag.
func newRegistryWithManifestOverride(t *testing.T, namespace, overrideTag string, overrideStatus int) (host string) {
	t.Helper()
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/manifests/"+overrideTag) {
			w.WriteHeader(overrideStatus)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	host = strings.TrimPrefix(srv.URL, "http://")

	for _, tag := range []string{"v1", "v2"} {
		img, err := random.Image(256, 1)
		require.NoError(t, err)
		ref, err := name.NewTag(fmt.Sprintf("%s/%s/myimage:%s", host, namespace, tag))
		require.NoError(t, err)
		require.NoError(t, remote.Write(ref, img))
	}
	return host
}

func TestGetArtifactVersions_SkipsDeletedTag(t *testing.T) {
	t.Parallel()

	const namespace = "testns"
	// 404 for v2 manifests: tag still listed but remote.Get returns not-found.
	host := newRegistryWithManifestOverride(t, namespace, "v2", http.StatusNotFound)

	o := New(nil, host, path.Join(host, namespace))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, []string{"v1"}, versions[0].Tags)
}

func TestGetArtifactVersions_ReturnsErrorOnNonNotFound(t *testing.T) {
	t.Parallel()

	const namespace = "testns"
	// 429 for v2 manifests: rate-limit must propagate as an error, not be skipped.
	host := newRegistryWithManifestOverride(t, namespace, "v2", http.StatusTooManyRequests)

	o := New(nil, host, path.Join(host, namespace))
	artifact := &minderv1.Artifact{Name: "myimage"}

	_, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.Error(t, err)
}

// alwaysIncludeFilter is a GetArtifactVersionsFilter that never skips anything.
type alwaysIncludeFilter struct{}

func (*alwaysIncludeFilter) IsSkippable(_ time.Time, _ []string) error { return nil }

// newBasicAuthRegistry starts an in-memory registry that requires the given
// Basic credentials on every request. sawAuthHeader reports whether any
// request carried an Authorization header.
func newBasicAuthRegistry(t *testing.T, user, pass string) (host string, sawAuthHeader *atomic.Bool) {
	t.Helper()

	sawAuthHeader = &atomic.Bool{}
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			sawAuthHeader.Store(true)
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != user || p != pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), sawAuthHeader
}

func TestRegistryCallsUseRegistryAuthenticator(t *testing.T) {
	t.Parallel()

	const (
		user = "octocat"
		pass = "secret"
		tag  = "v1"
	)
	basic := &authn.Basic{Username: user, Password: pass}

	calls := map[string]func(ctx context.Context, o *OCI, digest string) error{
		"ListTags": func(ctx context.Context, o *OCI, _ string) error {
			_, err := o.ListTags(ctx, "myimage")
			return err
		},
		"GetDigest": func(ctx context.Context, o *OCI, _ string) error {
			_, err := o.GetDigest(ctx, "myimage", tag)
			return err
		},
		"GetReferrer": func(ctx context.Context, o *OCI, _ string) error {
			_, err := o.GetReferrer(ctx, "myimage", tag, "application/vnd.dev.sigstore.bundle.v0.3+json")
			return err
		},
		"GetManifest": func(ctx context.Context, o *OCI, _ string) error {
			_, err := o.GetManifest(ctx, "myimage", tag)
			return err
		},
		"GetRawManifest": func(ctx context.Context, o *OCI, digest string) error {
			_, err := o.GetRawManifest(ctx, "myimage", digest)
			return err
		},
	}

	for callName, call := range calls {
		t.Run(callName, func(t *testing.T) {
			t.Parallel()

			host, sawAuthHeader := newBasicAuthRegistry(t, user, pass)
			img, err := random.Image(256, 1)
			require.NoError(t, err)
			ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:%s", host, tag))
			require.NoError(t, err)
			require.NoError(t, remote.Write(ref, img, remote.WithAuth(basic)))
			digest, err := img.Digest()
			require.NoError(t, err)
			sawAuthHeader.Store(false)

			// Without the option, calls stay anonymous even when a credential
			// is present, as for the DockerHub and Quay providers.
			anon := New(credentials.NewOAuth2TokenCredential("hub-token"), host, path.Join(host, "testns"))
			err = call(context.Background(), anon, digest.String())
			require.Error(t, err)
			assert.False(t, sawAuthHeader.Load(), "anonymous client must not send credentials")

			authed := New(nil, host, path.Join(host, "testns"), WithRegistryAuthenticator(basic))
			require.NoError(t, call(context.Background(), authed, digest.String()))
			assert.True(t, sawAuthHeader.Load())
		})
	}
}

func TestGetArtifactVersions(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	created := time.Now().UTC().Truncate(time.Second)
	imageAt := func(at time.Time) v1.Image {
		t.Helper()
		img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{
			Created: v1.Time{Time: at}, OS: "linux", Architecture: "amd64",
		})
		require.NoError(t, err)
		return img
	}
	img := imageAt(created)
	other := imageAt(created.Add(-time.Hour))
	old := imageAt(created.AddDate(-1, 0, 0))
	idx := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{
		Add:        img,
		Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}},
	})

	for _, entry := range []struct {
		img  v1.Image
		tags []string
	}{
		{img, []string{"latest", "stable", "sha256-test.sig"}},
		{other, []string{"beta"}},
		{old, []string{"old", "old-stable"}},
	} {
		for _, tag := range entry.tags {
			ref, err := name.NewTag(host + "/myimage:" + tag)
			require.NoError(t, err)
			require.NoError(t, remote.Write(ref, entry.img))
		}
	}
	for _, tag := range []string{"multi-latest", "multi-stable"} {
		ref, err := name.NewTag(host + "/myimage:" + tag)
		require.NoError(t, err)
		require.NoError(t, remote.WriteIndex(ref, idx))
	}
	imgDigest, err := img.Digest()
	require.NoError(t, err)
	otherDigest, err := other.Digest()
	require.NoError(t, err)
	idxDigest, err := idx.Digest()
	require.NoError(t, err)
	require.NotEqual(t, imgDigest, idxDigest)

	imageVersion := &minderv1.ArtifactVersion{
		Sha: imgDigest.String(), Tags: []string{"latest", "stable"}, CreatedAt: timestamppb.New(created),
	}
	otherVersion := &minderv1.ArtifactVersion{
		Sha: otherDigest.String(), Tags: []string{"beta"}, CreatedAt: timestamppb.New(created.Add(-time.Hour)),
	}
	indexVersion := &minderv1.ArtifactVersion{
		Sha: idxDigest.String(), Tags: []string{"multi-latest", "multi-stable"}, CreatedAt: timestamppb.New(created),
	}
	o := New(nil, host, host)

	for _, tt := range []struct {
		name  string
		tags  []string
		regex string
		want  []*minderv1.ArtifactVersion
	}{
		{name: "all tags on one digest", tags: []string{"latest", "stable"}, want: []*minderv1.ArtifactVersion{imageVersion}},
		{name: "tags on different digests do not match", tags: []string{"latest", "beta"}},
		{name: "single tag returns all version tags", tags: []string{"stable"}, want: []*minderv1.ArtifactVersion{imageVersion}},
		{name: "regex matches any version tag", regex: "^stable$", want: []*minderv1.ArtifactVersion{imageVersion}},
		{name: "no filter returns unique versions in tag order", want: []*minderv1.ArtifactVersion{otherVersion, imageVersion, indexVersion}},
		{name: "old images remain excluded", tags: []string{"old", "old-stable"}},
		{name: "digest tags remain excluded", tags: []string{"sha256-test.sig"}},
		{name: "index retains top-level digest", tags: []string{"multi-latest", "multi-stable"}, want: []*minderv1.ArtifactVersion{indexVersion}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			filter, err := artif.BuildFilter(tt.tags, tt.regex, artif.MatchAllTags)
			require.NoError(t, err)
			got, err := o.GetArtifactVersions(context.Background(), &minderv1.Artifact{Name: "myimage"}, filter)
			require.NoError(t, err)
			require.Len(t, got, len(tt.want))
			for i, want := range tt.want {
				assert.Equal(t, want, got[i])
			}
		})
	}
}

func TestGetArtifactVersions_GroupEdges(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		alias     string
		failOnGet int32
		status    int
		wantTags  []string
		wantErr   bool
	}{
		{name: "signature alias excludes its whole group", alias: "v2.sig"},
		{name: "deleted alias preserves remaining group", alias: "v2", failOnGet: 1,
			status: http.StatusNotFound, wantTags: []string{"v1", "v3"}},
		// Each tag is fetched once, so a non-404 failure on that fetch must
		// propagate rather than return the rest of the group.
		{name: "forbidden alias propagates", alias: "v2", failOnGet: 1,
			status: http.StatusForbidden, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
			var gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/manifests/"+tt.alias) {
					if n := gets.Add(1); tt.failOnGet > 0 && n >= tt.failOnGet {
						w.WriteHeader(tt.status)
						return
					}
				}
				reg.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			host := strings.TrimPrefix(srv.URL, "http://")
			img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{
				Created: v1.Time{Time: time.Now().UTC()}, OS: "linux", Architecture: "amd64",
			})
			require.NoError(t, err)
			for _, tag := range []string{"v1", tt.alias, "v3"} {
				ref, err := name.NewTag(host + "/myimage:" + tag)
				require.NoError(t, err)
				require.NoError(t, remote.Write(ref, img))
			}
			filter, err := artif.BuildFilter(nil, "", artif.MatchAllTags)
			require.NoError(t, err)
			got, err := New(nil, host, host).GetArtifactVersions(
				context.Background(), &minderv1.Artifact{Name: "myimage"}, filter)
			if tt.wantErr {
				require.ErrorContains(t, err, "failed to get descriptor for tag "+tt.alias)
				assert.Nil(t, got, "do not return a partial group after a fetch failure")
			} else {
				require.NoError(t, err)
				if tt.wantTags == nil {
					assert.Empty(t, got)
				} else {
					require.Len(t, got, 1)
					assert.Equal(t, tt.wantTags, got[0].Tags)
					digest, err := img.Digest()
					require.NoError(t, err)
					assert.Equal(t, digest.String(), got[0].Sha)
				}
			}
			assert.GreaterOrEqual(t, gets.Load(), tt.failOnGet)
		})
	}
}

func TestGetArtifactVersions_IndexWithNoAMD64Variant(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	arm64img, err := random.Image(256, 1)
	require.NoError(t, err)

	idx := mutate.AppendManifests(
		mutate.Annotations(empty.Index, map[string]string{
			imgspecv1.AnnotationCreated: time.Now().UTC().Format(time.RFC3339),
		}).(v1.ImageIndex),
		mutate.IndexAddendum{
			Add: arm64img,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm64"},
			},
		},
	)

	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, idx))

	desc, err := remote.Get(ref)
	require.NoError(t, err)
	wantDigest := desc.Digest.String()

	o := New(nil, host, path.Join(host, "testns"))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, wantDigest, versions[0].Sha)
}

func TestGetArtifactVersions_IndexWithoutAnnotationUsesFirstChild(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	arm64img, err := random.Image(256, 1)
	require.NoError(t, err)

	expectedTime := time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC)
	arm64img, err = mutate.ConfigFile(arm64img, &v1.ConfigFile{
		Created:      v1.Time{Time: expectedTime},
		OS:           "linux",
		Architecture: "arm64",
	})
	require.NoError(t, err)

	idx := mutate.AppendManifests(
		empty.Index,
		mutate.IndexAddendum{
			Add: arm64img,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm64"},
			},
		},
	)

	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, idx))

	o := New(nil, host, path.Join(host, "testns"))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, expectedTime, versions[0].CreatedAt.AsTime())
}

func TestGetArtifactVersions_IndexUsesFirstValidChildTimestamp(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	olderTime := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	newerTime := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)

	arm64img, err := random.Image(256, 1)
	require.NoError(t, err)
	arm64img, err = mutate.ConfigFile(arm64img, &v1.ConfigFile{
		Created:      v1.Time{Time: olderTime},
		OS:           "linux",
		Architecture: "arm64",
	})
	require.NoError(t, err)

	arm32img, err := random.Image(256, 1)
	require.NoError(t, err)
	arm32img, err = mutate.ConfigFile(arm32img, &v1.ConfigFile{
		Created:      v1.Time{Time: newerTime},
		OS:           "linux",
		Architecture: "arm",
	})
	require.NoError(t, err)

	idx := mutate.AppendManifests(
		empty.Index,
		mutate.IndexAddendum{
			Add: arm64img,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm64"},
			},
		},
		mutate.IndexAddendum{
			Add: arm32img,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm"},
			},
		},
	)

	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, idx))

	o := New(nil, host, path.Join(host, "testns"))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, olderTime, versions[0].CreatedAt.AsTime())
}

func TestGetArtifactVersions_IndexFirstChildSkippedIfNoTimestamp(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	// First child has zero timestamp
	noTimeImg, err := random.Image(256, 1)
	require.NoError(t, err)
	noTimeImg, err = mutate.ConfigFile(noTimeImg, &v1.ConfigFile{
		OS:           "linux",
		Architecture: "arm64",
	})
	require.NoError(t, err)

	// Second child has a valid timestamp
	expectedTime := time.Date(2024, 3, 10, 0, 0, 0, 0, time.UTC)
	validTimeImg, err := random.Image(256, 1)
	require.NoError(t, err)
	validTimeImg, err = mutate.ConfigFile(validTimeImg, &v1.ConfigFile{
		Created:      v1.Time{Time: expectedTime},
		OS:           "linux",
		Architecture: "amd64",
	})
	require.NoError(t, err)

	idx := mutate.AppendManifests(
		empty.Index,
		mutate.IndexAddendum{
			Add: noTimeImg,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm64"},
			},
		},
		mutate.IndexAddendum{
			Add: validTimeImg,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "amd64"},
			},
		},
	)

	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, idx))

	o := New(nil, host, path.Join(host, "testns"))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, expectedTime, versions[0].CreatedAt.AsTime())
}

func TestGetArtifactVersions_IndexNoChildHasTimestamp(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	// Both children have zero timestamps
	img1, err := random.Image(256, 1)
	require.NoError(t, err)
	img1, err = mutate.ConfigFile(img1, &v1.ConfigFile{
		OS:           "linux",
		Architecture: "arm64",
	})
	require.NoError(t, err)

	img2, err := random.Image(256, 1)
	require.NoError(t, err)
	img2, err = mutate.ConfigFile(img2, &v1.ConfigFile{
		OS:           "linux",
		Architecture: "amd64",
	})
	require.NoError(t, err)

	idx := mutate.AppendManifests(
		empty.Index,
		mutate.IndexAddendum{
			Add: img1,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm64"},
			},
		},
		mutate.IndexAddendum{
			Add: img2,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "amd64"},
			},
		},
	)

	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, idx))

	o := New(nil, host, path.Join(host, "testns"))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	// Should not error — returns zero time gracefully
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.True(t, versions[0].CreatedAt.AsTime().IsZero())
}

func TestGetArtifactVersions_IndexUsesChildManifestAnnotation(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	expectedTime := time.Date(2024, 5, 10, 0, 0, 0, 0, time.UTC)

	arm64img, err := random.Image(256, 1)
	require.NoError(t, err)

	idx := mutate.AppendManifests(
		empty.Index,
		mutate.IndexAddendum{
			Add: arm64img,
			Descriptor: v1.Descriptor{
				Platform: &v1.Platform{OS: "linux", Architecture: "arm64"},
				Annotations: map[string]string{
					imgspecv1.AnnotationCreated: expectedTime.UTC().Format(time.RFC3339),
				},
			},
		},
	)

	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, idx))

	o := New(nil, host, path.Join(host, "testns"))
	artifact := &minderv1.Artifact{Name: "myimage"}

	versions, err := o.GetArtifactVersions(context.Background(), artifact, &alwaysIncludeFilter{})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, expectedTime, versions[0].CreatedAt.AsTime())
}

// newReferrerRegistry starts a test registry holding namespace/myimage:latest
// and one referrer of artifactType attached to it. It returns the registry
// host, a counter of referrers API requests it served, and the digest of the
// referrer, so a test can tell which registry answered.
func newReferrerRegistry(t *testing.T, namespace, artifactType string) (string, *atomic.Int32, v1.Hash) {
	t.Helper()
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(true))
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/referrers/") {
			hits.Add(1)
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	repo := fmt.Sprintf("%s/%s/myimage", host, namespace)

	img, err := random.Image(256, 1)
	require.NoError(t, err)
	tagRef, err := name.NewTag(repo + ":latest")
	require.NoError(t, err)
	require.NoError(t, remote.Write(tagRef, img))

	imgDigest, err := img.Digest()
	require.NoError(t, err)
	imgSize, err := img.Size()
	require.NoError(t, err)
	imgMediaType, err := img.MediaType()
	require.NoError(t, err)

	base := mutate.ConfigMediaType(mutate.MediaType(empty.Image, types.OCIManifestSchema1), types.MediaType(artifactType))
	referrer, ok := mutate.Subject(base, v1.Descriptor{
		MediaType: imgMediaType, Digest: imgDigest, Size: imgSize,
	}).(v1.Image)
	require.True(t, ok)
	referrerDigest, err := referrer.Digest()
	require.NoError(t, err)
	referrerRef, err := name.NewDigest(fmt.Sprintf("%s@%s", repo, referrerDigest))
	require.NoError(t, err)
	require.NoError(t, remote.Write(referrerRef, referrer))

	return host, hits, referrerDigest
}

// TestGetReferrer_UsesRefHost checks that GetReferrer queries the registry the
// reference points at, and not docker.io, for both GHCR-style and
// Docker-Hub-style repository names.
func TestGetReferrer_UsesRefHost(t *testing.T) {
	t.Parallel()

	const artifactType = "application/vnd.dev.sigstore.bundle.v0.3+json"

	// Each subtest builds its own registries, so hit counters are not shared
	// and the subtests can run in parallel.
	for _, tt := range []struct {
		name           string
		namespace      string
		otherNamespace string
	}{
		{name: "GHCR-style repo name", namespace: "myorg", otherNamespace: "library"},
		{name: "Docker-Hub-style repo name", namespace: "library", otherNamespace: "myorg"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			host, ownHits, wantReferrer := newReferrerRegistry(t, tt.namespace, artifactType)
			otherHost, otherHits, otherReferrer := newReferrerRegistry(t, tt.otherNamespace, artifactType)
			require.NotEqual(t, host, otherHost)
			require.NotEqual(t, wantReferrer, otherReferrer)
			// Setup itself makes referrers requests, so compare against a baseline.
			ownBefore, otherBefore := ownHits.Load(), otherHits.Load()

			o := New(nil, host, path.Join(host, tt.namespace))
			got, err := o.GetReferrer(context.Background(), "myimage", "latest", artifactType)
			require.NoError(t, err)

			idx, ok := got.(v1.ImageIndex)
			require.True(t, ok, "GetReferrer returned %T, want v1.ImageIndex", got)
			man, err := idx.IndexManifest()
			require.NoError(t, err)
			require.Len(t, man.Manifests, 1)
			assert.Equal(t, wantReferrer, man.Manifests[0].Digest)

			assert.Greater(t, ownHits.Load(), ownBefore, "referrers request should reach %s", host)
			assert.Equal(t, otherBefore, otherHits.Load(), "referrers request should not reach the other registry")
		})
	}
}

func TestGetArtifactVersion(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	created := time.Now().UTC().Truncate(time.Second)

	img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{
		Created: v1.Time{Time: created}, OS: "linux", Architecture: "amd64",
	})
	require.NoError(t, err)
	idx := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{
		Add:        img,
		Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}},
	})

	// "v1" and "stable" share a digest; the result still carries only the requested tag.
	for _, tag := range []string{"v1", "stable"} {
		ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:%s", host, tag))
		require.NoError(t, err)
		require.NoError(t, remote.Write(ref, img))
	}
	multiRef, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:multi", host))
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(multiRef, idx))

	imgDigest, err := img.Digest()
	require.NoError(t, err)
	idxDigest, err := idx.Digest()
	require.NoError(t, err)

	o := New(nil, host, path.Join(host, "testns"))

	for _, tt := range []struct {
		name string
		tag  string
		want *minderv1.ArtifactVersion
	}{
		{name: "single-platform image", tag: "v1", want: &minderv1.ArtifactVersion{
			Tags: []string{"v1"}, Sha: imgDigest.String(), CreatedAt: timestamppb.New(created)}},
		{name: "index uses top-level digest", tag: "multi", want: &minderv1.ArtifactVersion{
			Tags: []string{"multi"}, Sha: idxDigest.String(), CreatedAt: timestamppb.New(created)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := o.GetArtifactVersion(context.Background(), "myimage", tt.tag)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("missing tag is not found", func(t *testing.T) {
		t.Parallel()
		_, err := o.GetArtifactVersion(context.Background(), "myimage", "nope")
		require.Error(t, err)
		assert.ErrorIs(t, err, provifv1.ErrArtifactTagNotFound)
	})
}

func TestGetArtifactVersion_TagMovesBetweenCalls(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	ref, err := name.NewTag(fmt.Sprintf("%s/testns/myimage:latest", host))
	require.NoError(t, err)
	o := New(nil, host, path.Join(host, "testns"))

	// The digest is resolved at call time, not cached from an earlier lookup.
	for range 2 {
		img, err := random.Image(256, 1)
		require.NoError(t, err)
		require.NoError(t, remote.Write(ref, img))
		want, err := img.Digest()
		require.NoError(t, err)

		got, err := o.GetArtifactVersion(context.Background(), "myimage", "latest")
		require.NoError(t, err)
		assert.Equal(t, want.String(), got.GetSha())
	}
}

func TestGetAuthenticator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cred    provifv1.Credential
		want    authn.Authenticator
		wantErr bool
	}{
		{name: "nil returns anonymous", want: authn.Anonymous},
		{
			name: "basic auth returns basic authenticator",
			cred: credentials.NewBasicAuthCredential("octocat", "s3cr3t"),
			want: &authn.Basic{Username: "octocat", Password: "s3cr3t"},
		},
		{
			name: "oauth2 returns bearer authenticator",
			cred: credentials.NewOAuth2TokenCredential("tok-123"),
			want: &authn.Bearer{Token: "tok-123"},
		},
		{name: "unsupported credential returns error", cred: credentials.NewEmptyCredential(), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := New(tt.cred, "registry.example.com", "registry.example.com/ns").GetAuthenticator()
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
