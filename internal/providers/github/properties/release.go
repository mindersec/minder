// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package properties

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	go_github "github.com/google/go-github/v63/github"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	v1 "github.com/mindersec/minder/pkg/providers/v1"
)

// Release Properties
const (
	// ReleasePropertyOwner represents the github owner
	ReleasePropertyOwner = "github/owner"
	// ReleasePropertyRepo represents the github repo
	ReleasePropertyRepo = "github/repo"
)

// ReleaseFetcher is a property fetcher for releases
type ReleaseFetcher struct {
	propertyFetcherBase
}

// NewReleaseFetcher creates a new ReleaseFetcher
func NewReleaseFetcher() *ReleaseFetcher {
	return &ReleaseFetcher{
		propertyFetcherBase: propertyFetcherBase{
			propertyOrigins: []propertyOrigin{
				{
					keys: []string{
						// general entity
						properties.PropertyName,
						properties.PropertyUpstreamID,
						// general release
						properties.ReleasePropertyTag,
						properties.ReleasePropertyBranch,
						ReleasePropertyOwner,
						ReleasePropertyRepo,
					},
					wrapper: getReleaseWrapper,
				},
			},
			operationalProperties: []string{},
		},
	}
}

// GetName returns the name of the release
func (*ReleaseFetcher) GetName(props *properties.Properties) (string, error) {
	owner := props.GetProperty(ReleasePropertyOwner).GetString()
	repo, err := props.GetProperty(ReleasePropertyRepo).AsString()
	if err != nil {
		return "", fmt.Errorf("failed to get repo name: %w", err)
	}

	tag, err := props.GetProperty(properties.ReleasePropertyTag).AsString()
	if err != nil {
		return "", fmt.Errorf("failed to get tag name: %w", err)
	}

	return getReleaseNameFromParams(owner, repo, tag), nil
}

func getReleaseNameFromParams(owner, repo, tag string) string {
	if owner == "" {
		return fmt.Sprintf("%s/%s", repo, tag)
	}

	return fmt.Sprintf("%s/%s/%s", owner, repo, tag)
}

func getReleaseWrapper(
	ctx context.Context, ghCli *go_github.Client, _ bool, getByProps *properties.Properties,
) (map[string]any, error) {
	upstreamID, err := getByProps.GetProperty(properties.PropertyUpstreamID).AsInt64()
	if err != nil {
		return nil, fmt.Errorf("upstream ID not found or invalid: %w", err)
	}

	owner, err := getByProps.GetProperty(ReleasePropertyOwner).AsString()
	if err != nil {
		return nil, fmt.Errorf("owner not found or invalid: %w", err)
	}

	repo, err := getByProps.GetProperty(ReleasePropertyRepo).AsString()
	if err != nil {
		return nil, fmt.Errorf("repo not found or invalid: %w", err)
	}

	var fetchErr error
	var release *go_github.RepositoryRelease
	var result *go_github.Response
	release, result, fetchErr = ghCli.Repositories.GetRelease(ctx, owner, repo,
		upstreamID)
	if fetchErr != nil {
		if result != nil && result.StatusCode == http.StatusNotFound {
			return nil, v1.ErrEntityNotFound
		}
		return nil, fmt.Errorf("failed to fetch release: %w", fetchErr)
	}

	branch, commitSha, err := getBranchAndCommit(ctx, owner, repo, release.GetTargetCommitish(), ghCli)
	if err != nil {
		return nil, fmt.Errorf("failed to get branch and commit SHA: %w", err)
	}

	// An existing tag fixes the commit the release points at. target_commitish
	// only records what the tag was created from, and, when it names a branch,
	// that branch moves on after the release is published. A draft release has
	// no tag yet, and a missing ref comes back as either 404 or 422, so keep
	// the target commitish fallback for both.
	tagName := release.GetTagName()
	if !release.GetDraft() {
		tagCommitSha, tagErr := getTagCommitSHA(ctx, owner, repo, tagName, ghCli)
		if tagErr != nil {
			var responseErr *go_github.ErrorResponse
			status := 0
			if errors.As(tagErr, &responseErr) && responseErr.Response != nil {
				status = responseErr.Response.StatusCode
			}
			if status != http.StatusNotFound && status != http.StatusUnprocessableEntity {
				return nil, fmt.Errorf("failed to get commit SHA for tag %q: %w", tagName, tagErr)
			}
		} else {
			commitSha = tagCommitSha
		}
	}

	return map[string]any{
		properties.PropertyUpstreamID:    properties.NumericalValueToUpstreamID(release.GetID()),
		properties.PropertyName:          getReleaseNameFromParams(owner, repo, release.GetTagName()),
		ReleasePropertyOwner:             owner,
		ReleasePropertyRepo:              repo,
		properties.ReleasePropertyTag:    release.GetTagName(),
		properties.ReleaseCommitSHA:      commitSha,
		properties.ReleasePropertyBranch: branch,
	}, nil
}

func getBranchAndCommit(
	ctx context.Context,
	owner string,
	repo string,
	commitish string,
	ghCli *go_github.Client,
) (branch string, commitSha string, err error) {
	if commitish == "" {
		// We have no info, but this is not an error. We simply don't fill this
		// information just yet. We'll get it on entity refresh.
		return "", "", nil
	}

	// check if the target commitish is a branch
	br, res, err := ghCli.Repositories.GetBranch(ctx, owner, repo, commitish, 1)
	if err == nil {
		return br.GetName(), br.GetCommit().GetSHA(), nil
	}

	if res == nil || res.StatusCode != http.StatusNotFound {
		return "", "", fmt.Errorf("failed to fetch branch: %w", err)
	}

	// The commitish is a commit SHA without a branch
	return "", commitish, nil
}

// getTagCommitSHA returns the commit that a release tag points at. The
// "tags/" prefix keeps the lookup on the tag even when a branch has the same
// name.
func getTagCommitSHA(
	ctx context.Context,
	owner string,
	repo string,
	tagName string,
	ghCli *go_github.Client,
) (string, error) {
	sha, _, err := ghCli.Repositories.GetCommitSHA1(ctx, owner, repo, "tags/"+tagName, "")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sha), nil
}

// EntityInstanceV1FromReleaseProperties creates a new EntityInstance from the given properties
func EntityInstanceV1FromReleaseProperties(props *properties.Properties) (*minderv1.EntityInstance, error) {
	_, err := props.GetProperty(properties.PropertyUpstreamID).AsString()
	if err != nil {
		return nil, fmt.Errorf("upstream ID not found or invalid: %w", err)
	}

	tag, err := props.GetProperty(properties.ReleasePropertyTag).AsString()
	if err != nil {
		return nil, fmt.Errorf("tag not found or invalid: %w", err)
	}

	owner := props.GetProperty(ReleasePropertyOwner).GetString()

	repo, err := props.GetProperty(ReleasePropertyRepo).AsString()
	if err != nil {
		return nil, fmt.Errorf("repo not found or invalid: %w", err)
	}

	name := getReleaseNameFromParams(owner, repo, tag)

	return &minderv1.EntityInstance{
		Type:       minderv1.Entity_ENTITY_RELEASE,
		Name:       name,
		Properties: props.ToProtoStruct(),
	}, nil
}
