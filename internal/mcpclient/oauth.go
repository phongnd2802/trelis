package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"go.uber.org/zap"
	"golang.org/x/oauth2"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// OAuthCredentials is the authentication one OAuth MCP server dials with: the
// client the operator registered, if any, and the stored token, if one is
// usable.
type OAuthCredentials struct {
	ClientID     string
	ClientSecret string
	// Token is the stored token, nil when none is stored or the row needs a
	// reconnect.
	Token *types.MCPOAuthToken
	// HasToken reports that a token row exists, even one flagged
	// needs_reconnect; it decides whether the next consent is a first
	// connection or a reconnection.
	HasToken bool
}

// String renders the client id and whether a token exists, never either
// secret, so a stray %v or a structured log cannot print one.
func (c OAuthCredentials) String() string {
	return fmt.Sprintf("OAuthCredentials{ClientID: %q, HasToken: %t}", c.ClientID, c.HasToken)
}

// OAuthHandler is the SDK authorization handler for one dial, carrying the
// owner that identifies it. A token source reports a refused token with the
// owner, so the manager can ignore a failure from a session a later apply has
// already replaced.
type OAuthHandler struct {
	auth.OAuthHandler
	owner *types.MCPAuthOwner
}

// Owner returns the identity of the dial this handler belongs to.
func (h *OAuthHandler) Owner() *types.MCPAuthOwner { return h.owner }

// OAuthHandlerOptions builds one OAuth server's authorization handler.
type OAuthHandlerOptions struct {
	// Name and ID identify the server in the records the token source writes.
	Name string
	ID   uuid.UUID
	// Timeout bounds the discovery, registration and token calls.
	Timeout time.Duration
	// RedirectURL is the public callback the authorization server sends the
	// browser to.
	RedirectURL string
	// Credentials is the stored client and token.
	Credentials OAuthCredentials
	// Fetcher obtains the authorization code: a Connect flow's interactive
	// fetcher, or the one that fails at once without a browser.
	Fetcher auth.AuthorizationCodeFetcher
	// AuthGeneration is the server row's auth generation when this handler was
	// built. A token save carrying an older generation writes nothing.
	AuthGeneration int64
	// Store persists every token and records a refused one.
	Store interfaces.MCPOAuthTokenStore
	// LogContext carries the values (server name, operator) the store's
	// records keep. Its cancellation is not inherited.
	LogContext context.Context
}

// NewOAuthHandler builds the SDK Authorization Code handler for one OAuth
// server. With no pre-registered client it registers dynamically, as the MCP
// Authorization specification allows; a stored token, unless it needs a
// reconnect, is the initial token source so an accepted token connects without
// asking. Every token the handler obtains or refreshes is persisted through
// opts.Store.
func NewOAuthHandler(opts OAuthHandlerOptions) (*OAuthHandler, error) {
	owner := types.NewMCPAuthOwner()
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:              opts.RedirectURL,
		AuthorizationCodeFetcher: opts.Fetcher,
		RequestRefreshToken:      true,
		Client:                   &http.Client{Timeout: opts.Timeout},
	}
	if opts.Credentials.ClientID != "" {
		client := &oauthex.ClientCredentials{ClientID: opts.Credentials.ClientID}
		if opts.Credentials.ClientSecret != "" {
			client.ClientSecretAuth = &oauthex.ClientSecretAuth{
				ClientSecret: opts.Credentials.ClientSecret,
			}
		}
		cfg.PreregisteredClient = client
	} else {
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				RedirectURIs:  []string{opts.RedirectURL},
				GrantTypes:    []string{"authorization_code", "refresh_token"},
				ResponseTypes: []string{"code"},
				ClientName:    "Trelis",
			},
		}
	}
	if token := opts.Credentials.Token; token != nil {
		cfg.InitialTokenSource = storedTokenSource(opts, owner, token)
	}
	cfg.NewTokenSource = func(ctx context.Context, oauthCfg *oauth2.Config,
		token *oauth2.Token,
	) (oauth2.TokenSource, error) {
		// ctx is the handler's refresh context, which carries the HTTP client
		// bounded by the server timeout.
		return newPersistingTokenSource(opts, owner, oauthCfg,
			oauthCfg.TokenSource(ctx, token), nil), nil
	}
	handler, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		return nil, err
	}
	return &OAuthHandler{OAuthHandler: handler, owner: owner}, nil
}

// storedTokenSource rebuilds the token source a restart needs from the stored
// token, client and token endpoint, and wraps it so every refresh is persisted
// and a failure records the server as needing a reconnect.
func storedTokenSource(opts OAuthHandlerOptions, owner *types.MCPAuthOwner,
	token *types.MCPOAuthToken,
) oauth2.TokenSource {
	cfg := &oauth2.Config{
		ClientID:     token.ClientID,
		ClientSecret: token.ClientSecret,
		Endpoint: oauth2.Endpoint{
			TokenURL:  token.TokenURL,
			AuthStyle: oauth2.AuthStyle(token.AuthStyle),
		},
		RedirectURL: opts.RedirectURL,
		Scopes:      token.Scopes,
	}
	oauthToken := &oauth2.Token{
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		TokenType:    token.TokenType,
	}
	if token.ExpiresAt != nil {
		oauthToken.Expiry = *token.ExpiresAt
	}
	refreshCtx := context.WithValue(context.Background(), oauth2.HTTPClient,
		&http.Client{Timeout: opts.Timeout})
	return newPersistingTokenSource(opts, owner, cfg, cfg.TokenSource(refreshCtx, oauthToken), oauthToken)
}

// persistingTokenSource wraps an oauth2 token source: it saves every token the
// server issues or refreshes, and marks the server needs_reconnect when the
// token endpoint refuses one.
type persistingTokenSource struct {
	store    interfaces.MCPOAuthTokenStore
	name     string
	serverID uuid.UUID
	owner    *types.MCPAuthOwner
	// authGeneration is the server row's generation when this source was
	// built; a save after the definition changed writes nothing.
	authGeneration int64
	// markOnce reports the first refused refresh only.
	markOnce sync.Once
	client   *oauth2.Config
	inner    oauth2.TokenSource
	// logCtx carries the server name and operator into the records this
	// source writes, without the request's cancellation.
	logCtx context.Context

	mu      sync.Mutex
	access  string
	refresh string
	expiry  time.Time
}

// newPersistingTokenSource wraps inner for one server's tokens. initial is the
// token already stored, so an unchanged one is not written again.
func newPersistingTokenSource(opts OAuthHandlerOptions, owner *types.MCPAuthOwner,
	client *oauth2.Config, inner oauth2.TokenSource, initial *oauth2.Token,
) *persistingTokenSource {
	source := &persistingTokenSource{
		store: opts.Store, name: opts.Name, serverID: opts.ID, owner: owner,
		authGeneration: opts.AuthGeneration, client: client, inner: inner,
		logCtx: context.WithoutCancel(opts.LogContext),
	}
	if initial != nil {
		source.access = initial.AccessToken
		source.refresh = initial.RefreshToken
		source.expiry = initial.Expiry
	}
	return source
}

// Token returns the current token, refreshing it when it expired. Only a token
// endpoint's own error response (an *oauth2.RetrieveError, invalid_grant above
// all) marks the server needs_reconnect; a network failure, a timeout or a
// cancelled context leaves the server as it is. The mark runs in its own
// goroutine, because the SDK calls Token while holding the session's lock and
// closing the session there would deadlock. A new token is saved before it is
// used, and a save under an older auth generation writes nothing.
func (t *persistingTokenSource) Token() (*oauth2.Token, error) {
	token, err := t.inner.Token()
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if errors.As(err, &retrieveErr) {
			t.markNeedsReconnect()
		}
		return nil, err
	}
	if !t.changed(token) {
		return token, nil
	}
	if err := t.store.SaveMCPOAuthToken(context.WithoutCancel(t.logCtx), t.name, t.serverID,
		t.authGeneration, t.plainToken(token)); err != nil {
		return nil, err
	}
	t.remember(token)
	return token, nil
}

// markNeedsReconnect hands the refused token to the store without touching the
// session the caller holds: the manager retires it from another goroutine.
func (t *persistingTokenSource) markNeedsReconnect() {
	t.markOnce.Do(func() {
		go func() {
			logCtx := context.WithoutCancel(t.logCtx)
			if err := t.store.MarkMCPOAuthNeedsReconnect(logCtx, t.name, t.serverID, t.owner); err != nil {
				logger.Ctx(logCtx).Warn("mcp: could not record the refused OAuth token",
					zap.String("server", t.name), zap.Error(err))
			}
		}()
	})
}

// changed reports whether token differs from the last one saved, so an
// unchanged token is not written on every request.
func (t *persistingTokenSource) changed(token *oauth2.Token) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return token.AccessToken != t.access || token.RefreshToken != t.refresh || !token.Expiry.Equal(t.expiry)
}

// remember records the token just saved.
func (t *persistingTokenSource) remember(token *oauth2.Token) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.access, t.refresh, t.expiry = token.AccessToken, token.RefreshToken, token.Expiry
}

// plainToken is the token and the client it was issued to, in the form the
// service seals.
func (t *persistingTokenSource) plainToken(token *oauth2.Token) *types.MCPOAuthToken {
	plain := &types.MCPOAuthToken{
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		TokenType:    token.TokenType,
		TokenURL:     t.client.Endpoint.TokenURL,
		AuthStyle:    int(t.client.Endpoint.AuthStyle),
		ClientID:     t.client.ClientID,
		ClientSecret: t.client.ClientSecret,
		Scopes:       t.client.Scopes,
	}
	if !token.Expiry.IsZero() {
		expires := token.Expiry
		plain.ExpiresAt = &expires
	}
	return plain
}
