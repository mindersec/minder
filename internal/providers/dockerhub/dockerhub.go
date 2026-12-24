// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package dockerhub provides a client for interacting with Docker Hub
package dockerhub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"

	"github.com/google/go-containerregistry/pkg/authn"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/oci"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// DockerHub is the string that represents the DockerHub provider
const DockerHub = "dockerhub"

const (
	dockerioBaseURL      = "docker.io"
	maxListImagesPages   = 100
	dockerHubMaxPageSize = "100"
)

// Implements is the list of provider types that the DockerHub provider implements
var Implements = []db.ProviderType{
	db.ProviderTypeImageLister,
	db.ProviderTypeOci,
}

// AuthorizationFlows is the list of authorization flows that the DockerHub provider supports
var AuthorizationFlows = []db.AuthorizationFlow{
	db.AuthorizationFlowUserInput,
}

// dockerHubImageLister is the struct that contains the Docker Hub specific operations
type dockerHubImageLister struct {
	*oci.OCI
	cred      provifv1.OAuth2TokenCredential
	cli       *http.Client
	namespace string
	target    *url.URL
	cfg       *minderv1.DockerHubProviderConfig
}

// Ensure that the Docker Hub client implements the ImageLister interface
var _ provifv1.ImageLister = (*dockerHubImageLister)(nil)

// Ensure that the Docker Hub client implements the OCITagVersionProvider interface
var _ provifv1.OCITagVersionProvider = (*dockerHubImageLister)(nil)

// New creates a new Docker Hub client
func New(cred provifv1.OAuth2TokenCredential, cfg *minderv1.DockerHubProviderConfig) (*dockerHubImageLister, error) {
	// The Docker Hub API needs a JWT exchanged for the personal access token;
	// the registry (GetAuthenticator) takes the token itself.
	cli := newHubClient(cred.GetAsOAuth2TokenSource(), cmp.Or(cfg.GetUsername(), cfg.GetNamespace()), hubAuthTokenURL)

	u, err := url.Parse("https://hub.docker.com/v2/repositories")
	if err != nil {
		return nil, fmt.Errorf("error parsing base URL: %w", err)
	}

	ns := cfg.GetNamespace()
	t := u.JoinPath(ns)

	o := oci.New(cred, dockerioBaseURL, path.Join(dockerioBaseURL, cfg.GetNamespace()))
	return &dockerHubImageLister{
		OCI:       o,
		namespace: ns,
		cred:      cred,
		cli:       cli,
		target:    t,
		cfg:       cfg,
	}, nil
}

type dhConfigWrapper struct {
	DockerHub *minderv1.DockerHubProviderConfig `json:"dockerhub" yaml:"dockerhub" mapstructure:"dockerhub" validate:"required"`
}

// ParseV1Config parses the raw config into a DockerHubProviderConfig struct
//
// TODO: This should be moved to a common location
func ParseV1Config(rawCfg json.RawMessage) (*minderv1.DockerHubProviderConfig, error) {
	var w dhConfigWrapper
	if err := provifv1.ParseAndValidate(rawCfg, &w); err != nil {
		return nil, err
	}

	// Validate the config according to the protobuf validation rules.
	if err := w.DockerHub.Validate(); err != nil {
		return nil, fmt.Errorf("error validating DockerHub v1 provider config: %w", err)
	}

	return w.DockerHub, nil
}

// MarshalV1Config marshals the DockerHubProviderConfig struct into a raw config
func MarshalV1Config(rawCfg json.RawMessage) (json.RawMessage, error) {
	var w dhConfigWrapper
	if err := json.Unmarshal(rawCfg, &w); err != nil {
		return nil, err
	}

	err := w.DockerHub.Validate()
	if err != nil {
		return nil, fmt.Errorf("error validating provider config: %w", err)
	}

	return json.Marshal(w)
}

func (d *dockerHubImageLister) GetNamespaceURL() string {
	return d.target.String()
}

// GetAuthenticator returns a Basic authenticator for the Docker Hub registry.
// It uses the configured username, or the namespace when no username is set.
func (d *dockerHubImageLister) GetAuthenticator() (authn.Authenticator, error) {
	if d.cred == nil {
		return authn.Anonymous, nil
	}

	tok, err := d.cred.GetAsOAuth2TokenSource().Token()
	if err != nil {
		return nil, fmt.Errorf("failed to get token: %w", err)
	}

	return &authn.Basic{Username: cmp.Or(d.cfg.GetUsername(), d.namespace), Password: tok.AccessToken}, nil
}

// CanImplement returns true if the provider can implement the specified trait
func (*dockerHubImageLister) CanImplement(trait minderv1.ProviderType) bool {
	return trait == minderv1.ProviderType_PROVIDER_TYPE_IMAGE_LISTER ||
		trait == minderv1.ProviderType_PROVIDER_TYPE_OCI
}

// ListImages lists the containers in the Docker Hub
func (d *dockerHubImageLister) ListImages(ctx context.Context) ([]string, error) {
	initialURL := *d.target
	query := initialURL.Query()
	if !query.Has("page_size") {
		query.Set("page_size", dockerHubMaxPageSize)
		initialURL.RawQuery = query.Encode()
	}

	nextURL := initialURL.String()
	seenURLs := map[string]struct{}{
		nextURL: {},
	}

	var containers []string
	for range maxListImagesPages {
		names, next, err := d.fetchImagePage(ctx, nextURL)
		if err != nil {
			return containers, err
		}
		containers = append(containers, names...)

		if next == "" {
			return containers, nil
		}

		u, err := url.Parse(next)
		if err != nil {
			return containers, fmt.Errorf("invalid next page URL: %w", err)
		}
		if u.Scheme != d.target.Scheme || u.Host != d.target.Host {
			return containers, fmt.Errorf("refusing to follow next page URL on unexpected host %q", u.Host)
		}

		resolvedNext := u.String()
		if _, seen := seenURLs[resolvedNext]; seen {
			return containers, fmt.Errorf("pagination did not advance: repeated next page URL %q", resolvedNext)
		}
		seenURLs[resolvedNext] = struct{}{}
		nextURL = resolvedNext
	}

	return containers, fmt.Errorf("too many pages listing Docker Hub repositories (limit %d)", maxListImagesPages)
}

func (d *dockerHubImageLister) fetchImagePage(ctx context.Context, pageURL string) ([]string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := d.cli.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("error making request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// TODO: handle rate-limiting (HTTP 429 / Retry-After) on Docker Hub API calls.
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, "", fmt.Errorf("unauthorized: %s", resp.Status)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, "", errors.New("not found")
		}
		if resp.StatusCode == http.StatusForbidden {
			return nil, "", fmt.Errorf("%s: the credential is not allowed to list repositories in namespace %q", resp.Status, d.namespace)
		}
		return nil, "", fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	toParse := struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
		Next string `json:"next"`
	}{}

	if err := json.NewDecoder(resp.Body).Decode(&toParse); err != nil {
		return nil, "", fmt.Errorf("error decoding response: %w", err)
	}

	names := make([]string, 0, len(toParse.Results))
	for _, r := range toParse.Results {
		names = append(names, r.Name)
	}

	return names, toParse.Next, nil
}

// FetchAllProperties implements the provider interface
func (d *dockerHubImageLister) FetchAllProperties(
	ctx context.Context, getByProps *properties.Properties, entType minderv1.Entity, _ *properties.Properties,
) (*properties.Properties, error) {
	if !d.SupportsEntity(entType) {
		return nil, provifv1.ErrUnsupportedEntity
	}

	name, err := oci.ArtifactNameFromProperties(getByProps)
	if err != nil {
		return nil, err
	}

	repo, tag, err := oci.ParseImageRef(name)
	if err != nil {
		return nil, err
	}

	digest, err := d.GetDigest(ctx, repo, tag)
	if oci.IsNotFound(err) {
		return nil, fmt.Errorf("artifact %q not found: %w: %w", name, provifv1.ErrEntityGone, err)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to resolve digest for %q: %w", name, err)
	}

	return oci.NewArtifactProperties(name, d.namespace, d.GetRegistry(), digest)
}

// FetchProperty implements the provider interface
// TODO: Implement this
func (*dockerHubImageLister) FetchProperty(
	_ context.Context, _ *properties.Properties, _ minderv1.Entity, _ string) (*properties.Property, error) {
	return nil, nil
}

// GetEntityName implements the provider interface
func (d *dockerHubImageLister) GetEntityName(
	entType minderv1.Entity, props *properties.Properties,
) (string, error) {
	if !d.SupportsEntity(entType) {
		return "", fmt.Errorf("entity type %s not supported", entType)
	}

	return oci.ArtifactNameFromProperties(props)
}

// SupportsEntity implements the Provider interface
func (*dockerHubImageLister) SupportsEntity(entType minderv1.Entity) bool {
	return entType == minderv1.Entity_ENTITY_ARTIFACTS
}

// CreationOptions implements the Provider interface
func (d *dockerHubImageLister) CreationOptions(entType minderv1.Entity) *provifv1.EntityCreationOptions {
	if !d.SupportsEntity(entType) {
		return nil
	}

	return &provifv1.EntityCreationOptions{
		RegisterWithProvider:       false,
		PublishReconciliationEvent: false,
	}
}

// RegisterEntity implements the Provider interface
func (d *dockerHubImageLister) RegisterEntity(
	_ context.Context, entType minderv1.Entity, props *properties.Properties,
) (*properties.Properties, error) {
	if !d.SupportsEntity(entType) {
		return nil, provifv1.ErrUnsupportedEntity
	}
	// we don't need to do any explicit registration
	// TODO: register a repository webhook so push events create artifact entities
	// automatically. DockerHub only documents manual setup:
	// https://docs.docker.com/docker-hub/repos/manage/webhooks/
	// Once implemented, CreationOptions must set RegisterWithProvider and PublishReconciliationEvent to true.
	return props, nil
}

// DeregisterEntity implements the Provider interface
func (*dockerHubImageLister) DeregisterEntity(
	_ context.Context, _ minderv1.Entity, _ *properties.Properties,
) error {
	// TODO: implement
	return nil
}

// PropertiesToProtoMessage implements the Provider interface
func (d *dockerHubImageLister) PropertiesToProtoMessage(
	entType minderv1.Entity, props *properties.Properties) (protoreflect.ProtoMessage, error) {
	if !d.SupportsEntity(entType) {
		return nil, provifv1.ErrUnsupportedEntity
	}

	// Avoid returning a typed nil as a non-nil interface.
	art, err := oci.ArtifactV1FromProperties(props, d.namespace)
	if err != nil {
		return nil, err
	}
	return art, nil
}
