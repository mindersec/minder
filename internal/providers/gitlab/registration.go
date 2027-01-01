// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	gitlab "gitlab.com/gitlab-org/api/client-go"

	"github.com/mindersec/minder/internal/providers/gitlab/webhooksecret"
	"github.com/mindersec/minder/internal/util/ptr"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// RegisterEntity implements the Provider interface
func (c *gitlabClient) RegisterEntity(
	ctx context.Context, entType minderv1.Entity, props *properties.Properties,
) (*properties.Properties, error) {
	if !c.SupportsEntity(entType) {
		return nil, provifv1.ErrUnsupportedEntity
	}

	if entType != minderv1.Entity_ENTITY_REPOSITORIES {
		// We only explicitly register repositories
		// Pull requests are handled via origination
		return props, nil
	}

	upstreamID := props.GetProperty(properties.PropertyUpstreamID).GetString()
	if upstreamID == "" {
		return nil, errors.New("missing upstream ID")
	}

	if err := c.cleanUpStaleWebhooks(ctx, upstreamID); err != nil {
		// This is a non-fatal error and may be transient. We log it and
		// continue with the registration.
		zerolog.Ctx(ctx).Error().
			Str("upstreamID", upstreamID).
			Str("provider-class", Class).
			Err(err).Msg("failed to clean up stale webhooks")
	}

	whprops, err := c.createWebhook(ctx, upstreamID)
	if err != nil {
		zerolog.Ctx(ctx).Error().
			Str("upstreamID", upstreamID).
			Str("provider-class", Class).
			Err(err).Msg("failed to create webhook")
		return nil, errors.New("failed to create webhook")
	}

	return props.Merge(whprops), nil
}

// DeregisterEntity implements the Provider interface
func (c *gitlabClient) DeregisterEntity(
	ctx context.Context, entType minderv1.Entity, props *properties.Properties,
) error {
	if !c.SupportsEntity(entType) {
		return errors.New("unsupported entity type")
	}

	if entType != minderv1.Entity_ENTITY_REPOSITORIES {
		// Only repositories are explicitly registered with webhooks.
		// Pull requests and releases are handled via origination.
		return nil
	}

	upstreamID := props.GetProperty(properties.PropertyUpstreamID).GetString()
	if upstreamID == "" {
		return errors.New("missing upstream ID")
	}

	hookID := props.GetProperty(RepoPropertyHookID).GetString()
	if hookID == "" {
		return errors.New("missing hook ID")
	}

	if err := c.deleteWebhook(ctx, upstreamID, hookID); err != nil {
		// There is already enough context in the error message
		return err
	}

	return nil
}

func (c *gitlabClient) createWebhook(ctx context.Context, upstreamID string) (*properties.Properties, error) {
	createHookPath, err := url.JoinPath("projects", url.PathEscape(upstreamID), "hooks")
	if err != nil {
		return nil, fmt.Errorf("failed to join URL path for hooks: %w", err)
	}

	hookUUID := uuid.New()
	webhookUniqueURL, err := url.JoinPath(c.webhookURL, hookUUID.String())
	if err != nil {
		return nil, fmt.Errorf("failed to join URL path for webhook: %w", err)
	}

	sec, err := webhooksecret.New(c.currentWebhookSecret, hookUUID.String())
	if err != nil {
		return nil, fmt.Errorf("failed to create webhook secret: %w", err)
	}

	trve := ptr.Ptr(true)
	hreq := &gitlab.AddProjectHookOptions{
		URL:                   &webhookUniqueURL,
		Token:                 &sec,
		PushEvents:            trve,
		TagPushEvents:         trve,
		MergeRequestsEvents:   trve,
		ReleasesEvents:        trve,
		EnableSSLVerification: trve,
	}

	hook, err := c.doCreateWebhook(ctx, createHookPath, hreq)
	if err != nil {
		return nil, fmt.Errorf("failed to create webhook: %w", err)
	}

	outProps := properties.NewProperties(map[string]interface{}{
		// we store as string to avoid any type issues. Note that we
		// need to retrieve it as a string as well.
		RepoPropertyHookID:  fmt.Sprintf("%d", hook.ID),
		RepoPropertyHookURL: hook.URL,
	})

	return outProps, nil
}

func (c *gitlabClient) doCreateWebhook(
	ctx context.Context, createHookPath string, hreq *gitlab.AddProjectHookOptions,
) (*gitlab.ProjectHook, error) {
	req, err := c.NewRequest(http.MethodPost, createHookPath, hreq)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get projects: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	hook := &gitlab.ProjectHook{}
	if err := json.NewDecoder(resp.Body).Decode(hook); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return hook, nil
}

func (c *gitlabClient) deleteWebhook(ctx context.Context, upstreamID, hookID string) error {
	deleteHookPath, err := url.JoinPath("projects", url.PathEscape(upstreamID), "hooks", url.PathEscape(hookID))
	if err != nil {
		return fmt.Errorf("failed to join URL path for hook: %w", err)
	}

	if err := c.doDeleteWebhook(ctx, deleteHookPath); err != nil {
		return fmt.Errorf("failed to delete webhook: %w", err)
	}

	return nil
}

func (c *gitlabClient) doDeleteWebhook(ctx context.Context, deleteHookPath string) error {
	req, err := c.NewRequest(http.MethodDelete, deleteHookPath, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.Do(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to get projects: %w", err)
	}
	defer resp.Body.Close()

	// A hook that is already gone is the desired end state.
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}

	return &httpStatusError{statusCode: resp.StatusCode}
}

// httpStatusError is returned when the GitLab API responds with an unexpected
// HTTP status.
type httpStatusError struct {
	statusCode int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("unexpected status code: %d", e.statusCode)
}

// IsAuthorizationError reports whether err was caused by GitLab rejecting the
// request as unauthorized or forbidden, for example because the provider's
// credentials were revoked.
func IsAuthorizationError(err error) bool {
	var statusErr *httpStatusError
	if !errors.As(err, &statusErr) {
		return false
	}

	return statusErr.statusCode == http.StatusUnauthorized ||
		statusErr.statusCode == http.StatusForbidden
}

func (c *gitlabClient) cleanUpStaleWebhooks(ctx context.Context, upstreamID string) error {
	getHooksPath, err := url.JoinPath("projects", url.PathEscape(upstreamID), "hooks")
	if err != nil {
		return fmt.Errorf("failed to join URL path for hooks: %w", err)
	}

	hooks, err := restGetPaginated[*gitlab.ProjectHook](ctx, c, getHooksPath)
	if err != nil {
		return fmt.Errorf("failed to get webhooks: %w", err)
	}

	for _, hook := range hooks {
		if strings.HasPrefix(hook.URL, c.webhookURL) {
			if err := c.deleteWebhook(ctx, upstreamID, fmt.Sprintf("%d", hook.ID)); err != nil {
				return fmt.Errorf("failed to delete webhook: %w", err)
			}
		}
	}

	return nil
}
