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

	branch, commitSha, err := getReleaseBranchAndCommit(ctx, owner, repo, release, ghCli)
	if err != nil {
		return nil, err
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

// getReleaseBranchAndCommit returns the branch target_commitish names, when
// it names one, and the commit the release tag points at.
//
// target_commitish is the branch or SHA the tag was created from. GitHub
// leaves that value in place after publish, so the branch tip is a later
// commit than the one the tag points at.
func getReleaseBranchAndCommit(
	ctx context.Context,
	owner string,
	repo string,
	release *go_github.RepositoryRelease,
	ghCli *go_github.Client,
) (branch string, commitSha string, err error) {
	commitish := release.GetTargetCommitish()
	branch, tip, foundBranch, err := lookupBranch(ctx, owner, repo, commitish, ghCli)
	if err != nil {
		return "", "", err
	}

	tagName := release.GetTagName()
	if tagName != "" {
		// "tags/<name>" is the tag ref. A bare name resolves to a branch
		// when one has the same name, which is a different commit.
		tagSHA, tagErr := getCommitSHA(ctx, owner, repo, "tags/"+tagName, ghCli)
		if tagErr == nil {
			return branch, tagSHA, nil
		}
		if !missingGitRef(tagErr) {
			return "", "", fmt.Errorf("failed to get commit SHA for tag %q: %w", tagName, tagErr)
		}
	}

	if foundBranch {
		return branch, tip, nil
	}
	sha, err := commitSHAFromLooseRef(ctx, owner, repo, commitish, ghCli)
	if err != nil {
		return "", "", err
	}
	return "", sha, nil
}

// lookupBranch reports whether target_commitish is a branch.
// The tip is the branch head now. Callers use it only when the release
// tag does not resolve, such as a draft whose tag has not been created.
func lookupBranch(
	ctx context.Context,
	owner string,
	repo string,
	commitish string,
	ghCli *go_github.Client,
) (name string, tip string, found bool, err error) {
	if commitish == "" {
		return "", "", false, nil
	}

	br, res, err := ghCli.Repositories.GetBranch(ctx, owner, repo, commitish, 1)
	if err != nil {
		if res == nil || res.StatusCode != http.StatusNotFound {
			return "", "", false, fmt.Errorf("failed to fetch branch: %w", err)
		}
		return "", "", false, nil
	}

	tip, _ = normalizeCommitSHA(br.GetCommit().GetSHA())
	return br.GetName(), tip, true, nil
}

// commitSHAFromLooseRef resolves a target_commitish that is not a branch.
// A full SHA is kept when the commits API has no object for it. A tag
// name, a short SHA, or a deleted branch name is not a commit id.
func commitSHAFromLooseRef(
	ctx context.Context,
	owner string,
	repo string,
	commitish string,
	ghCli *go_github.Client,
) (string, error) {
	if commitish == "" {
		return "", nil
	}

	sha, err := getCommitSHA(ctx, owner, repo, commitish, ghCli)
	if err == nil {
		return sha, nil
	}
	if !missingGitRef(err) {
		return "", fmt.Errorf("failed to resolve commit %q: %w", commitish, err)
	}
	if full, ok := normalizeCommitSHA(commitish); ok {
		return full, nil
	}
	return "", nil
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
	sha, ok := normalizeCommitSHA(raw)
	if !ok {
		return "", fmt.Errorf("commit lookup for %q returned %q", ref, strings.TrimSpace(raw))
	}
	return sha, nil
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

func normalizeCommitSHA(raw string) (string, bool) {
	sha := strings.ToLower(strings.TrimSpace(raw))
	// GitHub commit ids are SHA-1 (40) or SHA-256 (64).
	if len(sha) != 40 && len(sha) != 64 {
		return "", false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return sha, true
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
