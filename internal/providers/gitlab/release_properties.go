// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/rs/zerolog"
	gitlablib "gitlab.com/gitlab-org/api/client-go"
	"golang.org/x/mod/semver"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func (c *gitlabClient) getPropertiesForRelease(
	ctx context.Context, getByProps *properties.Properties,
) (*properties.Properties, error) {
	uid, err := getByProps.GetProperty(properties.PropertyUpstreamID).AsString()
	if err != nil {
		return nil, fmt.Errorf("upstream ID not found or invalid: %w", err)
	}

	pid, err := getByProps.GetProperty(ReleasePropertyProjectID).AsString()
	if err != nil {
		return nil, fmt.Errorf("project ID not found or invalid: %w", err)
	}

	releaseTagName, err := getByProps.GetProperty(ReleasePropertyTag).AsString()
	if err != nil {
		return nil, fmt.Errorf("tag name not found or invalid: %w", err)
	}

	releasePath, err := url.JoinPath("projects", url.PathEscape(pid), "releases", url.PathEscape(releaseTagName))
	if err != nil {
		return nil, fmt.Errorf("failed to join URL path for release using upstream ID: %w", err)
	}

	// NOTE: We're not using github.com/xanzy/go-gitlab to do the actual
	// request here because of the way they form authentication for requests.
	// It would be ideal to use it, so we should consider contributing and making
	// that part more pluggable.
	req, err := c.NewRequest(http.MethodGet, releasePath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for release using upstream ID: %w", err)
	}

	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get release using upstream ID: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return nil, provifv1.ErrEntityNotFound
		}

		return nil, fmt.Errorf("failed to get release using upstream ID: %s", resp.Status)
	}

	release := &gitlablib.Release{}
	if err := json.NewDecoder(resp.Body).Decode(release); err != nil {
		return nil, fmt.Errorf("failed to decode response for release using upstream ID: %w", err)
	}

	proj, err := c.getGitLabProject(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("failed to get project: %w", err)
	}

	// Get the commit refs for the release
	refs, err := c.getCommitBranchRefs(ctx, pid, release.Commit.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get commit refs: %w", err)
	}

	if len(refs) == 0 {
		return nil, fmt.Errorf("no commit refs found for release")
	}

	// try to guess the branch from the commit refs
	branch := guessBranchFromCommitRefs(refs, release.TagName)

	outProps := gitlabReleaseToProperties(uid, releaseTagName, proj, branch)

	return outProps, nil
}

// getCommitBranchRefs lists the branches that contain the commit.
// GitLab's default page is 20 refs. Further pages are named by X-Next-Page.
func (c *gitlabClient) getCommitBranchRefs(
	ctx context.Context, projID string, commitID string,
) ([]*gitlablib.CommitRef, error) {
	commitRefsPath, err := url.JoinPath(
		"projects", url.PathEscape(projID), "repository", "commits", url.PathEscape(commitID), "refs",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to join URL path for commit refs: %w", err)
	}

	// JoinPath's result has no query. The page parameters are appended
	// as a string so the escaped project id and commit id stay as they are.
	var all []*gitlablib.CommitRef
	page := 1
	for range maxPages {
		query := url.Values{}
		query.Set("type", "branch")
		query.Set("per_page", strconv.Itoa(perPage))
		query.Set("page", strconv.Itoa(page))

		refs, nextPage, err := c.fetchCommitRefsPage(ctx, commitRefsPath+"?"+query.Encode())
		if err != nil {
			// A branch on a page we failed to read is not safe to ignore.
			// Guessing from the earlier pages would publish the wrong one.
			return nil, err
		}
		all = append(all, refs...)

		// A missing, malformed, or non-advancing next page ends the listing,
		// as it does in restGetPaginated.
		next, err := strconv.Atoi(nextPage)
		if len(refs) == 0 || err != nil || next <= page {
			return all, nil
		}
		page = next
	}

	return nil, fmt.Errorf("failed to get commit refs: too many pages (limit %d)", maxPages)
}

func (c *gitlabClient) fetchCommitRefsPage(
	ctx context.Context, pagePath string,
) ([]*gitlablib.CommitRef, string, error) {
	var resp *http.Response
	err := backoff.RetryNotify(
		func() error {
			req, err := c.NewRequest(http.MethodGet, pagePath, nil)
			if err != nil {
				return fmt.Errorf("failed to create request for commit refs: %w", err)
			}

			r, err := c.Do(ctx, req)
			if err != nil {
				return fmt.Errorf("failed to get commit refs: %w", err)
			}

			if r.StatusCode != http.StatusOK {
				// Close the body of failed attempts so the connection isn't
				// leaked when we retry (or give up).
				_ = r.Body.Close()
				return fmt.Errorf("failed to get commit refs: HTTP Status %d", r.StatusCode)
			}

			resp = r
			return nil
		},
		backoff.WithMaxRetries(backoff.NewExponentialBackOff(), 5),
		func(err error, _ time.Duration) {
			zerolog.Ctx(ctx).Debug().Err(err).Msg("failed to get commit refs, retrying")
		})
	if err != nil {
		return nil, "", fmt.Errorf("failed to get commit refs: %w", err)
	}

	defer resp.Body.Close()

	nextPage := resp.Header.Get(nextPageHeader)
	commitRefs := []*gitlablib.CommitRef{}
	if err := json.NewDecoder(resp.Body).Decode(&commitRefs); err != nil {
		return nil, "", fmt.Errorf("failed to decode response for commit refs: %w", err)
	}

	return commitRefs, nextPage, nil
}

func releaseEntityV1FromProperties(props *properties.Properties) (*minderv1.EntityInstance, error) {
	// validation
	_, err := props.GetProperty(properties.PropertyUpstreamID).AsString()
	if err != nil {
		return nil, fmt.Errorf("upstream ID not found or invalid: %w", err)
	}

	_, err = props.GetProperty(ReleasePropertyProjectID).AsString()
	if err != nil {
		return nil, fmt.Errorf("project ID not found or invalid: %w", err)
	}

	_, err = props.GetProperty(ReleasePropertyBranch).AsString()
	if err != nil {
		return nil, fmt.Errorf("branch not found or invalid: %w", err)
	}

	if _, err = props.GetProperty(RepoPropertyNamespace).AsString(); err != nil {
		return nil, fmt.Errorf("namespace not found or invalid: %w", err)
	}

	if _, err = props.GetProperty(RepoPropertyProjectName).AsString(); err != nil {
		return nil, fmt.Errorf("project name not found or invalid: %w", err)
	}

	name, err := getReleaseNameFromProperties(props)
	if err != nil {
		return nil, fmt.Errorf("failed to get release name: %w", err)
	}

	return &minderv1.EntityInstance{
		Type:       minderv1.Entity_ENTITY_RELEASE,
		Name:       name,
		Properties: props.ToProtoStruct(),
	}, nil
}

func getReleaseNameFromProperties(props *properties.Properties) (string, error) {
	branch, err := props.GetProperty(ReleasePropertyTag).AsString()
	if err != nil {
		return "", fmt.Errorf("branch not found or invalid: %w", err)
	}

	ns, err := props.GetProperty(RepoPropertyNamespace).AsString()
	if err != nil {
		return "", fmt.Errorf("namespace not found or invalid: %w", err)
	}

	projName, err := props.GetProperty(RepoPropertyProjectName).AsString()
	if err != nil {
		return "", fmt.Errorf("project name not found or invalid: %w", err)
	}

	return formatReleaseName(ns, projName, branch), nil
}

func gitlabReleaseToProperties(
	releaseID string, releaseTag string, proj *gitlablib.Project, branch string,
) *properties.Properties {
	ns, err := getGitlabProjectNamespace(proj)
	if err != nil {
		zerolog.Ctx(context.Background()).Error().Err(err).Msg("failed to get namespace")
		return properties.NewProperties(map[string]interface{}{})
	}

	projName := proj.Name

	return properties.NewProperties(map[string]interface{}{
		properties.PropertyUpstreamID: releaseID,
		ReleasePropertyProjectID:      FormatRepositoryUpstreamID(proj.ID),
		ReleasePropertyTag:            releaseTag,
		ReleasePropertyBranch:         branch,
		RepoPropertyNamespace:         ns,
		RepoPropertyProjectName:       projName,
	})
}

func guessBranchFromCommitRefs(refs []*gitlablib.CommitRef, tagName string) string {
	if len(refs) == 1 {
		return refs[0].Name
	}

	for _, ref := range refs {
		// simple, if the ref name is the same as the tag name, return it
		if ref.Name == tagName {
			return ref.Name
		}

		// if the ref name starts with release, return it
		if strings.HasPrefix(ref.Name, "release-") || strings.HasPrefix(ref.Name, "release/") {
			return ref.Name
		}

		// semver - match major and minor versions
		if semver.IsValid(ref.Name) && semver.IsValid(tagName) {
			if semver.Major(ref.Name) == semver.Major(tagName) {
				return ref.Name
			}
		}

		// if the ref name starts with the tag name, return it
		if strings.HasPrefix(ref.Name, tagName) {
			return ref.Name
		}

		if strings.HasPrefix(tagName, ref.Name) {
			return ref.Name
		}

		// if it's `main` or `master`, return it
		if ref.Name == "main" || ref.Name == "master" {
			return ref.Name
		}
	}

	// If we can't find a match, just return the first ref
	return refs[0].Name
}

func formatReleaseName(ns, projName, branch string) string {
	return fmt.Sprintf("%s/%s/%s", ns, projName, branch)
}
