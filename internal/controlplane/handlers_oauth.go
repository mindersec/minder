// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/sqlc-dev/pqtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/oauth2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/auth"
	"github.com/mindersec/minder/internal/auth/jwt"
	mcrypto "github.com/mindersec/minder/internal/crypto"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/logger"
	"github.com/mindersec/minder/internal/providers"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/github/service"
	"github.com/mindersec/minder/internal/providers/manager"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/flags"
	provv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// GetAuthorizationURL returns the URL to redirect the user to for authorization
// and the state to be used for the callback. It accepts a provider string
// and a boolean indicating whether the client is a CLI or web client
// nolint:gocyclo
func (s *Server) GetAuthorizationURL(
	ctx context.Context, req *pb.GetAuthorizationURLRequest,
) (*pb.GetAuthorizationURLResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID

	redirectUrl, err := url.Parse(req.GetRedirectUrl())
	if err != nil || !s.alllowedRedirectURL(redirectUrl) {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid redirect URL")
	}

	var providerName string
	if req.GetContext().GetProvider() == "" {
		providerName = defaultProvider
	} else {
		providerName = req.GetContext().GetProvider()
	}

	providerClass := req.GetProviderClass()
	if providerClass == "" {
		providerClass = providerName
	}

	if providerClass == string(db.ProviderClassDockerhub) &&
		!flags.Bool(ctx, s.featureFlags, flags.DockerHubProvider) {
		return nil, util.UserVisibleError(codes.Unimplemented, "DockerHub provider is not enabled")
	}
	if providerClass == string(db.ProviderClassQuay) &&
		!flags.Bool(ctx, s.featureFlags, flags.QuayProvider) {
		return nil, util.UserVisibleError(codes.Unimplemented, "Quay provider is not enabled")
	}
	if providerClass == string(db.ProviderClassGitlab) &&
		!flags.Bool(ctx, s.featureFlags, flags.GitLabProvider) {
		return nil, util.UserVisibleError(codes.Unimplemented, "GitLab provider is not enabled")
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).Provider = providerName
	logger.BusinessRecord(ctx).Project = projectID

	// get provider info
	providerInfo, err := s.providerManager.GetProviderClassInfo(db.ProviderClass(providerClass))
	if err != nil {
		return nil, providerError(err)
	}

	if !slices.Contains(
		providerInfo.GetSupportedAuthFlows(),
		pb.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
	) &&
		!slices.Contains(providerInfo.GetSupportedAuthFlows(), pb.AuthorizationFlow_AUTHORIZATION_FLOW_GITHUB_APP_FLOW) {
		return nil, util.UserVisibleError(codes.InvalidArgument,
			"provider does not support authorization code flow")
	}

	// Configure tracing
	// trace call to AuthCodeURL
	span := trace.SpanFromContext(ctx)
	span.SetName("server.GetAuthorizationURL")
	span.SetAttributes(attribute.Key("provider").String(providerName))
	defer span.End()

	user, _ := jwt.GetUserClaimFromContext[string](ctx, "gh_id")
	// If the user's token doesn't have gh_id set yet, we'll pass it through for now.
	s.mt.AddTokenOpCount(ctx, "issued", user != "")

	// Generate a random nonce based state
	state, err := mcrypto.GenerateNonce()
	if err != nil {
		return nil, err
	}

	// Delete any existing session state for the project
	err = s.store.DeleteSessionStateByProjectID(ctx, db.DeleteSessionStateByProjectIDParams{
		Provider:  providerName,
		ProjectID: projectID,
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, status.Errorf(codes.Unknown, "error deleting session state: %s", err)
	}

	owner := sql.NullString{
		Valid:  req.GetOwner() != "",
		String: req.GetOwner(),
	}

	var encryptedBytes pqtype.NullRawMessage
	// Empty redirect URL means null string (default condition)
	if req.GetRedirectUrl() != "" {
		encryptedRedirectURL, err := s.cryptoEngine.EncryptString(req.GetRedirectUrl())
		if err != nil {
			return nil, status.Errorf(codes.Internal, "error encrypting redirect URL: %s", err)
		}
		serialized, err := encryptedRedirectURL.Serialize()
		if err != nil {
			return nil, status.Errorf(codes.Internal, "unable to serialize secret: %v", err)
		}
		encryptedBytes = pqtype.NullRawMessage{
			RawMessage: serialized,
			Valid:      true,
		}
	}

	var confBytes []byte
	if conf := req.GetConfig(); conf != nil {
		confBytes, err = conf.MarshalJSON()
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "error marshalling config: %s", err)
		}
	} else {
		confBytes = []byte("{}")
	}

	// Insert the new session state into the database along with the user's project ID
	// retrieved from the JWT token
	_, err = s.store.CreateSessionState(ctx, db.CreateSessionStateParams{
		Provider:          providerName,
		ProjectID:         projectID,
		RemoteUser:        sql.NullString{Valid: user != "", String: user},
		SessionState:      state,
		OwnerFilter:       owner,
		ProviderConfig:    confBytes,
		EncryptedRedirect: encryptedBytes,
	})
	if err != nil {
		return nil, status.Errorf(codes.Unknown, "error inserting session state: %s", err)
	}

	// Create a new OAuth2 config for the given provider
	oauthConfig, err := s.providerAuthManager.NewOAuthConfig(db.ProviderClass(providerClass), req.Cli)
	if err != nil {
		return nil, err
	}

	var authorizationURL string
	if slices.Contains(providerInfo.GetSupportedAuthFlows(), pb.AuthorizationFlow_AUTHORIZATION_FLOW_GITHUB_APP_FLOW) {
		gitHubAppConfig := s.cfg.Provider.GitHubApp
		if gitHubAppConfig == nil || gitHubAppConfig.AppName == "" {
			return nil, status.Errorf(codes.Internal, "error getting GitHub App config: %s", err)
		}
		params := url.Values{
			"state":        []string{state},
			"redirect_uri": []string{gitHubAppConfig.RedirectURI},
		}
		authorizationURL = fmt.Sprintf("%s/apps/%v/installations/new", githubURL, gitHubAppConfig.AppName)
		asURL, err := url.Parse(authorizationURL)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "error parsing URL: %s", err)
		}
		asURL.RawQuery = params.Encode()
		authorizationURL = asURL.String()
	} else if slices.Contains(
		providerInfo.GetSupportedAuthFlows(),
		pb.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
	) {
		authorizationURL = oauthConfig.AuthCodeURL(state, oauth2.AccessTypeOffline)
	}

	// Return the authorization URL and state
	return &pb.GetAuthorizationURLResponse{
		Url:   authorizationURL,
		State: state,
	}, nil
}

func (s *Server) alllowedRedirectURL(redirectUrl *url.URL) bool {
	if redirectUrl == nil || redirectUrl.String() == "" {
		return true // Empty URL is allowed
	}
	if redirectUrl.Hostname() == "localhost" {
		return true
	}
	hostUrl, err := redirectUrl.Parse("/")
	if err != nil {
		return false
	}
	hostUrlString := hostUrl.String()

	providerCfg := s.cfg.Provider

	if providerCfg.GitHub != nil && strings.HasPrefix(providerCfg.GitHub.RedirectURI, hostUrlString) {
		return true
	}
	if providerCfg.GitHubApp != nil && strings.HasPrefix(providerCfg.GitHubApp.RedirectURI, hostUrlString) {
		return true
	}
	if providerCfg.GitLab != nil && strings.HasPrefix(providerCfg.GitLab.RedirectURI, hostUrlString) {
		return true
	}

	if slices.ContainsFunc(s.cfg.HTTPServer.CORS.AllowOrigins, func(u string) bool {
		return u == hostUrlString || u+"/" == hostUrlString
	}) {
		return true
	}

	return false
}

// HandleOAuthCallback handles the OAuth 2.0 authorization code callback from the enrolled
// provider. This function gathers the state from the database and compares it to the state
// passed in. If they match, the provider code is exchanged for a provider token.
// note: this is an HTTP only (not RPC) handler
func (s *Server) HandleOAuthCallback() runtime.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		ctx := r.Context()

		if err := s.processOAuthCallback(ctx, w, r, pathParams); err != nil {
			if httpErr, ok := err.(*httpResponseError); ok {
				httpErr.WriteError(w)
				return
			}
			log.Printf("error handling provider callback: %s", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
}

// HandleGitHubAppCallback handles the authorization callback from the GitHub App. This function validates the
// GitHub user has access to the installation. It also gathers the state from the database and compares it to
// the state passed in, if present. If they match a new GitHub App provider is created with the installation ID.
// note: this is an HTTP only (not RPC) handler
func (s *Server) HandleGitHubAppCallback() runtime.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		ctx := r.Context()

		if err := s.processAppCallback(ctx, w, r, pathParams); err != nil {
			var httpErr *httpResponseError
			if errors.As(err, &httpErr) {
				httpErr.WriteError(w)
				return
			}
			log.Printf("error handling provider callback: %s", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
}

func (s *Server) processOAuthCallback(
	ctx context.Context, w http.ResponseWriter, r *http.Request, pathParams map[string]string,
) error {
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")

	// Configure tracing
	span := trace.SpanFromContext(ctx)
	span.SetName("server.HandleOAuthCallback")
	span.SetAttributes(attribute.Key("code").String(code))
	defer span.End()

	provider := pathParams["provider"]

	stateData, err := s.getValidSessionState(ctx, state)
	if err != nil {
		return fmt.Errorf("error validating session state: %w", err)
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = stateData.ProjectID
	logger.BusinessRecord(ctx).Provider = provider

	token, err := s.exchangeCodeForToken(ctx, db.ProviderClass(provider), code)
	if err != nil {
		return fmt.Errorf("error exchanging code for token: %w", err)
	}

	tokenCred := credentials.NewOAuth2TokenCredential(token.AccessToken)

	// Older enrollments may not have a RemoteUser stored; these should age out fairly quickly.
	s.mt.AddTokenOpCount(ctx, "check", stateData.RemoteUser.Valid)
	err = s.providerAuthManager.ValidateCredentials(
		ctx, db.ProviderClass(provider), tokenCred, manager.WithRemoteUser(stateData.RemoteUser.String))
	if errors.Is(err, service.ErrInvalidTokenIdentity) {
		return newHttpError(http.StatusForbidden, "User token mismatch").SetContents(
			"The provided login token was associated with a different user.")
	}
	if err != nil {
		return fmt.Errorf("error validating provider credentials: %w", err)
	}

	ftoken := &oauth2.Token{
		AccessToken: token.AccessToken,
		TokenType:   token.TokenType,
		// These might be empty and that's fine. We'll only
		// use them if they're present.
		RefreshToken: token.RefreshToken,
		Expiry:       token.Expiry,
	}

	// encode token
	encryptedToken, err := s.cryptoEngine.EncryptOAuthToken(ftoken)
	if err != nil {
		return fmt.Errorf("error encoding token: %w", err)
	}

	// Verify if the token user is a member of the ownerFilter (Organization)
	if stateData.OwnerFilter.Valid {
		err := s.validateOwnerFilter(ctx, token, stateData.OwnerFilter.String)
		if err != nil {
			return err
		}
	}

	var errConfig providers.ErrProviderInvalidConfig

	p, err := s.sessionService.CreateProviderFromSessionState(ctx, db.ProviderClass(provider), &encryptedToken, state)
	if db.ErrIsUniqueViolation(err) {
		// We lost the creation race against a concurrent enrollment of the
		// same provider. The service returns the existing provider alongside
		// the uniqueness error, and the winning flow stored its own access
		// token, so just continue with the existing provider.
		zerolog.Ctx(ctx).Info().Str("provider", provider).Msg("Provider already exists")
		err = nil
	}
	if errors.As(err, &errConfig) {
		return newHttpError(http.StatusBadRequest, "Invalid provider config").SetContents(
			"The provider configuration is invalid: %s", errConfig.Details)
	} else if err != nil {
		return fmt.Errorf("error creating provider: %w", err)
	}

	logger.BusinessRecord(ctx).ProviderID = p.ID

	if stateData.RedirectUrl.Valid || stateData.EncryptedRedirect.Valid {
		redirectURL, err := s.decryptRedirect(&stateData)
		if err != nil {
			return fmt.Errorf("unable to decrypt redirect URL: %w", err)
		}
		//nolint:gosec  // We got the URL from encrypted storage, and validated it before storage
		// see GetAuthorizationURL for validation
		http.Redirect(w, r, redirectURL.String(), http.StatusTemporaryRedirect)
		return nil
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err = w.Write(auth.OAuthSuccessHtml)
	if err != nil {
		return fmt.Errorf("error writing OAuth success page: %w", err)
	}

	return nil
}

func (s *Server) validateOwnerFilter(ctx context.Context, token *oauth2.Token, ownerFilter string) error {
	member, err := s.ghProviders.ValidateOrgMembershipForToken(ctx, token, ownerFilter)
	if err != nil {
		return fmt.Errorf("error checking organization membership: %w", err)
	}

	if !member {
		return newHttpError(http.StatusForbidden, "Invalid OwnerFilter Provided").SetContents(
			"You do not have access to the organization %s, specified in the owner filter."+
				" Please ensure that you are a member of the GitHub organization and try again.", ownerFilter)
	}
	return nil
}

func (s *Server) processAppCallback(
	ctx context.Context, w http.ResponseWriter, r *http.Request, pathParams map[string]string,
) error {
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	setupAction := r.URL.Query().Get("setup_action")
	installationIDParam := r.URL.Query().Get("installation_id")

	// Configure tracing
	span := trace.SpanFromContext(ctx)
	span.SetName("server.HandleGitHubAppCallback")
	span.SetAttributes(attribute.Key("code").String(code))
	defer span.End()

	provider := pathParams["provider"]

	// Telemetry logging
	logger.BusinessRecord(ctx).Provider = provider

	err := validateQueryParameters(setupAction, code, installationIDParam)
	if err != nil {
		return err
	}

	token, err := s.exchangeCodeForToken(ctx, db.ProviderClass(provider), code)
	if err != nil {
		return fmt.Errorf("error exchanging code for token: %w", err)
	}

	installationID, err := strconv.ParseInt(installationIDParam, 10, 64)
	if err != nil {
		return fmt.Errorf("unable to parse installation ID to integer: %v", err)
	}

	err = s.ghProviders.ValidateGitHubInstallationId(ctx, token, installationID)
	if err != nil {
		return newHttpError(http.StatusForbidden, "User installation ID mismatch").SetContents(
			"The GitHub user does not have access to the requested installation.")
	}

	if state != "" {
		stateData, err := s.getValidSessionState(ctx, state)
		if err != nil {
			return fmt.Errorf("error validating session state: %w", err)
		}

		logger.BusinessRecord(ctx).Project = stateData.ProjectID

		var confErr providers.ErrProviderInvalidConfig
		_, err = s.ghProviders.CreateGitHubAppProvider(ctx, *token, stateData, installationID, state)
		if err != nil {
			if errors.As(err, &confErr) {
				return newHttpError(http.StatusBadRequest, "Invalid provider config").SetContents(
					"The provider configuration is invalid: %s", confErr.Details)
			}
			if errors.Is(err, service.ErrInvalidTokenIdentity) {
				return newHttpError(http.StatusForbidden, "User token mismatch").SetContents(
					"The provided login token was associated with a different GitHub user.")
			}
			return fmt.Errorf("error creating GitHub App provider: %w", err)
		}

		if stateData.RedirectUrl.Valid || stateData.EncryptedRedirect.Valid {
			redirectURL, err := s.decryptRedirect(&stateData)
			if err != nil {
				return fmt.Errorf("unable to decrypt redirect URL: %w", err)
			}
			//nolint:gosec  // We got the URL from encrypted storage, and validated it before storage
			// see GetAuthorizationURL for validation
			http.Redirect(w, r, redirectURL.String(), http.StatusTemporaryRedirect)
			return nil
		}
	} else {
		if err := s.handleAppInstallWithoutInvite(ctx, token, installationID); err != nil {
			return fmt.Errorf("error handling app install without invite: %w", err)
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err = w.Write(auth.OAuthSuccessHtml)
	if err != nil {
		return fmt.Errorf("error writing OAuth success page: %w", err)
	}

	return nil
}

func validateQueryParameters(setupAction string, code string, installationIDParam string) error {
	// If a non-owner requests the app installation, we can ignore it, since they don't have permissions to install
	if setupAction == "request" {
		return newHttpError(http.StatusForbidden, "User not owner").SetContents(
			"The installing user must be an owner of the organization where the app is being installed.")
	}

	// Ensure required parameters are present
	if code == "" {
		return newHttpError(http.StatusBadRequest, "Missing authorization code").SetContents(
			"Missing authorization code parameter. Cannot verify the installation.")
	}
	if installationIDParam == "" {
		return newHttpError(http.StatusBadRequest, "Missing installation ID").SetContents(
			"Missing installation ID parameter.")
	}
	return nil
}

func (s *Server) getValidSessionState(ctx context.Context, state string) (db.GetProjectIDBySessionStateRow, error) {
	// Check the nonce to make sure it's valid
	valid, err := mcrypto.IsNonceValid(state, s.cfg.Auth.NoncePeriod)
	if err != nil {
		return db.GetProjectIDBySessionStateRow{}, fmt.Errorf("error checking nonce: %w", err)
	}
	if !valid {
		return db.GetProjectIDBySessionStateRow{}, errors.New("invalid nonce")
	}

	// get projectID from session along with state nonce from the database
	stateData, err := s.store.GetProjectIDBySessionState(ctx, state)
	if err != nil {
		return db.GetProjectIDBySessionStateRow{}, fmt.Errorf("error getting project ID by session state: %w", err)
	}
	return stateData, nil
}

func (s *Server) exchangeCodeForToken(ctx context.Context, providerClass db.ProviderClass, code string) (*oauth2.Token, error) {
	// generate a new OAuth2 config for the given provider
	oauthConfig, err := s.providerAuthManager.NewOAuthConfig(providerClass, true)
	if err != nil {
		return nil, fmt.Errorf("error creating OAuth config: %w", err)
	}
	if oauthConfig == nil {
		return nil, errors.New("oauth2.Config is nil")
	}

	token, err := oauthConfig.Exchange(ctx, code)
	if err != nil {
		if strings.Contains(err.Error(), "bad_verification_code") {
			zerolog.Ctx(ctx).Info().Err(err).Msg("invalid authorization code from exchange")
			return nil, newHttpError(http.StatusBadRequest, "Invalid authorization code").SetContents(
				"The verification code is invalid or has expired. Please retry the authorization process.")
		}
		return nil, fmt.Errorf("error exchanging code for token: %w", err)
	}
	return token, nil
}

func (s *Server) handleAppInstallWithoutInvite(ctx context.Context, token *oauth2.Token, installationID int64) error {
	// We weren't expecting this install, maybe it matches an existing user
	// and we'll create a new project to match.
	zerolog.Ctx(ctx).Info().Int64("install", installationID).Msg("Unmatched GitHub App install, trying to create project")
	userID, err := s.ghClient.GetUserIdFromToken(ctx, token)
	if err != nil || userID == nil || *userID == 0 {
		return fmt.Errorf("error getting user ID from token: %w", err)
	}

	_, err = db.WithTransaction(s.store, func(qtx db.ExtendQuerier) (*db.Project, error) {
		return s.ghProviders.CreateGitHubAppWithoutInvitation(ctx, qtx, *userID, installationID)
	})
	return err
}

// StoreProviderToken stores the provider token for a project
func (s *Server) StoreProviderToken(
	ctx context.Context, in *pb.StoreProviderTokenRequest,
) (*pb.StoreProviderTokenResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID
	providerName := entityCtx.Provider.Name

	if providerName == "" {
		return nil, util.UserVisibleError(codes.InvalidArgument, "provider name is required")
	}

	provider, err := s.providerStore.GetByNameInSpecificProject(ctx, projectID, providerName)
	if err != nil {
		return nil, providerError(err)
	}

	if !slices.Contains(provider.AuthFlows, db.AuthorizationFlowUserInput) {
		return nil, util.UserVisibleError(codes.InvalidArgument,
			"provider does not support token enrollment")
	}

	// validate token
	// GitHub's credential checker accepts only an OAuth2 token credential.
	// Other user-input providers accept the raw token string, so only GitHub is wrapped.
	var cred provv1.Credential = in.AccessToken
	if provider.Class == db.ProviderClassGithub {
		cred = credentials.NewOAuth2TokenCredential(in.AccessToken)
	}
	err = s.providerAuthManager.ValidateCredentials(ctx, provider.Class, cred)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid token provided: %v", err)
	}

	ftoken := &oauth2.Token{
		AccessToken:  in.AccessToken,
		RefreshToken: "",
	}

	// encode token
	encryptedToken, err := s.cryptoEngine.EncryptOAuthToken(ftoken)
	if err != nil {
		return nil, err
	}

	serialized, err := encryptedToken.Serialize()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "error serializing secret: %s", err)
	}

	// additionally, add an owner
	var owner sql.NullString
	if in.Owner == nil {
		owner = sql.NullString{Valid: false}
	} else {
		owner = sql.NullString{String: *in.Owner, Valid: true}
	}

	_, err = s.store.UpsertAccessToken(ctx, db.UpsertAccessTokenParams{
		ProjectID:   projectID,
		Provider:    provider.Name,
		OwnerFilter: owner,
		EncryptedAccessToken: pqtype.NullRawMessage{
			RawMessage: serialized,
			Valid:      true,
		},
	})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "error storing access token: %v", err)
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).ProviderID = provider.ID
	logger.BusinessRecord(ctx).Project = projectID

	return &pb.StoreProviderTokenResponse{}, nil
}

// VerifyProviderTokenFrom verifies the provider token since a timestamp
// Deprecated: Use VerifyProviderCredential instead
func (s *Server) VerifyProviderTokenFrom(
	ctx context.Context, in *pb.VerifyProviderTokenFromRequest,
) (*pb.VerifyProviderTokenFromResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID
	providerName := entityCtx.Provider.Name

	// Telemetry logging
	logger.BusinessRecord(ctx).Provider = in.GetContext().GetProvider()
	logger.BusinessRecord(ctx).Project = projectID

	if providerName == "" {
		return nil, util.UserVisibleError(codes.InvalidArgument, "provider name is required")
	}

	// Provider Enroll probes this endpoint to see whether the provider has
	// been set up.  GitHub Apps don't create a provider row until it the
	// install for a particular app has been created, so return "not ready"
	// in the meantime.
	if in.GetContext().GetProvider() == string(db.ProviderClassGithubApp) {
		// TODO: factor this into a method someplace better.

		// We don't know which app the user is trying to register, but see if there's
		// a recently-created one.
		prov, err := s.store.FindProviders(ctx, db.FindProvidersParams{
			Projects: []uuid.UUID{projectID},
			Trait: db.NullProviderType{
				ProviderType: db.ProviderTypeGithub,
				Valid:        true,
			},
		})
		if err != nil {
			return nil, status.Errorf(codes.Internal, "error finding GitHub App provider: %v", err)
		}
		for _, p := range prov {
			// Recently-created, let's use it.
			if p.Class == db.ProviderClassGithubApp && p.CreatedAt.After(in.GetTimestamp().AsTime()) {
				return &pb.VerifyProviderTokenFromResponse{Status: "OK"}, nil
			}
		}
		// Try again later
		return &pb.VerifyProviderTokenFromResponse{Status: "KO"}, nil
	}

	provider, err := s.providerStore.GetByNameInSpecificProject(ctx, projectID, providerName)
	if err != nil {
		return nil, providerError(err)
	}

	logger.BusinessRecord(ctx).ProviderID = provider.ID

	// check if a token has been created since timestamp
	_, err = s.store.GetAccessTokenSinceDate(ctx,
		db.GetAccessTokenSinceDateParams{Provider: provider.Name, ProjectID: projectID, UpdatedAt: in.Timestamp.AsTime()})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &pb.VerifyProviderTokenFromResponse{Status: "KO"}, nil
		}
		return nil, status.Errorf(codes.Internal, "error getting access token: %v", err)
	}

	return &pb.VerifyProviderTokenFromResponse{Status: "OK"}, nil
}

// VerifyProviderCredential verifies the provider credential has been created for the matching enrollment nonce
func (s *Server) VerifyProviderCredential(
	ctx context.Context, in *pb.VerifyProviderCredentialRequest,
) (*pb.VerifyProviderCredentialResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID

	enrollmentNonce := in.EnrollmentNonce

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = projectID

	// check if a token has been created matching the nonce
	accessToken, err := s.store.GetAccessTokenByEnrollmentNonce(ctx, db.GetAccessTokenByEnrollmentNonceParams{
		ProjectID:       projectID,
		EnrollmentNonce: sql.NullString{Valid: true, String: enrollmentNonce},
	})

	if err == nil {
		return &pb.VerifyProviderCredentialResponse{
			Created:      true,
			ProviderName: accessToken.Provider,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, status.Errorf(codes.Internal, "error getting access token: %v", err)
	}

	// if there's no token, check for an installation ID
	installation, err := s.store.GetInstallationIDByEnrollmentNonce(ctx,
		db.GetInstallationIDByEnrollmentNonceParams{
			ProjectID: uuid.NullUUID{
				Valid: true,
				UUID:  projectID,
			},
			EnrollmentNonce: sql.NullString{Valid: true, String: enrollmentNonce},
		},
	)

	if err == nil {
		provider, err := s.providerStore.GetByID(ctx, installation.ProviderID.UUID)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "error getting provider: %v", err)
		}
		return &pb.VerifyProviderCredentialResponse{
			Created:      true,
			ProviderName: provider.Name,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, status.Errorf(codes.Internal, "error getting installation ID: %v", err)
	}

	return &pb.VerifyProviderCredentialResponse{Created: false}, nil
}

type httpResponseError struct {
	statusCode   int
	short        string
	pageContents string
}

func newHttpError(statusCode int, short string) *httpResponseError {
	return &httpResponseError{
		statusCode:   statusCode,
		short:        short,
		pageContents: "An unknown error occurred",
	}
}

func (e *httpResponseError) SetContents(contents string, args ...any) *httpResponseError {
	e.pageContents = fmt.Sprintf(contents, args...)
	return e
}

// Error implements error
func (e *httpResponseError) Error() string {
	return fmt.Sprintf("HTTP error: %d %s", e.statusCode, e.short)
}

func (e *httpResponseError) WriteError(w http.ResponseWriter) {
	http.Error(w, e.pageContents, e.statusCode)
}

func (s *Server) decryptRedirect(stateData *db.GetProjectIDBySessionStateRow) (*url.URL, error) {
	var err error
	// TODO: get rid of this once we migrate all secrets to use the new structure
	var encryptedData mcrypto.EncryptedData
	if stateData.EncryptedRedirect.Valid {
		encryptedData, err = mcrypto.DeserializeEncryptedData(stateData.EncryptedRedirect.RawMessage)
		if err != nil {
			return nil, err
		}
	} else if stateData.RedirectUrl.Valid {
		encryptedData = mcrypto.NewBackwardsCompatibleEncryptedData(stateData.RedirectUrl.String)
	} else {
		return nil, fmt.Errorf("no secret found in session data for provider %s", stateData.Provider)
	}
	redirectUrl, err := s.cryptoEngine.DecryptString(encryptedData)
	if err != nil {
		return nil, fmt.Errorf("error decrypting redirect URL: %w", err)
	}
	parsedURL, err := url.Parse(redirectUrl)
	if err != nil {
		return nil, fmt.Errorf("error parsing redirect URL: %w", err)
	}
	return parsedURL, nil
}
