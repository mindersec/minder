// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package github provides a client for interacting with the GitHub API
package github

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"syscall"
	"time"

	backoffv4 "github.com/cenkalti/backoff/v4"
	"github.com/go-git/go-git/v5"
	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-github/v94/github"
	"github.com/rs/zerolog"
	"golang.org/x/oauth2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/internal/db"
	gitclient "github.com/mindersec/minder/internal/providers/git"
	"github.com/mindersec/minder/internal/providers/github/ghcr"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/oci"
	"github.com/mindersec/minder/internal/providers/ratecache"
	"github.com/mindersec/minder/internal/verifier/sigstore/container"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	config "github.com/mindersec/minder/pkg/config/server"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

const (
	// ExpensiveRestCallTimeout is the timeout for expensive REST calls
	ExpensiveRestCallTimeout = 15 * time.Second
	// MaxRateLimitWait is the maximum time to wait for a rate limit to reset
	MaxRateLimitWait = 5 * time.Minute
	// MaxRateLimitRetries is the maximum number of retries for rate limit errors after waiting
	MaxRateLimitRetries = 1
	// DefaultRateLimitWaitTime is the default time to wait for a rate limit to reset
	DefaultRateLimitWaitTime = 1 * time.Minute

	githubBranchNotFoundMsg = "Branch not found"
)

var (
	// ErrNotFound denotes if the call returned a 404
	ErrNotFound = errors.New("not found")
	// ErrBranchNotFound denotes if the branch was not found
	ErrBranchNotFound = errors.New("branch not found")
	// ErrNoPackageListingClient denotes if there is no package listing client available
	ErrNoPackageListingClient = errors.New("no package listing client available")
	// ErroNoCheckPermissions is a fixed error returned when the credentialed
	// identity has not been authorized to use the checks API
	ErroNoCheckPermissions = errors.New("missing permissions: check")
	// ErrBranchNameEmpty is a fixed error returned when the branch name is empty
	ErrBranchNameEmpty = errors.New("branch name cannot be empty")
)

// GitHub is the struct that contains the shared GitHub client operations
type GitHub struct {
	client               *github.Client
	packageListingClient *github.Client
	cache                ratecache.RestClientCache
	delegate             Delegate
	providerClass        db.ProviderClass
	ghcrwrap             *ghcr.ImageLister
	ghcrOCI              *oci.OCI
	gitConfig            config.GitConfig
	webhookConfig        *config.WebhookConfig
	propertyFetchers     properties.GhPropertyFetcherFactory
}

// Ensure that the GitHub client implements the GitHub interface
var _ provifv1.GitHub = (*GitHub)(nil)

// Ensure that the GitHub client implements the CommitStatusPublisher interface
var _ provifv1.CommitStatusPublisher = (*GitHub)(nil)

// Ensure that the GitHub client implements the ReviewPublisher interface
var _ provifv1.ReviewPublisher = (*GitHub)(nil)

// Ensure that the Github client implements the IssuePublisher interface
var _ provifv1.IssuePublisher = (*GitHub)(nil)

// Ensure that the GitHub client implements the OCI interface
var _ provifv1.OCI = (*GitHub)(nil)

// ClientService is an interface for GitHub operations
// It is used to mock GitHub operations in tests, but in order to generate
// mocks, the interface must be exported
type ClientService interface {
	GetInstallation(ctx context.Context, id int64, jwt string) (*github.Installation, *github.Response, error)
	GetUserIdFromToken(ctx context.Context, token *oauth2.Token) (*int64, error)
	ListUserInstallations(ctx context.Context, token *oauth2.Token) ([]*github.Installation, error)
	DeleteInstallation(ctx context.Context, id int64, jwt string) (*github.Response, error)
	GetOrgMembership(ctx context.Context, token *oauth2.Token, org string) (*github.Membership, *github.Response, error)
}

var _ ClientService = (*ClientServiceImplementation)(nil)

// ClientServiceImplementation is the implementation of the ClientService interface
type ClientServiceImplementation struct{}

// GetInstallation is a wrapper for the GitHub API to get an installation
func (ClientServiceImplementation) GetInstallation(
	ctx context.Context,
	installationID int64,
	jwt string,
) (*github.Installation, *github.Response, error) {
	ghClient, err := github.NewClient(github.WithAuthToken(jwt))
	if err != nil {
		return nil, nil, fmt.Errorf("create GitHub client: %w", err)
	}
	return ghClient.Apps.GetInstallation(ctx, installationID)
}

// GetUserIdFromToken is a wrapper for the GitHub API to get the user id from a token
func (ClientServiceImplementation) GetUserIdFromToken(ctx context.Context, token *oauth2.Token) (*int64, error) {
	ghClient, err := github.NewClient(github.WithAuthToken(token.AccessToken))
	if err != nil {
		return nil, fmt.Errorf("create GitHub client: %w", err)
	}

	user, _, err := ghClient.Users.Get(ctx, "")
	if err != nil {
		return nil, err
	}

	return user.ID, nil
}

// ListUserInstallations is a wrapper for the GitHub API to list user
// installations. It returns the installations from all pages.
func (ClientServiceImplementation) ListUserInstallations(
	ctx context.Context, token *oauth2.Token,
) ([]*github.Installation, error) {
	ghClient, err := github.NewClient(github.WithAuthToken(token.AccessToken))
	if err != nil {
		return nil, fmt.Errorf("create GitHub client: %w", err)
	}
	return listUserInstallations(ctx, ghClient)
}

func listUserInstallations(ctx context.Context, ghClient *github.Client) ([]*github.Installation, error) {
	opt := &github.ListOptions{PerPage: 100}
	var installations []*github.Installation
	for {
		page, resp, err := ghClient.Apps.ListUserInstallations(ctx, opt)
		if err != nil {
			return nil, fmt.Errorf("error listing user installations: %w", err)
		}
		installations = append(installations, page...)

		if resp.NextPage == 0 {
			return installations, nil
		}
		opt.Page = resp.NextPage
	}
}

// DeleteInstallation is a wrapper for the GitHub API to delete an installation
func (ClientServiceImplementation) DeleteInstallation(ctx context.Context, id int64, jwt string) (*github.Response, error) {
	ghClient, err := github.NewClient(github.WithAuthToken(jwt))
	if err != nil {
		return nil, fmt.Errorf("create GitHub client: %w", err)
	}
	return ghClient.Apps.DeleteInstallation(ctx, id)
}

// GetOrgMembership is a wrapper for the GitHub API to get users' organization membership
func (ClientServiceImplementation) GetOrgMembership(
	ctx context.Context, token *oauth2.Token, org string,
) (*github.Membership, *github.Response, error) {
	ghClient, err := github.NewClient(github.WithAuthToken(token.AccessToken))
	if err != nil {
		return nil, nil, fmt.Errorf("create GitHub client: %w", err)
	}
	return ghClient.Organizations.GetOrgMembership(ctx, "", org)
}

// Delegate is the interface that contains operations that differ between different GitHub actors (user vs app)
type Delegate interface {
	GetCredential() provifv1.GitHubCredential
	ListAllRepositories(context.Context) ([]*minderv1.Repository, error)
	GetUserId(ctx context.Context) (int64, error)
	GetName(ctx context.Context) (string, error)
	GetLogin(ctx context.Context) (string, error)
	GetPrimaryEmail(ctx context.Context) (string, error)
	GetOwner() string
	IsOrg() bool
}

// NewGitHub creates a new GitHub client
func NewGitHub(
	client *github.Client,
	packageListingClient *github.Client,
	cache ratecache.RestClientCache,
	delegate Delegate,
	providerClass db.ProviderClass,
	cfg *config.ProviderConfig,
	whcfg *config.WebhookConfig,
	propertyFetchers properties.GhPropertyFetcherFactory,
) *GitHub {
	var gitConfig config.GitConfig
	if cfg != nil {
		gitConfig = cfg.Git
	}
	ghcrwrap := ghcr.FromGitHubClient(client, delegate.GetOwner())

	// Only OAuth/PAT-backed providers send their token to GHCR (see
	// isOAuthBackedGitHub). GHCR expects Basic auth, so pass the same
	// authenticator GetAuthenticator returns rather than relying on ghcrOCI's
	// OAuth2 Bearer default.
	var ociOpts []oci.Option
	if isOAuthBackedGitHub(providerClass) {
		ociOpts = append(ociOpts, oci.WithRegistryAuthenticator(
			delegate.GetCredential().GetAsContainerAuthenticator(ghcrwrap.Namespace()),
		))
	}

	return &GitHub{
		client:               client,
		packageListingClient: packageListingClient,
		cache:                cache,
		delegate:             delegate,
		providerClass:        providerClass,
		ghcrwrap:             ghcrwrap,
		ghcrOCI: oci.New(
			delegate.GetCredential(),
			container.GHCRRegistry,
			fmt.Sprintf("%s/%s", container.GHCRRegistry, ghcrwrap.Namespace()),
			ociOpts...,
		),
		gitConfig:        gitConfig,
		webhookConfig:    whcfg,
		propertyFetchers: propertyFetchers,
	}
}

// CanImplement returns true/false depending on whether the Provider
// can implement the specified trait
func (*GitHub) CanImplement(trait minderv1.ProviderType) bool {
	return trait == minderv1.ProviderType_PROVIDER_TYPE_GITHUB ||
		trait == minderv1.ProviderType_PROVIDER_TYPE_GIT ||
		trait == minderv1.ProviderType_PROVIDER_TYPE_REST ||
		trait == minderv1.ProviderType_PROVIDER_TYPE_REPO_LISTER
}

// ListPackagesByRepository returns a list of all packages for a specific repository
func (c *GitHub) ListPackagesByRepository(
	ctx context.Context,
	owner string,
	artifactType string,
	repositoryId int64,
	pageNumber int,
	itemsPerPage int,
) ([]*github.Package, error) {
	opt := &github.PackageListOptions{
		PackageType: &artifactType,
		ListOptions: github.ListOptions{
			Page:    pageNumber,
			PerPage: itemsPerPage,
		},
	}
	// create a slice to hold the containers
	var allContainers []*github.Package

	if c.packageListingClient == nil {
		zerolog.Ctx(ctx).Error().Msg("No client available for listing packages")
		return allContainers, ErrNoPackageListingClient
	}

	type listPackagesRespWrapper struct {
		artifacts []*github.Package
		resp      *github.Response
	}
	op := func() (listPackagesRespWrapper, error) {
		var artifacts []*github.Package
		var resp *github.Response
		var err error

		if c.IsOrg() {
			artifacts, resp, err = c.packageListingClient.Organizations.ListPackages(ctx, owner, opt)
		} else {
			artifacts, resp, err = c.packageListingClient.Users.ListPackages(ctx, owner, opt)
		}

		listPackagesResp := listPackagesRespWrapper{
			artifacts: artifacts,
			resp:      resp,
		}

		if isRateLimitError(err) {
			waitErr := c.waitForRateLimitReset(ctx, err)
			if waitErr == nil {
				return listPackagesResp, err
			}
			return listPackagesResp, backoffv4.Permanent(err)
		}

		return listPackagesResp, backoffv4.Permanent(err)
	}

	for {
		result, err := performWithRetry(ctx, op)
		if err != nil {
			if result.resp != nil && result.resp.StatusCode == http.StatusNotFound {
				return allContainers, fmt.Errorf("packages not found for repository %d: %w", repositoryId, ErrNotFound)
			}

			return allContainers, err
		}

		// now just append the ones belonging to the repository
		for _, artifact := range result.artifacts {
			if artifact.Repository.GetID() == repositoryId {
				allContainers = append(allContainers, artifact)
			}
		}

		if result.resp.NextPage == 0 {
			break
		}
		opt.Page = result.resp.NextPage
	}

	return allContainers, nil
}

// getPackageVersions returns a list of all package versions for the authenticated user or org
func (c *GitHub) getPackageVersions(ctx context.Context, owner string, package_type string, package_name string,
) ([]*github.PackageVersion, error) {
	state := "active"

	// since the GH API sometimes returns container and sometimes CONTAINER as the type, let's just lowercase it
	package_type = strings.ToLower(package_type)

	orgOpt := &github.PackageListOptions{
		PackageType: &package_type,
		State:       &state,
		ListOptions: github.ListOptions{
			Page:    1,
			PerPage: 100,
		},
	}

	// create a slice to hold the versions
	var allVersions []*github.PackageVersion

	isOrg := c.IsOrg()

	// loop until we get all package versions
	for {
		var v []*github.PackageVersion
		var resp *github.Response
		var err error
		if isOrg {
			v, resp, err = c.client.Organizations.PackageGetAllVersions(
				ctx, owner, package_type, package_name, orgOpt)
		} else {
			if owner == "" {
				userOpt := &github.ListPackageVersionsOptions{
					State:       state,
					ListOptions: orgOpt.ListOptions,
				}
				v, resp, err = c.client.Users.ListPackageVersions(ctx, package_type, package_name, userOpt)
			} else {
				endpoint := fmt.Sprintf("users/%s/packages/%s/%s/versions?state=%s&page=%d&per_page=%d",
					url.PathEscape(owner), url.PathEscape(package_type), url.PathEscape(package_name),
					url.QueryEscape(state), orgOpt.Page, orgOpt.PerPage)
				req, reqErr := c.client.NewRequest(ctx, http.MethodGet, endpoint, nil)
				if reqErr != nil {
					return nil, reqErr
				}
				resp, err = c.client.Do(req, &v)
			}
		}
		if err != nil {
			return nil, err
		}

		// append to the slice
		allVersions = append(allVersions, v...)

		// if there is no next page, break
		if resp.NextPage == 0 {
			break
		}

		// update the page
		orgOpt.Page = resp.NextPage
	}

	// return the slice
	return allVersions, nil
}

// GetPackageByName returns a single package for the authenticated user or for the org
func (c *GitHub) GetPackageByName(ctx context.Context, owner string, package_type string, package_name string,
) (*github.Package, error) {
	var pkg *github.Package
	var err error

	// since the GH API sometimes returns container and sometimes CONTAINER as the type, let's just lowercase it
	package_type = strings.ToLower(package_type)

	if c.IsOrg() {
		pkg, _, err = c.client.Organizations.GetPackage(ctx, owner, package_type, package_name)
		if err != nil {
			return nil, err
		}
	} else {
		pkg, _, err = c.client.Users.GetPackage(ctx, "", package_type, package_name)
		if err != nil {
			return nil, err
		}
	}
	return pkg, nil
}

// GetPackageVersionById returns a single package version for the specific id
func (c *GitHub) GetPackageVersionById(ctx context.Context, owner string, packageType string, packageName string,
	version int64) (*github.PackageVersion, error) {
	var pkgVersion *github.PackageVersion
	var err error

	if c.IsOrg() {
		pkgVersion, _, err = c.client.Organizations.PackageGetVersion(ctx, owner, packageType, packageName, version)
		if err != nil {
			return nil, err
		}
	} else {
		pkgVersion, _, err = c.client.Users.PackageGetVersion(ctx, owner, packageType, packageName, version)
		if err != nil {
			return nil, err
		}
	}

	return pkgVersion, nil
}

// GetPullRequest is a wrapper for the GitHub API to get a pull request
func (c *GitHub) GetPullRequest(
	ctx context.Context,
	owner string,
	repo string,
	number int,
) (*github.PullRequest, error) {
	pr, _, err := c.client.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, err
	}
	return pr, nil
}

// ListFiles is a wrapper for the GitHub API to list files in a pull request
func (c *GitHub) ListFiles(
	ctx context.Context,
	owner string,
	repo string,
	prNumber int,
	perPage int,
	pageNumber int,
) ([]*github.CommitFile, *github.Response, error) {
	type listFilesRespWrapper struct {
		files []*github.CommitFile
		resp  *github.Response
	}

	op := func() (listFilesRespWrapper, error) {
		opt := &github.ListOptions{
			Page:    pageNumber,
			PerPage: perPage,
		}
		files, resp, err := c.client.PullRequests.ListFiles(ctx, owner, repo, prNumber, opt)

		listFileResp := listFilesRespWrapper{
			files: files,
			resp:  resp,
		}

		if isRateLimitError(err) {
			waitErr := c.waitForRateLimitReset(ctx, err)
			if waitErr == nil {
				return listFileResp, err
			}
			return listFileResp, backoffv4.Permanent(err)
		}

		return listFileResp, backoffv4.Permanent(err)
	}

	resp, err := performWithRetry(ctx, op)
	ObserveResponseRate(ctx, resp.resp)
	return resp.files, resp.resp, err
}

// CreateReview is a wrapper for the GitHub API to create a review
func (c *GitHub) CreateReview(
	ctx context.Context, owner, repo string, number int, reviewRequest *github.PullRequestReviewRequest,
) (*github.PullRequestReview, error) {
	review, _, err := c.client.PullRequests.CreateReview(ctx, owner, repo, number, *reviewRequest)
	if err != nil {
		return nil, fmt.Errorf("error creating review: %w", err)
	}
	return review, nil
}

// UpdateReview is a wrapper for the GitHub API to update a review
func (c *GitHub) UpdateReview(
	ctx context.Context, owner, repo string, number int, reviewId int64, body string,
) (*github.PullRequestReview, error) {
	review, _, err := c.client.PullRequests.UpdateReview(ctx, owner, repo, number, reviewId, body)
	if err != nil {
		return nil, fmt.Errorf("error updating review: %w", err)
	}
	return review, nil
}

// maxIssueCommentPages bounds how much work a single ListIssueComments call can do.
const maxIssueCommentPages = 10

// ListIssueComments is a wrapper for the GitHub API to get all comments in a review.
// It follows pagination from the page requested in opts, for at most
// maxIssueCommentPages calls.
func (c *GitHub) ListIssueComments(
	ctx context.Context, owner, repo string, number int, opts *github.IssueListCommentsOptions,
) ([]*github.IssueComment, error) {
	// copy the options so that paging doesn't modify the caller's value
	pageOpt := *cmp.Or(opts, &github.IssueListCommentsOptions{})
	pageOpt.PerPage = cmp.Or(pageOpt.PerPage, 100)

	var comments []*github.IssueComment
	for range maxIssueCommentPages {
		page, resp, err := c.client.Issues.ListComments(ctx, owner, repo, number, &pageOpt)
		if err != nil {
			return nil, fmt.Errorf("error getting list of comments: %w", err)
		}
		comments = append(comments, page...)

		if resp.NextPage == 0 {
			return comments, nil
		}
		pageOpt.Page = resp.NextPage
	}

	zerolog.Ctx(ctx).Warn().Int("comments", len(comments)).Msg("stopped listing issue comments at the page limit")
	return comments, nil
}

// ListReviews is a wrapper for the GitHub API to list reviews. It returns the
// reviews from all pages, starting at the page requested in opt, if any.
func (c *GitHub) ListReviews(
	ctx context.Context,
	owner, repo string,
	number int,
	opt *github.ListOptions,
) ([]*github.PullRequestReview, error) {
	// copy the options so that paging doesn't modify the caller's value
	pageOpt := github.ListOptions{PerPage: 100}
	if opt != nil {
		pageOpt = *opt
	}

	var reviews []*github.PullRequestReview
	for {
		page, resp, err := c.client.PullRequests.ListReviews(ctx, owner, repo, number, &pageOpt)
		if err != nil {
			return nil, fmt.Errorf("error listing reviews for PR %s/%s/%d: %w", owner, repo, number, err)
		}
		reviews = append(reviews, page...)

		if resp.NextPage == 0 {
			return reviews, nil
		}
		pageOpt.Page = resp.NextPage
	}
}

// DismissReview is a wrapper for the GitHub API to dismiss a review
func (c *GitHub) DismissReview(
	ctx context.Context,
	owner, repo string,
	prId int,
	reviewId int64,
	dismissalRequest *github.PullRequestDismissReviewRequest,
) (*github.PullRequestReview, error) {
	review, _, err := c.client.PullRequests.DismissReview(ctx, owner, repo, prId, reviewId, *dismissalRequest)
	if err != nil {
		return nil, fmt.Errorf("error dismissing review %d for PR %s/%s/%d: %w", reviewId, owner, repo, prId, err)
	}
	return review, nil
}

// SetCommitStatus is a wrapper for the GitHub API to set a commit status
func (c *GitHub) SetCommitStatus(
	ctx context.Context, owner, repo, ref string, status *github.RepoStatus,
) (*github.RepoStatus, error) {
	status, _, err := c.client.Repositories.CreateStatus(ctx, owner, repo, ref, *status)
	if err != nil {
		return nil, fmt.Errorf("error creating commit status: %w", err)
	}
	return status, nil
}

// GetRepository returns a single repository for the authenticated user
func (c *GitHub) GetRepository(ctx context.Context, owner string, name string) (*github.Repository, error) {
	// create a slice to hold the repositories
	repo, _, err := c.client.Repositories.Get(ctx, owner, name)
	if err != nil {
		return nil, fmt.Errorf("error getting repository: %w", err)
	}

	return repo, nil
}

// GetBranchProtection returns the branch protection for a given branch
func (c *GitHub) GetBranchProtection(ctx context.Context, owner string,
	repo_name string, branch_name string) (*github.Protection, error) {
	var respErr *github.ErrorResponse
	if branch_name == "" {
		return nil, ErrBranchNameEmpty
	}

	protection, _, err := c.client.Repositories.GetBranchProtection(ctx, owner, repo_name, branch_name)
	if errors.As(err, &respErr) {
		if respErr.Message == githubBranchNotFoundMsg {
			return nil, ErrBranchNotFound
		}

		return nil, fmt.Errorf("error getting branch protection: %w", err)
	} else if err != nil {
		return nil, err
	}
	return protection, nil
}

// UpdateBranchProtection updates the branch protection for a given branch
func (c *GitHub) UpdateBranchProtection(
	ctx context.Context, owner, repo, branch string, preq *github.UpdateBranchProtectionRequest,
) error {
	if branch == "" {
		return ErrBranchNameEmpty
	}
	_, _, err := c.client.Repositories.UpdateBranchProtection(ctx, owner, repo, branch, *preq)
	return err
}

// GetBaseURL returns the base URL for the REST API.
func (c *GitHub) GetBaseURL() string {
	return c.client.BaseURL()
}

// NewRequest creates an API request. A relative URL can be provided in urlStr,
// which will be resolved to the BaseURL of the Client. Relative URLS should
// always be specified without a preceding slash. If specified, the value
// pointed to by body is JSON encoded and included as the request body.
func (c *GitHub) NewRequest(method, requestUrl string, body any) (*http.Request, error) {
	return c.client.NewRequest(context.Background(), method, requestUrl, body)
}

// Do sends an API request and returns the API response.
func (c *GitHub) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	var buf bytes.Buffer
	req = req.WithContext(ctx)

	// The GitHub client closes the response body, so we need to capture it
	// in a buffer so that we can return it to the caller
	resp, err := c.client.Do(req, &buf)
	if err != nil && resp == nil {
		return nil, err
	}

	ObserveResponseRate(ctx, resp)

	if err == nil && resp.Response != nil {
		resp.Body = io.NopCloser(&buf)
	}
	return resp.Response, err
}

// GetCredential returns the credential used to authenticate with the GitHub API
func (c *GitHub) GetCredential() provifv1.GitHubCredential {
	return c.delegate.GetCredential()
}

// IsOrg returns true if the owner is an organization
func (c *GitHub) IsOrg() bool {
	return c.delegate.IsOrg()
}

// ListHooks lists all Hooks for the specified repository, from all pages.
func (c *GitHub) ListHooks(ctx context.Context, owner, repo string) ([]*github.Hook, error) {
	opt := &github.ListOptions{PerPage: 100}
	var hooks []*github.Hook
	for {
		page, resp, err := c.client.Repositories.ListHooks(ctx, owner, repo, opt)
		if err != nil && resp != nil && resp.StatusCode == http.StatusNotFound {
			// return empty list so that the caller can ignore the error and iterate over the empty list
			return []*github.Hook{}, fmt.Errorf("hooks not found for repository %s/%s: %w", owner, repo, ErrNotFound)
		}
		if err != nil {
			return nil, fmt.Errorf("error listing hooks for repository %s/%s: %w", owner, repo, err)
		}
		hooks = append(hooks, page...)

		if resp.NextPage == 0 {
			return hooks, nil
		}
		opt.Page = resp.NextPage
	}
}

// DeleteHook deletes a specified Hook.
func (c *GitHub) DeleteHook(ctx context.Context, owner, repo string, id int64) error {
	_, err := retryAfterRateLimit(ctx, c, func() (struct{}, error) {
		resp, err := c.client.Repositories.DeleteHook(ctx, owner, repo, id)
		if err != nil && !isRateLimitError(err) && resp != nil &&
			(resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden) {
			// If the hook is not found, we can ignore the
			// error, user might have deleted it manually.
			// We also ignore deleting webhooks that we're not
			// allowed to touch. This is usually the case
			// with repository transfer.
			return struct{}{}, nil
		}
		return struct{}{}, err
	})
	return err
}

// CreateHook creates a new Hook.
func (c *GitHub) CreateHook(ctx context.Context, owner, repo string, hook *github.Hook) (*github.Hook, error) {
	return retryAfterRateLimit(ctx, c, func() (*github.Hook, error) {
		h, _, err := c.client.Repositories.CreateHook(ctx, owner, repo, hook)
		return h, err
	})
}

// EditHook edits an existing Hook.
func (c *GitHub) EditHook(ctx context.Context, owner, repo string, id int64, hook *github.Hook) (*github.Hook, error) {
	return retryAfterRateLimit(ctx, c, func() (*github.Hook, error) {
		h, _, err := c.client.Repositories.EditHook(ctx, owner, repo, id, hook)
		return h, err
	})
}

// CreateSecurityAdvisory creates a new security advisory
func (c *GitHub) CreateSecurityAdvisory(ctx context.Context, owner, repo, severity, summary, description string,
	v []*github.AdvisoryVulnerability) (string, error) {
	u := fmt.Sprintf("repos/%v/%v/security-advisories", owner, repo)

	payload := &struct {
		Summary         string                          `json:"summary"`
		Description     string                          `json:"description"`
		Severity        string                          `json:"severity"`
		Vulnerabilities []*github.AdvisoryVulnerability `json:"vulnerabilities"`
	}{
		Summary:         summary,
		Description:     description,
		Severity:        severity,
		Vulnerabilities: v,
	}
	req, err := c.client.NewRequest(ctx, "POST", u, payload)
	if err != nil {
		return "", err
	}

	res := &struct {
		ID string `json:"ghsa_id"`
	}{}

	resp, err := c.client.Do(req, res)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("error creating security advisory: %v", resp.Status)
	}
	return res.ID, nil
}

// CloseSecurityAdvisory closes a security advisory
func (c *GitHub) CloseSecurityAdvisory(ctx context.Context, owner, repo, id string) error {
	u := fmt.Sprintf("repos/%v/%v/security-advisories/%v", owner, repo, id)

	payload := &struct {
		State string `json:"state"`
	}{
		State: "closed",
	}

	req, err := c.client.NewRequest(ctx, "PATCH", u, payload)
	if err != nil {
		return err
	}

	resp, err := c.client.Do(req, nil)
	if err != nil {
		// go-github already returns an error for a non-2xx status. Wrap it with
		// the matching engine error, so callers can check for ErrNotFound.
		if resp != nil {
			if codeErr := engerrors.HTTPErrorCodeToErr(resp.StatusCode); codeErr != nil {
				return fmt.Errorf("%w: %w", codeErr, err)
			}
		}
		return err
	}
	// Translate the HTTP status code to an error, nil if between 200 and 299
	return engerrors.HTTPErrorCodeToErr(resp.StatusCode)
}

// CreatePullRequest creates a pull request in a repository.
func (c *GitHub) CreatePullRequest(
	ctx context.Context,
	owner, repo, title, body, head, base string,
) (*github.PullRequest, error) {
	pr, _, err := c.client.PullRequests.Create(ctx, owner, repo, github.CreatePullRequest{
		Title:               new(title),
		Body:                new(body),
		Head:                head,
		Base:                base,
		MaintainerCanModify: new(true),
	})
	if err != nil {
		return nil, err
	}

	return pr, nil
}

// ClosePullRequest closes a pull request in a repository.
func (c *GitHub) ClosePullRequest(ctx context.Context, owner, repo string, number int) (*github.PullRequest, error) {
	pr, _, err := c.client.PullRequests.Edit(ctx, owner, repo, number, &github.PullRequest{
		State: new("closed"),
	})
	if err != nil {
		return nil, err
	}
	return pr, nil
}

// ListPullRequests lists all pull requests in a repository.
func (c *GitHub) ListPullRequests(
	ctx context.Context,
	owner, repo string,
	opt *github.PullRequestListOptions,
) ([]*github.PullRequest, error) {
	prs, _, err := c.client.PullRequests.List(ctx, owner, repo, opt)
	if err != nil {
		return nil, err
	}

	return prs, nil
}

// GetIssue get a single issue in repository
func (c *GitHub) GetIssue(
	ctx context.Context,
	owner, repo string,
	number int,
) (*github.Issue, error) {
	issue, _, err := c.client.Issues.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, err
	}
	return issue, nil
}

// CreateIssue creates an issue in a repository
func (c *GitHub) CreateIssue(
	ctx context.Context,
	owner, repo string,
	title string,
	body string,
	labels []string,
	assignees []string,
) (*github.Issue, error) {
	req := github.CreateIssueRequest{
		Title: title,
		Body:  new(body),
	}
	if len(labels) > 0 {
		req.Labels = labels
	}
	if len(assignees) > 0 {
		req.Assignees = assignees
	}
	issue, _, err := c.client.Issues.Create(ctx, owner, repo, req)
	if err != nil {
		return nil, err
	}
	return issue, nil
}

// CloseIssue closes an issue in a repository. If comment is not empty, it is
// posted on the issue before closing it.
func (c *GitHub) CloseIssue(
	ctx context.Context,
	owner, repo string,
	number int,
	comment string,
) (*github.Issue, error) {
	if comment != "" {
		if _, _, err := c.client.Issues.CreateComment(ctx, owner, repo, number,
			github.IssueCommentRequest{Body: comment}); err != nil {
			return nil, fmt.Errorf("failed to add comment to issue %d: %w", number, err)
		}
	}

	issue, _, err := c.client.Issues.Update(ctx, owner, repo, number, github.UpdateIssueRequest{
		State: new("closed"),
	})
	if err != nil {
		return nil, err
	}
	return issue, nil
}

// ReopenIssue reopens an issue in a repository
func (c *GitHub) ReopenIssue(
	ctx context.Context,
	owner, repo string,
	number int,
) (*github.Issue, error) {
	issue, _, err := c.client.Issues.Update(ctx, owner, repo, number, github.UpdateIssueRequest{
		State: new("open"),
	})
	if err != nil {
		return nil, err
	}
	return issue, nil
}

// CreateIssueComment creates a comment on a pull request or an issue
func (c *GitHub) CreateIssueComment(
	ctx context.Context, owner, repo string, number int, comment string,
) (*github.IssueComment, error) {
	var issueComment *github.IssueComment

	op := func() (any, error) {
		var err error

		issueComment, _, err = c.client.Issues.CreateComment(ctx, owner, repo, number,
			github.IssueCommentRequest{Body: comment})

		if isRateLimitError(err) {
			waitWrr := c.waitForRateLimitReset(ctx, err)
			if waitWrr == nil {
				return nil, err
			}
			return nil, backoffv4.Permanent(err)
		}

		return nil, backoffv4.Permanent(err)
	}
	_, retryErr := performWithRetry(ctx, op)
	return issueComment, retryErr
}

// UpdateIssueComment updates a comment on a pull request or an issue
func (c *GitHub) UpdateIssueComment(ctx context.Context, owner, repo string, number int64, comment string) error {
	_, _, err := c.client.Issues.UpdateComment(ctx, owner, repo, number,
		github.IssueCommentRequest{Body: comment})
	return err
}

// Clone clones a GitHub repository
func (c *GitHub) Clone(ctx context.Context, cloneUrl string, branch string) (*git.Repository, error) {
	delegator := gitclient.NewGit(c.delegate.GetCredential(), gitclient.WithConfig(c.gitConfig))
	return delegator.Clone(ctx, cloneUrl, branch)
}

// AddAuthToPushOptions adds authorization to the push options
func (c *GitHub) AddAuthToPushOptions(ctx context.Context, pushOptions *git.PushOptions) error {
	login, err := c.delegate.GetLogin(ctx)
	if err != nil {
		return fmt.Errorf("cannot get login: %w", err)
	}
	c.delegate.GetCredential().AddToPushOptions(pushOptions, login)
	return nil
}

// ListAllRepositories lists all repositories the credential has access to
func (c *GitHub) ListAllRepositories(ctx context.Context) ([]*minderv1.Repository, error) {
	return c.delegate.ListAllRepositories(ctx)
}

// GetUserId returns the user id for the acting user
func (c *GitHub) GetUserId(ctx context.Context) (int64, error) {
	return c.delegate.GetUserId(ctx)
}

// GetName returns the username for the acting user
func (c *GitHub) GetName(ctx context.Context) (string, error) {
	return c.delegate.GetName(ctx)
}

// GetLogin returns the login for the acting user
func (c *GitHub) GetLogin(ctx context.Context) (string, error) {
	return c.delegate.GetLogin(ctx)
}

// GetPrimaryEmail returns the primary email for the acting user
func (c *GitHub) GetPrimaryEmail(ctx context.Context) (string, error) {
	return c.delegate.GetPrimaryEmail(ctx)
}

// ListImages lists all containers in the GitHub Container Registry
func (c *GitHub) ListImages(ctx context.Context) ([]string, error) {
	return c.ghcrwrap.ListImages(ctx)
}

// GetNamespaceURL returns the URL for the repository
func (c *GitHub) GetNamespaceURL() string {
	return c.ghcrwrap.GetNamespaceURL()
}

// GetDigest returns the digest for the given tag of the given container.
func (c *GitHub) GetDigest(ctx context.Context, name, tag string) (string, error) {
	return c.ghcrOCI.GetDigest(ctx, name, tag)
}

// GetReferrer returns the referrer for the given tag of the given container.
func (c *GitHub) GetReferrer(ctx context.Context, name, tag, artifactType string) (any, error) {
	return c.ghcrOCI.GetReferrer(ctx, name, tag, artifactType)
}

// GetManifest returns the manifest for the given tag of the given container.
func (c *GitHub) GetManifest(ctx context.Context, name, tag string) (*v1.Manifest, error) {
	return c.ghcrOCI.GetManifest(ctx, name, tag)
}

// GetRawManifest returns the manifest or image index exactly as returned by the registry, keyed by digest.
func (c *GitHub) GetRawManifest(ctx context.Context, name, digest string) (*provifv1.RawManifest, error) {
	return c.ghcrOCI.GetRawManifest(ctx, name, digest)
}

// GetRegistry returns the registry hostname for GitHub-backed artifacts.
func (*GitHub) GetRegistry() string {
	return container.GHCRRegistry
}

// GetAuthenticator returns the authenticator for accessing GHCR.
//
// Uses GetContainerAuthenticator rather than ghcrOCI's own GetAuthenticator,
// since that one assumes an OAuth2 token and returns a Bearer, not the Basic
// auth GHCR expects.
func (c *GitHub) GetAuthenticator() (authn.Authenticator, error) {
	return c.GetContainerAuthenticator(c.ghcrwrap.Namespace()), nil
}

// GetContainerAuthenticator returns the authenticator for GHCR requests made
// on behalf of owner, such as fetching signatures during verification.
// See isOAuthBackedGitHub for why App-backed providers get authn.Anonymous.
func (c *GitHub) GetContainerAuthenticator(owner string) authn.Authenticator {
	if !isOAuthBackedGitHub(c.providerClass) {
		return authn.Anonymous
	}
	return c.GetCredential().GetAsContainerAuthenticator(owner)
}

// isOAuthBackedGitHub reports whether providerClass is backed by an OAuth/PAT
// token, and so may send that token to GHCR.
//
// GHCR doesn't accept GitHub App installation tokens today: a pull with one is
// denied even with packages: read
// (https://github.com/orgs/community/discussions/171423). App-backed providers
// therefore stay anonymous on GHCR, which still reaches public images.
func isOAuthBackedGitHub(providerClass db.ProviderClass) bool {
	return providerClass == db.ProviderClassGithub
}

// GetArtifactVersions returns a list of all versions for a specific artifact
func (gv *GitHub) GetArtifactVersions(
	ctx context.Context, artifact *minderv1.Artifact,
	filter provifv1.GetArtifactVersionsFilter,
) ([]*minderv1.ArtifactVersion, error) {
	// The package name is escaped by getPackageVersions for user packages and
	// by go-github for organizations.
	upstreamVersions, err := gv.getPackageVersions(
		ctx, artifact.GetOwner(), artifact.GetTypeLower(), artifact.GetName(),
	)
	if err != nil {
		return nil, fmt.Errorf("error retrieving artifact versions: %w", err)
	}

	out := make([]*minderv1.ArtifactVersion, 0, len(upstreamVersions))
	for _, uv := range upstreamVersions {
		metadata, ok := uv.GetMetadata()
		if !ok || metadata.Container == nil {
			return nil, fmt.Errorf("package version %q has no container metadata", uv.GetName())
		}
		tags := metadata.Container.Tags

		if err := filter.IsSkippable(uv.CreatedAt.Time, tags); err != nil {
			zerolog.Ctx(ctx).Debug().Str("name", artifact.GetName()).Strs("tags", tags).
				Str("reason", err.Error()).Msg("skipping artifact version")
			continue
		}

		sort.Strings(tags)

		// only the tags and creation time is relevant to us.
		out = append(out, &minderv1.ArtifactVersion{
			Tags: tags,
			// NOTE: GitHub's name is actually a SHA. This is misleading...
			// but it is what it is. We'll use it as the SHA for now.
			Sha:       *uv.Name,
			CreatedAt: timestamppb.New(uv.CreatedAt.Time),
		})
	}

	return out, nil
}

// setAsRateLimited adds the GitHub to the cache as rate limited.
// An optimistic concurrency control mechanism is used to ensure that every request doesn't need
// synchronization. GitHub only adds itself to the cache if it's not already there. It doesn't
// remove itself from the cache when the rate limit is reset. This approach leverages the high
// likelihood of the client or token being rate-limited again. By keeping the client in the cache,
// we can reuse client's rateLimits map, which holds rate limits for different endpoints.
// This reuse of cached rate limits helps avoid unnecessary GitHub API requests when the client
// is rate-limited. Every cache entry has an expiration time, so the cache will eventually evict
// the rate-limited client.
func (c *GitHub) setAsRateLimited() {
	if c.cache != nil {
		c.cache.Set(c.delegate.GetOwner(), c.delegate.GetCredential().GetCacheKey(), db.ProviderTypeGithub, c)
	}
}

// waitForRateLimitReset waits for token wait limit to reset. Returns error if wait time is more
// than MaxRateLimitWait or requests' context is cancelled.
func (c *GitHub) waitForRateLimitReset(ctx context.Context, err error) error {
	var rateLimitError *github.RateLimitError
	if errors.As(err, &rateLimitError) {
		return c.processPrimaryRateLimitErr(ctx, rateLimitError)
	}

	var abuseRateLimitError *github.AbuseRateLimitError
	if errors.As(err, &abuseRateLimitError) {
		return c.processAbuseRateLimitErr(ctx, abuseRateLimitError)
	}

	return nil
}

func (c *GitHub) processPrimaryRateLimitErr(ctx context.Context, err *github.RateLimitError) error {
	logger := zerolog.Ctx(ctx)
	rate := err.Rate
	if rate.Remaining == 0 {
		c.setAsRateLimited()

		waitTime := DefaultRateLimitWaitTime
		resetTime := rate.Reset.Time
		if !resetTime.IsZero() {
			waitTime = time.Until(resetTime)
		}

		logRateLimitError(logger, "RateLimitError", waitTime, c.delegate.GetOwner(), err.Response)

		if waitTime > MaxRateLimitWait {
			logger.Debug().Msgf("rate limit reset time: %v exceeds maximum wait time: %v", waitTime, MaxRateLimitWait)
			return engerrors.NewRateLimitError(err, int64(rate.Limit), int64(rate.Remaining), resetTime)
		}

		// Wait for the rate limit to reset
		select {
		case <-time.After(waitTime):
			return nil
		case <-ctx.Done():
			logger.Debug().Err(ctx.Err()).Msg("context done while waiting for rate limit to reset")
			return engerrors.NewRateLimitError(err, int64(rate.Limit), int64(rate.Remaining), resetTime)
		}
	}

	return nil
}

func (c *GitHub) processAbuseRateLimitErr(ctx context.Context, err *github.AbuseRateLimitError) error {
	logger := zerolog.Ctx(ctx)
	c.setAsRateLimited()

	retryAfter := err.RetryAfter
	waitTime := DefaultRateLimitWaitTime
	if retryAfter != nil && *retryAfter > 0 {
		waitTime = *retryAfter
	}

	logRateLimitError(logger, "AbuseRateLimitError", waitTime, c.delegate.GetOwner(), err.Response)

	if waitTime > MaxRateLimitWait {
		logger.Debug().Msgf("abuse rate limit wait time: %v exceeds maximum wait time: %v", waitTime, MaxRateLimitWait)
		return engerrors.NewRateLimitError(err, 0, 0, time.Now().Add(waitTime))
	}

	// Wait for the rate limit to reset
	select {
	case <-time.After(waitTime):
		return nil
	case <-ctx.Done():
		logger.Debug().Err(ctx.Err()).Msg("context done while waiting for rate limit to reset")
		return engerrors.NewRateLimitError(err, 0, 0, time.Now().Add(waitTime))
	}
}

func logRateLimitError(logger *zerolog.Logger, errType string, waitTime time.Duration, owner string, resp *http.Response) {
	var method, path string
	if resp != nil && resp.Request != nil {
		method = resp.Request.Method
		path = resp.Request.URL.Path
	}

	event := logger.Debug().
		Str("owner", owner).
		Str("wait_time", waitTime.String()).
		Str("error_type", errType)

	if method != "" {
		event = event.Str("method", method)
	}

	if path != "" {
		event = event.Str("path", path)
	}

	event.Msg("rate limit exceeded")
}

func performWithRetry[T any](ctx context.Context, op backoffv4.OperationWithData[T]) (T, error) {
	exponentialBackOff := backoffv4.NewExponentialBackOff()
	maxRetriesBackoff := backoffv4.WithMaxRetries(exponentialBackOff, MaxRateLimitRetries)
	return backoffv4.RetryWithData(op, backoffv4.WithContext(maxRetriesBackoff, ctx))
}

// retryAfterRateLimit runs op and retries after waiting for rate-limit reset up to MaxRateLimitRetries times.
func retryAfterRateLimit[T any](ctx context.Context, gh *GitHub, op func() (T, error)) (T, error) {
	attempts := 0
	return performWithRetry(ctx, func() (T, error) {
		res, err := op()
		attempts++
		if err == nil {
			return res, nil
		}
		if isRateLimitError(err) {
			var zero T
			if attempts > MaxRateLimitRetries {
				return zero, backoffv4.Permanent(err)
			}
			if waitErr := gh.waitForRateLimitReset(ctx, err); waitErr != nil {
				return zero, backoffv4.Permanent(waitErr)
			}
			return zero, err
		}
		return res, backoffv4.Permanent(err)
	})
}

func isRateLimitError(err error) bool {
	var rateLimitErr *github.RateLimitError
	if errors.As(err, &rateLimitErr) {
		return true
	}
	var abuseRateLimitErr *github.AbuseRateLimitError
	return errors.As(err, &abuseRateLimitErr)
}

// MaxCloseAttempts is how many times in a row a remediation retries closing
// its issue, pull request or security advisory after a transient error. After
// that it drops the ID and stops, however the error was classified.
const MaxCloseAttempts = 5

// ShouldRetry reports whether a remediation should keep its ID and retry a
// close that failed with err. attempts counts the closes in a row that have
// failed, including this one.
func ShouldRetry(err error, attempts int) bool {
	return attempts < MaxCloseAttempts && IsTransientError(err)
}

// IsTransientError reports whether a failed GitHub API call may succeed if it
// is retried later: a rate limit (including a bare 429), a 5xx response, a
// timeout, or a connection that was refused or reset. Anything else, such as
// another 4xx response, a TLS error or an unknown host, is treated as
// permanent.
func IsTransientError(err error) bool {
	if respErr, ok := errors.AsType[*github.ErrorResponse](err); ok && respErr.Response != nil {
		// go-github only turns a 403 into a RateLimitError or
		// AbuseRateLimitError, so a 429 comes back as a plain ErrorResponse.
		code := respErr.Response.StatusCode
		return code == http.StatusTooManyRequests || code >= http.StatusInternalServerError
	}

	// go-github returns a *url.Error, which is a net.Error, for every
	// transport failure, so only a timeout counts here.
	netErr, isNetErr := errors.AsType[net.Error](err)

	switch {
	case isRateLimitError(err),
		// CloseSecurityAdvisory wraps its errors with the engine error for
		// the HTTP status.
		errors.Is(err, engerrors.ErrServerError),
		errors.Is(err, context.DeadlineExceeded),
		isNetErr && netErr.Timeout(),
		errors.Is(err, syscall.ECONNRESET),
		errors.Is(err, syscall.ECONNREFUSED):
		return true
	default:
		return false
	}
}

// IsMinderHook checks if a GitHub hook is a Minder hook
func IsMinderHook(hook *github.Hook, hostURL string) (bool, error) {
	configURL := hook.GetConfig().GetURL()
	if configURL == "" {
		return false, fmt.Errorf("unexpected hook config structure: %v", hook.Config)
	}
	parsedURL, err := url.Parse(configURL)
	if err != nil {
		return false, err
	}
	if parsedURL.Host == hostURL {
		return true, nil
	}

	return false, nil
}

// CanHandleOwner checks if the GitHub provider has the right credentials to handle the owner
func CanHandleOwner(_ context.Context, prov db.Provider, owner string) bool {
	// TODO: this is fragile and does not handle organization renames, in the future we can make sure the credential
	// has admin permissions on the owner
	if prov.Name == fmt.Sprintf("%s-%s", db.ProviderClassGithubApp, owner) {
		return true
	}
	if prov.Class == db.ProviderClassGithub {
		return true
	}
	return false
}

// NewFallbackTokenClient creates a new GitHub client that uses the GitHub App's fallback token
func NewFallbackTokenClient(appConfig config.ProviderConfig) (*github.Client, error) {
	if appConfig.GitHubApp == nil {
		return nil, nil
	}
	fallbackToken, err := appConfig.GitHubApp.GetFallbackToken()
	if err != nil || fallbackToken == "" {
		return nil, nil
	}
	packageListingClient, err := github.NewClient(github.WithAuthToken(fallbackToken))
	if err != nil {
		return nil, fmt.Errorf("create fallback GitHub client: %w", err)
	}
	return packageListingClient, nil
}

// StartCheckRun calls the GitHub API to initialize a new check using the
// supplied options.
func (c *GitHub) StartCheckRun(
	ctx context.Context, owner, repo string, opts *github.CreateCheckRunRequest,
) (*github.CheckRun, error) {
	if opts.StartedAt == nil {
		opts.StartedAt = &github.Timestamp{Time: time.Now()}
	}

	return retryAfterRateLimit(ctx, c, func() (*github.CheckRun, error) {
		run, resp, err := c.client.Checks.CreateCheckRun(ctx, owner, repo, *opts)
		return mapCheckRunResult(run, resp, err, "creating check")
	})
}

// UpdateCheckRun updates an existing check run in GitHub. The check run is referenced
// using its run ID. This function returns the updated CheckRun srtuct.
func (c *GitHub) UpdateCheckRun(
	ctx context.Context, owner, repo string, checkRunID int64, opts *github.UpdateCheckRunRequest,
) (*github.CheckRun, error) {
	return retryAfterRateLimit(ctx, c, func() (*github.CheckRun, error) {
		run, resp, err := c.client.Checks.UpdateCheckRun(ctx, owner, repo, checkRunID, *opts)
		return mapCheckRunResult(run, resp, err, "updating check")
	})
}

func mapCheckRunResult(
	run *github.CheckRun, resp *github.Response, err error, action string,
) (*github.CheckRun, error) {
	if err == nil {
		return run, nil
	}
	if isRateLimitError(err) {
		return nil, err
	}
	// If error is 403 then it means we are missing permissions
	if resp != nil && resp.StatusCode == http.StatusForbidden {
		return nil, ErroNoCheckPermissions
	}
	return nil, fmt.Errorf("%s: %w", action, err)
}
