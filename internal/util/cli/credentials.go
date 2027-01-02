// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	oidcclient "github.com/zitadel/oidc/v3/pkg/client"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	clientconfig "github.com/mindersec/minder/pkg/config/client"
)

// MinderAuthTokenEnvVar is the environment variable for the minder auth token
//
//nolint:gosec // This is not a hardcoded credential
const MinderAuthTokenEnvVar = "MINDER_AUTH_TOKEN"

// GitHubActionsEndpoint is the environment variable GitHub uses to signal the
// endpoint for GitHub Actions OIDC token requests
const GitHubActionsEndpoint = "ACTIONS_ID_TOKEN_REQUEST_URL"

// GitHubActionsTokenEnv is the environment variable GitHub uses to authenticate
// the calls to the GitHubActionsEndpoint
const GitHubActionsTokenEnv = "ACTIONS_ID_TOKEN_REQUEST_TOKEN"

// RefreshTokenHint is the RFC 7009 token_type_hint value for refresh and offline tokens.
const RefreshTokenHint = "refresh_token"

// ErrGettingRefreshToken is an error for when we can't get a refresh token
var ErrGettingRefreshToken = errors.New("error refreshing credentials")

// HttpClientTimeout is the duration after which HTTP clients used for
// authentication calls time out.
var httpClientTimeout = 30 * time.Second

// ErrMissingOIDCEndpoint is returned when the identity provider's discovery
// document does not advertise an endpoint the CLI needs.
var ErrMissingOIDCEndpoint = errors.New("OIDC discovery document is missing a required endpoint")

// ErrTokenRevocationRejected is returned when the revocation endpoint answers
// with a non-success status.
var ErrTokenRevocationRejected = errors.New("token revocation rejected")

// OpenIdCredentials is a struct to hold the access and refresh tokens
//
//nolint:gosec // These fields intentionally hold credential information for serialization
type OpenIdCredentials struct {
	AccessToken          string    `json:"access_token"`
	RefreshToken         string    `json:"refresh_token"`
	AccessTokenExpiresAt time.Time `json:"expiry"`
}

func getCredentialsPath(serverAddress string, create bool) (string, error) {
	cfgPath, err := GetConfigDirPath()
	if err != nil {
		return "", fmt.Errorf("error getting config path: %v", err)
	}

	// Prefer the server address if presentAn
	preferredFile := filepath.Join(cfgPath, strings.ReplaceAll(serverAddress, ":", "_")+".json")
	if create {
		return preferredFile, nil
	}
	fi, err := os.Stat(preferredFile)
	if err == nil && fi.Mode().IsRegular() {
		return preferredFile, nil
	}

	// Legacy path -- read non-server-specific credentials if no server-specific file exists
	filePath := filepath.Join(cfgPath, "credentials.json")
	return filePath, nil
}

// JWTTokenCredentials is a helper struct for grpc
type JWTTokenCredentials struct {
	accessToken string
}

// GetRequestMetadata implements the PerRPCCredentials interface.
func (jwt JWTTokenCredentials) GetRequestMetadata(_ context.Context, _ ...string) (map[string]string, error) {
	return map[string]string{
		"authorization": "Bearer " + string(jwt.accessToken),
	}, nil
}

// RequireTransportSecurity implements the PerRPCCredentials interface.
func (JWTTokenCredentials) RequireTransportSecurity() bool {
	return false
}

// GetGrpcConnection is a helper for getting a testing connection for grpc
func GetGrpcConnection(
	cmd *cobra.Command,
	cfg clientconfig.GRPCClientConfig,
	issuerUrl string, realm string, clientId string,
	opts ...grpc.DialOption) (
	*grpc.ClientConn, error,
) {
	opts = append(opts, cfg.TransportCredentialsOption())

	// read credentials
	token := ""
	if os.Getenv(MinderAuthTokenEnvVar) != "" {
		token = os.Getenv(MinderAuthTokenEnvVar)
	} else if os.Getenv(GitHubActionsTokenEnv) != "" {
		var err error
		token, err = GetTokenFromGitHub()
		if err != nil {
			return nil, fmt.Errorf("could not fetch GitHub Actions token: %w", err)
		}
	} else {
		t, err := GetToken(cmd, cfg.GetGRPCAddress(), opts, issuerUrl, realm, clientId)
		if err == nil {
			token = t
		} else {
			return nil, err
		}
	}

	opts = append(opts, grpc.WithPerRPCCredentials(JWTTokenCredentials{accessToken: token}))

	// generate credentials
	conn, err := grpc.NewClient(cfg.GetGRPCAddress(), opts...)
	if err != nil {
		return nil, fmt.Errorf("error connecting to gRPC server: %v", err)
	}

	return conn, nil
}

// SaveCredentials saves the credentials to a file
func SaveCredentials(serverAddress string, tokens OpenIdCredentials) (string, error) {
	// marshal the credentials to json
	//nolint:gosec // Yes, we're storing credentials on disk.  This is intentional for usability.
	credsJSON, err := json.Marshal(tokens)
	if err != nil {
		return "", fmt.Errorf("error marshaling credentials: %v", err)
	}

	filePath, err := getCredentialsPath(serverAddress, true)
	if err != nil {
		return "", fmt.Errorf("error getting credentials path: %v", err)
	}

	err = os.MkdirAll(filepath.Dir(filePath), 0o750)
	if err != nil {
		return "", fmt.Errorf("error creating directory: %v", err)
	}

	// Write the JSON data to the file
	err = os.WriteFile(filePath, credsJSON, 0o600)
	if err != nil {
		return "", fmt.Errorf("error writing credentials to file: %v", err)
	}
	return filePath, nil
}

// RemoveCredentials removes the local credentials file
func RemoveCredentials(serverAddress string) error {
	filePath, err := getCredentialsPath(serverAddress, false)
	if err != nil {
		return fmt.Errorf("error getting credentials path: %v", err)
	}

	err = os.Remove(filePath)
	if err != nil {
		return fmt.Errorf("error removing credentials file: %v", err)
	}
	return nil
}

// GetToken retrieves the access token from the credentials file and refreshes it if necessary
func GetToken(
	cmd *cobra.Command,
	serverAddress string,
	opts []grpc.DialOption,
	issuerUrl string,
	realm string,
	clientId string,
) (string, error) {
	refreshLimit := 10 * time.Second
	creds, err := LoadCredentials(serverAddress)
	// If the credentials file doesn't exist, proceed as if it were empty (zero default)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("error loading credentials: %w", err)
	}
	needsRefresh := time.Now().Add(refreshLimit).After(creds.AccessTokenExpiresAt)

	if needsRefresh {
		realmUrl, err := GetRealmUrl(cmd, serverAddress, opts, issuerUrl, realm)
		if err != nil {
			return "", fmt.Errorf("error building realm URL: %w", err)
		}
		// A command that was not run through Execute has no context.
		ctx := cmp.Or(cmd.Context(), context.Background())
		disc, err := DiscoverOIDCConfig(ctx, realmUrl, nil)
		if err != nil {
			return "", fmt.Errorf("error discovering OIDC endpoints: %w", err)
		}
		if disc.TokenEndpoint == "" {
			return "", fmt.Errorf("%w: token_endpoint", ErrMissingOIDCEndpoint)
		}
		updatedCreds, err := RefreshCredentials(serverAddress, creds.RefreshToken, disc.TokenEndpoint, clientId)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrGettingRefreshToken, err)
		}
		return updatedCreds.AccessToken, nil
	}

	return creds.AccessToken, nil
}

//nolint:gosec // These exported names are intentionally used to decode secret credentials
type refreshTokenResponse struct {
	AccessToken          string `json:"access_token"`
	RefreshToken         string `json:"refresh_token"`
	AccessTokenExpiresIn int    `json:"expires_in"`
	// These will be present if there's an error
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// GetRealmUrl determines the authentication realm URL, preferring to fetch it from
// the server headers using the minder.v1.UserService.GetUser method (and extracting
// the realm from the "WWW-Authenticate" header), but falling back to static
// configuration if that fails.
func GetRealmUrl(
	cmd *cobra.Command, serverAddress string, opts []grpc.DialOption, issuerUrl string, realm string) (string, error) {
	// Try making an unauthenticated call to get the "WWW-Authenticate" header
	conn, err := grpc.NewClient(serverAddress, opts...)
	if err == nil {
		// Not much we can do about the error, and we'll exit soon anyway, since this is client code.
		defer func() { _ = conn.Close() }()
		client := minderv1.NewUserServiceClient(conn)
		var headers metadata.MD
		_, err = client.GetUser(context.Background(), &minderv1.GetUserRequest{}, grpc.Header(&headers))
		if err != nil && status.Code(err) == codes.Unauthenticated {
			wwwAuthenticate := headers.Get("www-authenticate")
			if len(wwwAuthenticate) > 0 && wwwAuthenticate[0] != "" {
				authRealm := extractWWWAuthenticateRealm(wwwAuthenticate[0])
				if authRealm != "" {
					return authRealm, nil
				}
			}
		}
		// Unable to get the header, fall back to static configuration
	}

	cmd.PrintErrf("Unable to fetch WWW-Authenticate header (%s), falling back on static configuration\n", err)
	parsedURL, err := url.Parse(issuerUrl)
	if err != nil {
		return "", fmt.Errorf("error parsing issuer URL: %w", err)
	}
	// Callers run OIDC discovery against this URL, which requires it to match the issuer
	// in the provider's discovery document exactly. If issuer_url is an internal address
	// that differs from the provider's public issuer, discovery fails with
	// oidc.ErrIssuerInvalid instead of sending tokens to an unverified issuer.
	return parsedURL.JoinPath("realms", realm).String(), nil
}

// Parser for https://httpwg.org/specs/rfc9110.html#auth.params
func extractWWWAuthenticateRealm(header string) string {
	if !strings.HasPrefix(header, "Bearer ") {
		return ""
	}
	header = strings.TrimPrefix(header, "Bearer ")
	// Extract the realm from the "WWW-Authenticate" header
	for _, part := range strings.Split(header, ",") {
		parts := strings.SplitN(part, "=", 2)
		key := strings.TrimSpace(parts[0])
		if key == "realm" && len(parts) == 2 {
			realm := strings.TrimSpace(parts[1])
			if strings.HasPrefix(realm, `"`) && strings.HasSuffix(realm, `"`) {
				realm = realm[1 : len(realm)-1]
			}
			return realm
		}
	}
	return ""
}

// GetTokenFromGitHub uses the GitHub $ACTIONS_ID_TOKEN_REQUEST_URL to fetch
// an OIDC token from GitHub which can be used to authenticate to Minder if the
// machine_accounts flag is enabled.
func GetTokenFromGitHub() (string, error) {
	requestURL := os.Getenv(GitHubActionsEndpoint)
	requestToken := os.Getenv(GitHubActionsTokenEnv)
	if requestURL == "" || requestToken == "" {
		return "", fmt.Errorf("missing %s or %s environment variables", GitHubActionsEndpoint, GitHubActionsTokenEnv)
	}

	// Add audience=minder to the query params
	u, err := url.Parse(requestURL)
	if err != nil {
		return "", fmt.Errorf("cannot parse URL %q: %w", requestURL, err)
	}
	q := u.Query()
	q.Set("audience", "minder")
	u.RawQuery = q.Encode()

	//nolint:gosec // Used by GitHub Actions to fetch OIDC token, not SSRF.
	req, err := http.NewRequest("GET", u.String(), nil)
	if err != nil {
		return "", fmt.Errorf("unable to create request to %q: %w", u.String(), err)
	}
	req.Header.Set("Authorization", "Bearer "+requestToken)

	client := &http.Client{Timeout: httpClientTimeout}
	//nolint:gosec // Used by GitHub Actions to fetch OIDC token, not SSRF.
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("unable to fetch %s: %w", u.String(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unable to fetch %s: unexpected status %s", u.String(), resp.Status)
	}
	var result struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("unable to decode JSON: %w", err)
	}
	if result.Value == "" {
		return "", fmt.Errorf("unable to fetch %s: response has an empty token", u.String())
	}
	return result.Value, nil
}

// RefreshCredentials uses a refresh token to get and save a new set of credentials
func RefreshCredentials(serverAddress string, refreshToken string, realmUrl string, clientId string) (OpenIdCredentials, error) {
	data := url.Values{}
	data.Set("client_id", clientId)
	data.Set("grant_type", "refresh_token")
	data.Set("refresh_token", refreshToken)

	req, err := http.NewRequest("POST", realmUrl, strings.NewReader(data.Encode()))
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error creating: %v", err)
	}
	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: httpClientTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error fetching new credentials: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		tokens := refreshTokenResponse{}
		if err := json.NewDecoder(resp.Body).Decode(&tokens); err == nil && tokens.Error != "" {
			return OpenIdCredentials{}, fmt.Errorf("error refreshing credentials: %s: %s: %s",
				resp.Status, tokens.Error, tokens.ErrorDescription)
		}
		return OpenIdCredentials{}, fmt.Errorf("error refreshing credentials: unexpected status %s", resp.Status)
	}
	tokens := refreshTokenResponse{}
	err = json.NewDecoder(resp.Body).Decode(&tokens)
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error unmarshaling credentials: %v", err)
	}

	if tokens.Error != "" {
		return OpenIdCredentials{}, fmt.Errorf("error refreshing credentials: %s: %s", tokens.Error, tokens.ErrorDescription)
	}
	if tokens.AccessToken == "" {
		return OpenIdCredentials{}, errors.New("error refreshing credentials: response has no access token")
	}
	updatedCredentials := OpenIdCredentials{
		AccessToken:          tokens.AccessToken,
		RefreshToken:         cmp.Or(tokens.RefreshToken, refreshToken),
		AccessTokenExpiresAt: time.Now().Add(time.Duration(tokens.AccessTokenExpiresIn) * time.Second),
	}
	_, err = SaveCredentials(serverAddress, updatedCredentials)
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error saving credentials: %v", err)
	}

	return updatedCredentials, nil
}

// LoadCredentials loads the credentials from a file
func LoadCredentials(serverAddress string) (OpenIdCredentials, error) {
	filePath, err := getCredentialsPath(serverAddress, false)
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error getting credentials path: %w", err)
	}

	// Read the file
	credsJSON, err := os.ReadFile(filepath.Clean(filePath))
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error reading credentials file: %w", err)
	}

	var creds OpenIdCredentials
	err = json.Unmarshal(credsJSON, &creds)
	if err != nil {
		return OpenIdCredentials{}, fmt.Errorf("error unmarshaling credentials: %w", err)
	}
	return creds, nil
}

// DiscoverOIDCConfig fetches the OIDC discovery document from issuerURL/.well-known/openid-configuration.
func DiscoverOIDCConfig(
	ctx context.Context, issuerURL string, httpClient *http.Client,
) (*oidc.DiscoveryConfiguration, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: httpClientTimeout}
	}
	disc, err := oidcclient.Discover(ctx, issuerURL, httpClient)
	if err != nil {
		return nil, fmt.Errorf("discovering OIDC configuration from %s: %w", issuerURL, err)
	}
	return disc, nil
}

// RevokeToken revokes the given token using OAuth2.0's Token Revocation endpoint
// from RFC 7009. The tokenHint is the type of token being revoked, such as
// "access_token" or "refresh_token". In the case of an offline token, the
// tokenHint should be RefreshTokenHint. The revocation endpoint is taken from the
// OIDC discovery document of realmURL, the issuer returned by GetRealmUrl.
func RevokeToken(ctx context.Context, token string, realmURL string, clientId string, tokenHint string) error {
	disc, err := DiscoverOIDCConfig(ctx, realmURL, nil)
	if err != nil {
		return fmt.Errorf("error discovering revocation endpoint: %w", err)
	}
	if disc.RevocationEndpoint == "" {
		return fmt.Errorf("%w: revocation_endpoint", ErrMissingOIDCEndpoint)
	}

	data := url.Values{}
	data.Set("client_id", clientId)
	data.Set("token", token)
	data.Set("token_type_hint", tokenHint)

	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, disc.RevocationEndpoint, strings.NewReader(data.Encode()))
	if err != nil {
		return fmt.Errorf("error creating: %w", err)
	}
	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: httpClientTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("error revoking token: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%w: %s returned %s", ErrTokenRevocationRejected, disc.RevocationEndpoint, resp.Status)
	}
	return nil
}
