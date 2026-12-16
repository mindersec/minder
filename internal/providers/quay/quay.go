// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package quay provides a client for interacting with Quay.io
package quay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"

	"golang.org/x/oauth2"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/oci"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// Quay is the string that represents the Quay provider
const Quay = "quay"

const (
	quayioBaseURL      = "quay.io"
	maxListImagesPages = 100
)

// Implements is the list of provider types that the Quay provider implements
var Implements = []db.ProviderType{
	db.ProviderTypeImageLister,
	db.ProviderTypeOci,
}

// AuthorizationFlows is the list of authorization flows that the Quay provider supports
var AuthorizationFlows = []db.AuthorizationFlow{
	db.AuthorizationFlowUserInput,
}

// quayImageLister is the struct that contains the Quay specific operations
type quayImageLister struct {
	*oci.OCI
	cred      provifv1.OAuth2TokenCredential
	cli       *http.Client
	namespace string
	target    *url.URL
	cfg       *minderv1.QuayProviderConfig
}

// Ensure that the Quay client implements the ImageLister interface
var _ provifv1.ImageLister = (*quayImageLister)(nil)

// Ensure that the Quay client implements the OCITagVersionProvider interface
var _ provifv1.OCITagVersionProvider = (*quayImageLister)(nil)

// New creates a new Quay client
func New(cred provifv1.OAuth2TokenCredential, cfg *minderv1.QuayProviderConfig) (*quayImageLister, error) {
	cli := oauth2.NewClient(context.Background(), cred.GetAsOAuth2TokenSource())

	u, err := url.Parse("https://quay.io/api/v1/repository")
	if err != nil {
		return nil, fmt.Errorf("error parsing base URL: %w", err)
	}

	ns := cfg.GetNamespace()
	q := u.Query()
	q.Set("namespace", ns)
	u.RawQuery = q.Encode()

	o := oci.New(cred, quayioBaseURL, path.Join(quayioBaseURL, cfg.GetNamespace()))
	return &quayImageLister{
		OCI:       o,
		namespace: ns,
		cred:      cred,
		cli:       cli,
		target:    u,
		cfg:       cfg,
	}, nil
}

type quayConfigWrapper struct {
	Quay *minderv1.QuayProviderConfig `json:"quay" yaml:"quay" mapstructure:"quay" validate:"required"`
}

// ParseV1Config parses the raw config into a QuayProviderConfig struct
//
// TODO: This should be moved to a common location
func ParseV1Config(rawCfg json.RawMessage) (*minderv1.QuayProviderConfig, error) {
	var w quayConfigWrapper
	if err := provifv1.ParseAndValidate(rawCfg, &w); err != nil {
		return nil, err
	}

	// Validate the config according to the protobuf validation rules.
	if err := w.Quay.Validate(); err != nil {
		return nil, fmt.Errorf("error validating Quay v1 provider config: %w", err)
	}

	return w.Quay, nil
}

// MarshalV1Config marshals the QuayProviderConfig struct into a raw config
func MarshalV1Config(rawCfg json.RawMessage) (json.RawMessage, error) {
	var w quayConfigWrapper
	if err := json.Unmarshal(rawCfg, &w); err != nil {
		return nil, err
	}

	err := w.Quay.Validate()
	if err != nil {
		return nil, fmt.Errorf("error validating provider config: %w", err)
	}

	return json.Marshal(w)
}

func (q *quayImageLister) GetNamespaceURL() string {
	return q.target.String()
}

// CanImplement returns true if the provider can implement the specified trait
func (*quayImageLister) CanImplement(trait minderv1.ProviderType) bool {
	return trait == minderv1.ProviderType_PROVIDER_TYPE_IMAGE_LISTER ||
		trait == minderv1.ProviderType_PROVIDER_TYPE_OCI
}

// ListImages lists the containers in the Quay namespace
func (q *quayImageLister) ListImages(ctx context.Context) ([]string, error) {
	var containers []string
	nextPage := ""
	seenTokens := make(map[string]struct{})

	for range maxListImagesPages {
		pageURL := *q.target
		if nextPage != "" {
			query := pageURL.Query()
			query.Set("next_page", nextPage)
			pageURL.RawQuery = query.Encode()
		}

		names, next, err := q.fetchImagePage(ctx, pageURL.String())
		if err != nil {
			return containers, err
		}
		containers = append(containers, names...)

		if next == "" {
			return containers, nil
		}

		if _, seen := seenTokens[next]; seen {
			return containers, fmt.Errorf("pagination did not advance: repeated next_page token %q", next)
		}
		seenTokens[next] = struct{}{}
		nextPage = next
	}

	return containers, fmt.Errorf("too many pages listing Quay repositories (limit %d)", maxListImagesPages)
}

func (q *quayImageLister) fetchImagePage(ctx context.Context, pageURL string) ([]string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := q.cli.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("error making request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, "", fmt.Errorf("unauthorized: %s", resp.Status)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, "", errors.New("not found")
		}
		return nil, "", fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	toParse := struct {
		Repositories []struct {
			Name string `json:"name"`
		} `json:"repositories"`
		NextPage string `json:"next_page"`
	}{}

	if err := json.NewDecoder(resp.Body).Decode(&toParse); err != nil {
		return nil, "", fmt.Errorf("error decoding response: %w", err)
	}

	names := make([]string, 0, len(toParse.Repositories))
	for _, r := range toParse.Repositories {
		names = append(names, r.Name)
	}

	return names, toParse.NextPage, nil
}

// FetchAllProperties implements the provider interface
func (q *quayImageLister) FetchAllProperties(
	ctx context.Context, getByProps *properties.Properties, entType minderv1.Entity, _ *properties.Properties,
) (*properties.Properties, error) {
	if !q.SupportsEntity(entType) {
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

	digest, err := q.GetDigest(ctx, repo, tag)
	if oci.IsNotFound(err) {
		return nil, fmt.Errorf("artifact %q not found: %w: %w", name, provifv1.ErrEntityNotFound, err)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to resolve digest for %q: %w", name, err)
	}

	return oci.NewArtifactProperties(name, q.namespace, q.GetRegistry(), digest)
}

// FetchProperty implements the provider interface
// TODO: Implement this
func (*quayImageLister) FetchProperty(
	_ context.Context, _ *properties.Properties, _ minderv1.Entity, _ string) (*properties.Property, error) {
	return nil, nil
}

// GetEntityName implements the provider interface
func (q *quayImageLister) GetEntityName(
	entType minderv1.Entity, props *properties.Properties,
) (string, error) {
	if !q.SupportsEntity(entType) {
		return "", fmt.Errorf("entity type %s not supported", entType)
	}

	return oci.ArtifactNameFromProperties(props)
}

// SupportsEntity implements the Provider interface
func (*quayImageLister) SupportsEntity(entType minderv1.Entity) bool {
	return entType == minderv1.Entity_ENTITY_ARTIFACTS
}

// CreationOptions implements the Provider interface
func (q *quayImageLister) CreationOptions(entType minderv1.Entity) *provifv1.EntityCreationOptions {
	if !q.SupportsEntity(entType) {
		return nil
	}

	return &provifv1.EntityCreationOptions{
		RegisterWithProvider:       false,
		PublishReconciliationEvent: false,
	}
}

// RegisterEntity implements the Provider interface
func (q *quayImageLister) RegisterEntity(
	_ context.Context, entType minderv1.Entity, props *properties.Properties,
) (*properties.Properties, error) {
	if !q.SupportsEntity(entType) {
		return nil, provifv1.ErrUnsupportedEntity
	}
	// we don't need to do any explicit registration
	// TODO: create a repository notification so push events create artifact entities
	// automatically:
	// https://docs.quay.io/api/swagger/#!/repositorynotification/createRepoNotification
	// Once implemented, CreationOptions must set RegisterWithProvider and PublishReconciliationEvent to true.
	return props, nil
}

// DeregisterEntity implements the Provider interface
func (*quayImageLister) DeregisterEntity(
	_ context.Context, _ minderv1.Entity, _ *properties.Properties,
) error {
	// TODO: implement
	return nil
}

// PropertiesToProtoMessage implements the Provider interface
func (q *quayImageLister) PropertiesToProtoMessage(
	entType minderv1.Entity, props *properties.Properties) (protoreflect.ProtoMessage, error) {
	if !q.SupportsEntity(entType) {
		return nil, provifv1.ErrUnsupportedEntity
	}

	// Avoid returning a typed nil as a non-nil interface.
	art, err := oci.ArtifactV1FromProperties(props, q.namespace)
	if err != nil {
		return nil, err
	}
	return art, nil
}
