// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package v1 for providers provides the public interfaces for the providers
// implemented by minder. The providers are the sources of the data
// that is used by the rules.
package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-playground/validator/v10"
	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-github/v63/github"
	"google.golang.org/protobuf/reflect/protoreflect"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
)

// V1 is the version of the providers interface
const (
	V1 = "v1"
)

// ErrEntityNotFound is the error returned when an entity is not found
var ErrEntityNotFound = errors.New("entity not found")

// ErrEntityGone is returned when a provider knows an entity has been
// permanently removed upstream, as opposed to an ambiguous not-found that
// might also reflect lost access. It wraps ErrEntityNotFound so callers that
// only check for not-found continue to match it.
var ErrEntityGone = fmt.Errorf("entity gone: %w", ErrEntityNotFound)

// ErrUnsupportedEntity is used when a provider is asked to register an
// entity type which it does not recognize.
var ErrUnsupportedEntity = errors.New("entity not supported by provider")

// ErrArtifactTagNotFound is returned (wrapped) by OCITagVersionProvider's
// GetArtifactVersion when the requested tag doesn't exist in the registry,
// for example because it was deleted after the entity was registered.
var ErrArtifactTagNotFound = errors.New("artifact tag not found")

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

// EntityCreationOptions defines default behavior for entity creation
type EntityCreationOptions struct {
	// Whether to call RegisterEntity (e.g., create webhooks for repositories)
	RegisterWithProvider bool

	// Whether to publish reconciliation events (trigger policy evaluation)
	PublishReconciliationEvent bool
}

// Provider is the general interface for all providers
type Provider interface {
	// CreationOptions returns default options for creating entities of the given type.
	// Returns nil if the entity type is not supported by this provider.
	// These options define whether the provider should register the entity (e.g., create webhooks)
	// and whether reconciliation events should be published for policy evaluation.
	CreationOptions(entType minderv1.Entity) *EntityCreationOptions
	// FetchAllProperties fetches all properties for the given entity
	FetchAllProperties(
		ctx context.Context, getByProps *properties.Properties, entType minderv1.Entity, cachedProps *properties.Properties,
	) (*properties.Properties, error)
	// GetEntityName forms an entity name from the given properties
	// The name is used to identify the entity within minder and is how
	// it will be stored in the database.
	GetEntityName(entType minderv1.Entity, props *properties.Properties) (string, error)

	// SupportsEntity returns true if the provider supports the given entity type
	SupportsEntity(entType minderv1.Entity) bool

	// ProviderClassInfo returns metadata for this provider's class.
	ProviderClassInfo() *minderv1.ProviderClassInfo

	// RegisterEntity ensures that the service provider has the necessary information
	// to know that the entity is handled by Minder. This could be creating a webhook
	// for a particular repository or artifact, tagging a resource in some way, or
	// even a no-op.
	//
	// If the provider is able to register the entity, it should return the full set
	// of properties (including ones fetched from the provider backend) and a `nil`
	// error.  If the entity is not supported by the current provider, the provider
	// MUST return a nil properties set and an UnsupportedEntity error (or a wrapped
	// version thereof).  If the entity is supported but the registration fails for
	// for some reason, the original properties and the failure error should be returned.
	//
	// Note that the provider might choose to update the properties of the entity
	// adding the information about the registration. e.g. The webhook ID and URL.
	RegisterEntity(ctx context.Context, entType minderv1.Entity, props *properties.Properties) (*properties.Properties, error)

	// DeregisterEntity rolls back the registration of the entity. This could be deleting
	// a webhook for a particular repository or artifact. Note that this assumes a pre-registered
	// entity and thus requires the entity to have been registered before. Therefore, you should
	// either call this after RegisterEntity or after a FetchAllProperties call on an already
	// registered entity.
	//
	// When implementing, try to make this idempotent. That is, if the entity is already deregistered,
	// (e.g. a webhook is already deleted), then this should not return an error.
	DeregisterEntity(ctx context.Context, entType minderv1.Entity, props *properties.Properties) error

	// PropertiesToProtoMessage is the interface for converting properties to an entity-typed
	// proto message (e.g. Repository, Artifact, etc.).  Different providers may use different
	// property names for entity fields that are in the entity-specific message (e.g.
	// github/pull_number vs gitlab/merge_request_number, or github/repo_owner +
	// github/repo_name vs gitlab/namespace + gitlab/project_name). We hope this is a
	// transitional state until we can get rid of the typed proto messages in EntityInfoWrapper
	// and the engine, but for now, each provider may have a custom mapping here for each
	// supported message type.
	PropertiesToProtoMessage(entType minderv1.Entity, props *properties.Properties) (protoreflect.ProtoMessage, error)

	// CanImplement returns true if the provider implements the given trait.
	CanImplement(trait minderv1.ProviderType) bool
}

// Git is the interface for git providers
type Git interface {
	Provider

	// Clone clones a git repository.  This provides a full git Repository
	// which can be used to create new commits, etc.
	Clone(ctx context.Context, url string, branch string) (*git.Repository, error)
}

// REST is the trait interface for interacting with an REST API.
type REST interface {
	Provider

	// GetBaseURL returns the base URL for the REST API.
	GetBaseURL() string

	// NewRequest creates an HTTP request.
	NewRequest(method, url string, body any) (*http.Request, error)

	// Do executes an HTTP request.
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

// RepoLister is the interface for listing repositories
type RepoLister interface {
	Provider

	ListAllRepositories(context.Context) ([]*minderv1.Repository, error)
}

var (
	// ArtifactTypeContainerRetentionPeriod represents the retention period for container artifacts
	//
	// Deprecated: this is computed once when the process starts, so it falls
	// further behind the longer the process runs. Use
	// ArtifactContainerRetentionCutoff instead.
	ArtifactTypeContainerRetentionPeriod = time.Now().AddDate(0, -6, 0)
)

// ArtifactContainerRetentionCutoff returns the creation time before which
// container artifact versions are outside the six-month retention period.
// It is computed from the current time on every call.
func ArtifactContainerRetentionCutoff() time.Time {
	return time.Now().AddDate(0, -6, 0)
}

// GetArtifactVersionsFilter is the options to filter GetArtifactVersions
type GetArtifactVersionsFilter interface {
	// IsSkippable determines if an artifact should be skipped
	IsSkippable(createdAt time.Time, tags []string) error
}

// ArtifactProvider is the interface for artifact providers. This will
// contain methods for interacting with artifacts.
type ArtifactProvider interface {
	// GetArtifactVersions returns the versions of the given artifact.
	GetArtifactVersions(ctx context.Context, artifact *minderv1.Artifact,
		filter GetArtifactVersionsFilter) ([]*minderv1.ArtifactVersion, error)
}

// CommitStatusState represents the state of a commit status check
type CommitStatusState string

const (
	// CommitStatusSuccess marks a commit status as success
	CommitStatusSuccess CommitStatusState = "success"
	// CommitStatusFailure marks a commit status as failure
	CommitStatusFailure CommitStatusState = "failure"
	// CommitStatusError marks a commit status as error
	CommitStatusError CommitStatusState = "error"
	// CommitStatusPending marks a commit status as pending
	CommitStatusPending CommitStatusState = "pending"
)

// CommitStatusPublisher is the interface for providers that can publish commit statuses
type CommitStatusPublisher interface {
	Provider
	// SetCommitStatus creates or updates a commit status.
	//
	// This mirrors the GitHub API, and should be common across other Git Forge
	// providers.
	SetCommitStatus(ctx context.Context, owner, repo, ref string, status *github.RepoStatus) (*github.RepoStatus, error)
}

// ReviewPublisher is the interface for providers that can publish PR reviews
type ReviewPublisher interface {
	Provider
	// CreateReview creates a review on the given pull request
	CreateReview(
		ctx context.Context, owner, repo string, prNumber int, req *github.PullRequestReviewRequest,
	) (*github.PullRequestReview, error)
	// UpdateReview updates an existing review on the given pull request
	UpdateReview(
		ctx context.Context, owner, repo string, prNumber int, reviewID int64, body string,
	) (*github.PullRequestReview, error)
	// ListReviews lists reviews on the given pull request
	ListReviews(ctx context.Context, owner, repo string, prNumber int, opt *github.ListOptions) ([]*github.PullRequestReview, error)
	// DismissReview dismisses an existing review on the given pull request
	DismissReview(ctx context.Context, owner, repo string, prNumber int, reviewID int64,
		req *github.PullRequestReviewDismissalRequest) (*github.PullRequestReview, error)
	// GetPullRequest gets a pull request
	GetPullRequest(ctx context.Context, owner, repo string, prNumber int) (*github.PullRequest, error)
	// CreateIssueComment creates a comment on a pull request or an issue
	CreateIssueComment(ctx context.Context, owner, repo string, number int, comment string) (*github.IssueComment, error)
}

// IssuePublisher is the interface for providers that can publish issues.
type IssuePublisher interface {
	Provider

	// CreateIssue creates an issue in the given repository.
	CreateIssue(
		ctx context.Context,
		owner, repo string,
		title string,
		body string,
		labels []string,
		assignees []string,
	) (*github.Issue, error)

	// GetIssue gets an issue from the given repository
	GetIssue(
		ctx context.Context,
		owner, repo string,
		number int,
	) (*github.Issue, error)

	// CloseIssue closes an existing issue. If comment is non-empty,
	// it is posted on the issue before closing it.
	CloseIssue(
		ctx context.Context,
		owner, repo string,
		number int,
		comment string,
	) (*github.Issue, error)

	// ReopenIssue reopens an existing issue
	ReopenIssue(
		ctx context.Context,
		owner, repo string,
		number int,
	) (*github.Issue, error)
}

// GitHub is the interface for interacting with the GitHub REST API
// Add methods here for interacting with the GitHub Rest API
type GitHub interface {
	Provider
	RepoLister
	REST
	Git
	ImageLister
	ArtifactProvider

	GetCredential() GitHubCredential
	// GetContainerAuthenticator returns the authenticator for GHCR requests
	// made on behalf of owner. It is anonymous when the provider's credential
	// can't authenticate to GHCR (e.g. a GitHub App installation token).
	GetContainerAuthenticator(owner string) authn.Authenticator
	GetRepository(context.Context, string, string) (*github.Repository, error)
	GetBranchProtection(context.Context, string, string, string) (*github.Protection, error)
	UpdateBranchProtection(context.Context, string, string, string, *github.ProtectionRequest) error
	ListPackagesByRepository(context.Context, string, string, int64, int, int) ([]*github.Package, error)
	GetPackageByName(context.Context, string, string, string) (*github.Package, error)
	GetPackageVersionById(context.Context, string, string, string, int64) (*github.PackageVersion, error)
	GetPullRequest(context.Context, string, string, int) (*github.PullRequest, error)
	CreateReview(context.Context, string, string, int, *github.PullRequestReviewRequest) (*github.PullRequestReview, error)
	UpdateReview(context.Context, string, string, int, int64, string) (*github.PullRequestReview, error)
	ListReviews(context.Context, string, string, int, *github.ListOptions) ([]*github.PullRequestReview, error)
	DismissReview(context.Context, string, string, int, int64,
		*github.PullRequestReviewDismissalRequest) (*github.PullRequestReview, error)
	SetCommitStatus(context.Context, string, string, string, *github.RepoStatus) (*github.RepoStatus, error)
	ListFiles(ctx context.Context, owner string, repo string, prNumber int,
		perPage int, pageNumber int) ([]*github.CommitFile, *github.Response, error)
	IsOrg() bool
	ListHooks(ctx context.Context, owner, repo string) ([]*github.Hook, error)
	DeleteHook(ctx context.Context, owner, repo string, id int64) error
	EditHook(ctx context.Context, owner, repo string, id int64, hook *github.Hook) (*github.Hook, error)
	CreateHook(ctx context.Context, owner, repo string, hook *github.Hook) (*github.Hook, error)
	CreateSecurityAdvisory(ctx context.Context, owner, repo, severity, summary, description string,
		v []*github.AdvisoryVulnerability) (string, error)
	CloseSecurityAdvisory(ctx context.Context, owner, repo, id string) error
	CreatePullRequest(ctx context.Context, owner, repo, title, body, head, base string) (*github.PullRequest, error)
	ClosePullRequest(ctx context.Context, owner, repo string, number int) (*github.PullRequest, error)
	ListPullRequests(ctx context.Context, owner, repo string, opt *github.PullRequestListOptions) ([]*github.PullRequest, error)
	CreateIssue(ctx context.Context, owner, repo string, title string, body string, labels []string,
		assignees []string) (*github.Issue, error)
	GetIssue(ctx context.Context, owner, repo string, number int) (*github.Issue, error)
	CloseIssue(ctx context.Context, owner, repo string, number int, comment string) (*github.Issue, error)
	ReopenIssue(ctx context.Context, owner, repo string, number int) (*github.Issue, error)
	GetUserId(ctx context.Context) (int64, error)
	GetName(ctx context.Context) (string, error)
	GetLogin(ctx context.Context) (string, error)
	GetPrimaryEmail(ctx context.Context) (string, error)
	CreateIssueComment(ctx context.Context, owner, repo string, number int, comment string) (*github.IssueComment, error)
	ListIssueComments(ctx context.Context, owner, repo string, number int,
		opts *github.IssueListCommentsOptions,
	) ([]*github.IssueComment, error)
	UpdateIssueComment(ctx context.Context, owner, repo string, number int64, comment string) error
	AddAuthToPushOptions(ctx context.Context, options *git.PushOptions) error
	StartCheckRun(context.Context, string, string, *github.CreateCheckRunOptions) (*github.CheckRun, error)
	UpdateCheckRun(context.Context, string, string, int64, *github.UpdateCheckRunOptions) (*github.CheckRun, error)
}

// GitLab is the interface for interacting with the GitLab REST API
// Add methods here for interacting with the GitLab REST API
type GitLab interface {
	Provider
	RepoLister
	REST
	Git

	GetCredential() GitLabCredential
}

// ImageLister is the interface for listing images
type ImageLister interface {
	Provider

	// ListImages lists the images available for the provider
	ListImages(ctx context.Context) ([]string, error)

	// GetNamespaceURL returns the repository URL
	GetNamespaceURL() string
}

// RawManifest captures an OCI manifest or image index exactly as returned by
// the registry, without resolving a multi-platform index down to a single
// platform's manifest.
type RawManifest struct {
	v1.Descriptor
	Content []byte `json:"content"`
}

// OCI is the interface for interacting with OCI registries
type OCI interface {
	Provider
	ArtifactProvider

	// GetDigest returns the digest for the given tag of the given container in the given namespace
	// for the OCI provider.
	GetDigest(ctx context.Context, name, tag string) (string, error)

	// GetReferrer returns the referrer for the given tag of the given container in the given namespace
	// for the OCI provider. It returns the referrer as a golang struct given the OCI spec.
	// TODO - Define the referrer struct
	GetReferrer(ctx context.Context, name, tag, artifactType string) (any, error)

	// GetManifest returns the manifest for the given tag of the given container in the given namespace
	// for the OCI provider. It returns the manifest as a golang struct given the OCI spec.
	// TODO - Define the manifest struct
	GetManifest(ctx context.Context, name, tag string) (*v1.Manifest, error)

	// GetRegistry returns the registry name
	GetRegistry() string

	// GetAuthenticator returns the authenticator for the OCI provider
	GetAuthenticator() (authn.Authenticator, error)

	// GetRawManifest returns the manifest or image index exactly as
	// returned by the registry, keyed by digest. Unlike GetManifest, it
	// does not resolve a multi-platform index down to a single platform.
	GetRawManifest(ctx context.Context, name, digest string) (*RawManifest, error)
}

// OCITagVersionProvider is an OCI provider whose artifact entities are a
// single repo:tag (DockerHub, Quay). It can resolve one tag to its current
// version without listing the whole repository.
type OCITagVersionProvider interface {
	OCI

	// GetArtifactVersion returns the version the given tag currently points
	// to, with its digest and creation time resolved from the registry at
	// call time. The returned version carries only the given tag.
	// If the tag doesn't exist, it returns a nil version and an error
	// wrapping ErrArtifactTagNotFound; check it with errors.Is.
	GetArtifactVersion(ctx context.Context, name, tag string) (*minderv1.ArtifactVersion, error)

	// ArtifactTag returns the tag of a repo:tag artifact entity built by this
	// provider. It returns false when the artifact isn't a repo:tag entity
	// (e.g. one registered with an older identity), in which case callers
	// should fall back to the repository-wide versions.
	ArtifactTag(artifact *minderv1.Artifact) (string, bool)
}

// ParseAndValidate parses the given provider configuration and validates it.
func ParseAndValidate(rawConfig json.RawMessage, to any) error {
	if err := json.Unmarshal(rawConfig, to); err != nil {
		return fmt.Errorf("error parsing v1 provider config: %w", err)
	}

	validate := validator.New(validator.WithRequiredStructEnabled())
	if err := validate.Struct(to); err != nil {
		return fmt.Errorf("error validating v1 provider config: %w", err)
	}

	return nil
}

// providerTypeMap maps each ProviderType to the interface type that a provider
// must implement to support it.
var providerTypeMap = map[minderv1.ProviderType]reflect.Type{
	minderv1.ProviderType_PROVIDER_TYPE_GITHUB:       reflect.TypeOf((*GitHub)(nil)).Elem(),
	minderv1.ProviderType_PROVIDER_TYPE_GITLAB:       reflect.TypeOf((*GitLab)(nil)).Elem(),
	minderv1.ProviderType_PROVIDER_TYPE_REST:         reflect.TypeOf((*REST)(nil)).Elem(),
	minderv1.ProviderType_PROVIDER_TYPE_GIT:          reflect.TypeOf((*Git)(nil)).Elem(),
	minderv1.ProviderType_PROVIDER_TYPE_OCI:          reflect.TypeOf((*OCI)(nil)).Elem(),
	minderv1.ProviderType_PROVIDER_TYPE_REPO_LISTER:  reflect.TypeOf((*RepoLister)(nil)).Elem(),
	minderv1.ProviderType_PROVIDER_TYPE_IMAGE_LISTER: reflect.TypeOf((*ImageLister)(nil)).Elem(),
}

// ProviderTypesFromImpl returns the set of ProviderType values supported by the given
// Provider, determined by checking which interfaces it implements.
func ProviderTypesFromImpl(p Provider) []minderv1.ProviderType {
	t := reflect.TypeOf(p)
	out := make([]minderv1.ProviderType, 0, len(providerTypeMap))
	for ptype, iface := range providerTypeMap {
		if t.Implements(iface) {
			out = append(out, ptype)
		}
	}
	return out
}

// As is a type-cast function for Providers
func As[T Provider](provider Provider) (T, error) {
	result, ok := provider.(T)
	if !ok {
		return result, errors.New("provider type cast failed")
	}
	return result, nil
}
