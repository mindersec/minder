// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package properties

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	go_github "github.com/google/go-github/v94/github"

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

	// "refs/tags/<name>" resolves annotated and lightweight tags to the
	// commit. "tags/<name>" returns 422 for an annotated tag, and a
	// missing tag is also 422, so the branch tip would be kept. A bare
	// name selects a branch of the same name. When the tag does not
	// exist yet, the branch tip from getBranchAndCommit stays.
	if tagName := release.GetTagName(); tagName != "" {
		tagSHA, tagErr := getCommitSHA(ctx, owner, repo, "refs/tags/"+tagName, ghCli)
		if tagErr == nil {
			commitSha = tagSHA
		} else if !missingGitRef(tagErr) {
			return nil, fmt.Errorf("failed to get commit SHA for tag %q: %w", tagName, tagErr)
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

func getCommitSHA(
	ctx context.Context,
	owner string,
	repo string,
	ref string,
	ghCli *go_github.Client,
) (string, error) {
	raw, _, err := ghCli.Repositories.GetCommitSHA1(ctx, owner, repo, ref, "")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(raw), nil
}

// missingGitRef reports that the commits API has no commit for the ref.
// GitHub.com answers 422. 404 is the same outcome on servers that still
// use it for an unknown ref.
func missingGitRef(err error) bool {
	var ghErr *go_github.ErrorResponse
	if !errors.As(err, &ghErr) || ghErr.Response == nil {
		return false
	}
	switch ghErr.Response.StatusCode {
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		return true
	default:
		return false
	}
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
