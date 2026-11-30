package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/mcpclient"
	"github.com/phongnd2802/trelis/internal/secrets"
	"github.com/phongnd2802/trelis/internal/types"
)

// mcpOAuthFlowTTL is how long a Connect flow waits for the browser consent,
// counted from the authorization URL's registration.
const mcpOAuthFlowTTL = 10 * time.Minute

// mcpOAuthCallbackPath is the public route an authorization server redirects
// the browser to; the redirect URI is server.public_url plus this path.
const mcpOAuthCallbackPath = "/oauth/mcp/callback"

// errMCPOAuthCallbackFailed is the one callback failure. The browser page
// shows one generic text for it and the service logs no detail, so an unknown,
// expired or used state cannot be told apart from a refused consent.
var errMCPOAuthCallbackFailed = errors.New("the OAuth callback could not be completed")

// errMCPOAuthExpired ends a consent wait that outlived mcpOAuthFlowTTL.
var errMCPOAuthExpired = errors.New("the OAuth consent expired")

// oauthCredentials opens the OAuth client and token row of one stored server.
// A missing key or an unreadable ciphertext is a classified failure and the
// server is not dialled; an error means the repository failed.
func (s *mcpServerService) oauthCredentials(ctx context.Context,
	record *types.MCPServerRecord,
) (*mcpclient.OAuthCredentials, *types.MCPFailure, error) {
	if s.box == nil {
		return nil, &types.MCPFailure{Cause: types.MCPFailureSecretKeyMissing}, nil
	}
	creds := &mcpclient.OAuthCredentials{ClientID: record.OAuthClientID}
	if len(record.OAuthClientSecretEnc) > 0 {
		secret, ok := s.openSecret(record.OAuthClientSecretEnc, mcpClientSecretAAD(record.ID))
		if !ok {
			return nil, &types.MCPFailure{Cause: types.MCPFailureSecretUnreadable}, nil
		}
		creds.ClientSecret = secret
	}

	stored, err := s.repo.GetMCPServerOAuthToken(ctx, record.ID)
	if err != nil {
		return nil, nil, err
	}
	if stored == nil {
		return creds, nil, nil
	}
	creds.HasToken = true
	if stored.NeedsReconnect {
		// The token is known bad; consent must run again before it is used.
		return creds, nil, nil
	}

	token := &types.MCPOAuthToken{
		TokenType: stored.TokenType,
		ExpiresAt: stored.ExpiresAt,
		TokenURL:  stored.TokenURL,
		AuthStyle: stored.AuthStyle,
		ClientID:  stored.ClientID,
		Scopes:    stored.Scopes,
	}
	var ok bool
	if token.AccessToken, ok = s.openSecret(stored.AccessTokenEnc, mcpTokenAAD(record.ID, aadAccessToken)); !ok {
		return nil, &types.MCPFailure{Cause: types.MCPFailureSecretUnreadable}, nil
	}
	if len(stored.RefreshTokenEnc) > 0 {
		if token.RefreshToken, ok = s.openSecret(stored.RefreshTokenEnc,
			mcpTokenAAD(record.ID, aadRefreshToken)); !ok {
			return nil, &types.MCPFailure{Cause: types.MCPFailureSecretUnreadable}, nil
		}
	}
	if len(stored.ClientSecretEnc) > 0 {
		if token.ClientSecret, ok = s.openSecret(stored.ClientSecretEnc,
			mcpTokenAAD(record.ID, aadClientSecret)); !ok {
			return nil, &types.MCPFailure{Cause: types.MCPFailureSecretUnreadable}, nil
		}
	}
	creds.Token = token
	return creds, nil, nil
}

// openSecret opens one stored ciphertext. False means this key cannot read it;
// callers report the classified failure.
func (s *mcpServerService) openSecret(ciphertext []byte, aad string) (string, bool) {
	if s.box == nil {
		return "", false
	}
	plaintext, err := s.box.Open(ciphertext, aad)
	if err != nil {
		return "", false
	}
	return string(plaintext), true
}

// oauthHandler builds the SDK Authorization Code handler for one server. A
// stored token, unless it needs a reconnect, is the initial token source so an
// accepted token connects without asking; every token the handler obtains or
// refreshes is persisted through the service under the server's auth
// generation. ctx's values, not its cancellation, reach the records the token
// source writes.
func (s *mcpServerService) oauthHandler(ctx context.Context, server config.MCPServer,
	record *types.MCPServerRecord, creds *mcpclient.OAuthCredentials,
	fetcher auth.AuthorizationCodeFetcher,
) (*mcpclient.OAuthHandler, error) {
	return mcpclient.NewOAuthHandler(mcpclient.OAuthHandlerOptions{
		Name:           record.Name,
		ID:             record.ID,
		Timeout:        server.TimeoutOrDefault(),
		RedirectURL:    s.oauthRedirectURL(),
		Credentials:    *creds,
		AuthGeneration: record.AuthGeneration,
		Fetcher:        fetcher,
		Store:          s,
		LogContext:     ctx,
	})
}

// oauthRedirectURL is where the authorization server sends the browser back:
// the configured public base URL plus the callback route.
func (s *mcpServerService) oauthRedirectURL() string {
	return s.publicURL + mcpOAuthCallbackPath
}

// nonInteractiveFetcher fails at once when a dial would need the browser:
// Apply, a save and a tool call have no operator to consent. A server with no
// token is not_connected; one whose token was refused needs_reconnect.
func nonInteractiveFetcher(creds *mcpclient.OAuthCredentials) auth.AuthorizationCodeFetcher {
	return func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		if creds.HasToken {
			return nil, mcpclient.ErrNeedsReconnect
		}
		return nil, mcpclient.ErrNotConnected
	}
}

// mcpOAuthFlow is one browser consent a Connect request is waiting for. It is
// keyed by the SHA-256 of the state the SDK put in the authorization URL.
type mcpOAuthFlow struct {
	name        string
	principalID uuid.UUID
	// generation is the server row's auth generation when the flow started; a
	// change while the browser is away invalidates it.
	generation int64
	expires    time.Time
	// result delivers the authorization code (or a fixed failure) to the
	// fetcher.
	result chan mcpOAuthResult
	// outcome delivers the final connection result to the callback, so the
	// page reports success only when the server is connected.
	outcome chan error
}

// mcpOAuthResult is what the callback delivers: the authorization code and
// state, or a fixed failure.
type mcpOAuthResult struct {
	code  string
	state string
	iss   string
	err   error
}

// mcpOAuthFlows is the in-process pending-flow map. The state is the
// capability the public callback presents, so it is looked up by hash and
// deleted on first use; a second use, an expired one and an unknown one are
// the same failure (ADR-0013).
type mcpOAuthFlows struct {
	mu      sync.Mutex
	pending map[[sha256.Size]byte]*mcpOAuthFlow
}

// newMCPOAuthFlows returns an empty pending-flow map.
func newMCPOAuthFlows() *mcpOAuthFlows {
	return &mcpOAuthFlows{pending: make(map[[sha256.Size]byte]*mcpOAuthFlow)}
}

// add registers a flow for state and returns it.
func (f *mcpOAuthFlows) add(state, name string, principalID uuid.UUID,
	generation int64,
) *mcpOAuthFlow {
	flow := &mcpOAuthFlow{
		name:        name,
		principalID: principalID,
		generation:  generation,
		expires:     time.Now().Add(mcpOAuthFlowTTL),
		result:      make(chan mcpOAuthResult, 1),
		outcome:     make(chan error, 1),
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneLocked()
	f.pending[sha256.Sum256([]byte(state))] = flow
	return flow
}

// drop removes one flow, whether the callback took it or the fetcher gave up.
func (f *mcpOAuthFlows) drop(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pending, sha256.Sum256([]byte(state)))
}

// take returns the flow for state and deletes it, so every state works once.
// An expired flow is deleted and reported as absent.
func (f *mcpOAuthFlows) take(state string) *mcpOAuthFlow {
	key := sha256.Sum256([]byte(state))
	f.mu.Lock()
	defer f.mu.Unlock()
	flow, ok := f.pending[key]
	if !ok {
		return nil
	}
	delete(f.pending, key)
	if time.Now().After(flow.expires) {
		return nil
	}
	return flow
}

// pruneLocked drops expired flows so a process that sees many aborted connects
// does not keep them. The caller holds mu.
func (f *mcpOAuthFlows) pruneLocked() {
	now := time.Now()
	for key, flow := range f.pending {
		if now.After(flow.expires) {
			delete(f.pending, key)
		}
	}
}

// deliver hands the callback's code to the waiting fetcher. It never blocks: a
// flow whose fetcher already gave up is simply not read.
func (f *mcpOAuthFlow) deliver(result mcpOAuthResult) {
	select {
	case f.result <- result:
	default:
	}
}

// deliverOutcome hands the final connection result to the callback. It never
// blocks: a callback that already timed out is not reading.
func (f *mcpOAuthFlow) deliverOutcome(err error) {
	select {
	case f.outcome <- err:
	default:
	}
}

// oauthStateFromURL is the state the SDK generated for one authorization URL.
func oauthStateFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Query().Get("state")
}

// mcpOAuthStarted is the authorization URL the SDK asked the browser to open,
// with the flow that will carry the outcome.
type mcpOAuthStarted struct {
	url  string
	flow *mcpOAuthFlow
}

// interactiveFetcher is the fetcher a Connect flow runs: it registers the
// state, publishes the authorization URL to the waiting request, and waits for
// the callback, the flow expiry or shutdown.
func (s *mcpServerService) interactiveFetcher(ctx context.Context, name string,
	principalID uuid.UUID, generation int64, started chan<- mcpOAuthStarted,
) auth.AuthorizationCodeFetcher {
	logCtx := context.WithoutCancel(ctx)
	// One consent belongs to the flow Connect started. A later authorization
	// request on the same session (a refresh that was refused) has no operator
	// waiting, so it fails fast instead of starting a flow nobody will finish.
	var consented atomic.Bool
	return func(fetchCtx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		if consented.Swap(true) {
			return nil, mcpclient.ErrNeedsReconnect
		}
		state := oauthStateFromURL(args.URL)
		flow := s.flows.add(state, name, principalID, generation)
		defer s.flows.drop(state)
		select {
		case started <- mcpOAuthStarted{url: args.URL, flow: flow}:
		default:
		}
		logger.Ctx(logCtx).Info("mcp: oauth consent needed",
			zap.String("server", name), zap.Stringer("principal", principalID))

		timer := time.NewTimer(time.Until(flow.expires))
		defer timer.Stop()
		select {
		case result := <-flow.result:
			if result.err != nil {
				return nil, result.err
			}
			return &auth.AuthorizationResult{
				Code: result.code, State: result.state, Iss: result.iss,
			}, nil
		case <-timer.C:
			return nil, errMCPOAuthExpired
		case <-fetchCtx.Done():
			return nil, fetchCtx.Err()
		}
	}
}

// ConnectMCPServer starts one stored OAuth server's authorization flow and
// answers the browser URL, or connected when its stored token was accepted
// without asking. The dial continues in the background on a context detached
// from the request, bounded by the flow expiry and cancelled at shutdown, and
// applies the server when consent completes.
func (s *mcpServerService) ConnectMCPServer(ctx context.Context,
	name string,
) (*types.MCPServerConnectResult, error) {
	op, err := mcpOperator(ctx)
	if err != nil {
		return nil, err
	}
	if s.configuredName(name) {
		return nil, errMCPConfiguredConflict(name)
	}
	record, err := s.repo.GetMCPServer(ctx, name)
	if errors.Is(err, repository.ErrMCPServerNotFound) {
		return nil, errMCPServerNotFound(name)
	}
	if err != nil {
		return nil, err
	}
	if storedAuthKind(record.AuthKind) != types.MCPAuthOAuth {
		return nil, errMCPNotOAuth(name)
	}
	if s.box == nil {
		return nil, errMCPSecretKeyMissing()
	}
	if s.publicURL == "" {
		return nil, errMCPPublicURLMissing()
	}
	creds, failure, err := s.oauthCredentials(ctx, record)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		s.manager.Fail(ctx, name, failure.Cause, nil)
		return nil, errMCPSecretUnreadable()
	}
	server := storedServerBase(*record)
	server.Auth = types.MCPAuthOAuth
	started := make(chan mcpOAuthStarted, 1)
	server.OAuth, err = s.oauthHandler(ctx, server, record, creds,
		s.interactiveFetcher(ctx, name, op.ID, record.AuthGeneration, started))
	if err != nil {
		return nil, err
	}

	flowCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mcpOAuthFlowTTL)
	stopWatching := watchShutdown(flowCtx, cancel)
	// The goroutine gets the flow only after Connect answered the URL, so the
	// non-blocking read below cannot race the callback it serves.
	flowCh := make(chan *mcpOAuthFlow, 1)
	done := make(chan error, 1)
	go func() {
		defer stopWatching()
		defer cancel()
		status := s.manager.Apply(flowCtx, server)
		outcome := s.finishConnect(flowCtx, name, record, op.ID, status)
		select {
		case flow := <-flowCh:
			flow.deliverOutcome(outcome)
		default:
		}
		done <- outcome
	}()

	timer := time.NewTimer(server.TimeoutOrDefault())
	defer timer.Stop()
	select {
	case start := <-started:
		flowCh <- start.flow
		return &types.MCPServerConnectResult{AuthorizationURL: start.url}, nil
	case outcome := <-done:
		if outcome != nil {
			return nil, outcome
		}
		return &types.MCPServerConnectResult{Status: types.MCPStateConnected}, nil
	case <-timer.C:
		// Nothing started the flow in time; stop the dial so no flow stays
		// behind a request that already answered.
		cancel()
		return nil, errMCPConnectFailure(&types.MCPFailure{Cause: types.MCPFailureTimeout})
	}
}

// finishConnect reports the final result of an OAuth dial to the waiting
// callback and logs a completed connect. A definition that changed while the
// browser was away is re-applied from the row, so an old flow cannot replace a
// newer definition.
func (s *mcpServerService) finishConnect(ctx context.Context, name string,
	record *types.MCPServerRecord, principalID uuid.UUID, status types.MCPConnectionStatus,
) error {
	if !status.Connected {
		failure := status.Failure
		if failure == nil {
			failure = &types.MCPFailure{Cause: types.MCPFailureTransport}
		}
		logger.Ctx(ctx).Warn("mcp: oauth connect failed",
			zap.String("server", name), zap.String("cause", failure.Cause))
		return errMCPConnectFailure(failure)
	}

	current, err := s.repo.GetMCPServer(context.WithoutCancel(ctx), name)
	switch {
	case errors.Is(err, repository.ErrMCPServerNotFound):
		s.manager.Remove(ctx, name)
		logger.Ctx(ctx).Warn("mcp: oauth connected server was deleted", zap.String("server", name))
		return errMCPOAuthCallbackFailed
	case err != nil:
		// The row cannot be read, so the session cannot be trusted against it.
		logger.Ctx(ctx).Warn("mcp: could not re-read the OAuth server",
			zap.String("server", name), zap.Error(err))
		s.manager.Fail(ctx, name, types.MCPFailureStorage, nil)
		return err
	}
	if !sameMCPServerDefinition(record, current) {
		// The operator changed the server while the browser was away; the row
		// is the truth and this session was dialled from the old definition.
		reStatus, err := s.applyStored(context.WithoutCancel(ctx), *current)
		if err != nil {
			logger.Ctx(ctx).Warn("mcp: could not apply the changed OAuth server",
				zap.String("server", name), zap.Error(err))
			s.manager.Fail(ctx, name, types.MCPFailureStorage, nil)
			return err
		}
		if !reStatus.Connected {
			failure := reStatus.Failure
			if failure == nil {
				failure = &types.MCPFailure{Cause: types.MCPFailureTransport}
			}
			logger.Ctx(ctx).Warn("mcp: oauth connect failed on the changed server",
				zap.String("server", name), zap.String("cause", failure.Cause))
			return errMCPConnectFailure(failure)
		}
	}
	logger.Ctx(ctx).Info("mcp: oauth connected",
		zap.String("server", name), zap.Stringer("principal", principalID))
	return nil
}

// CompleteMCPOAuth delivers one authorization callback to the flow waiting for
// it and waits for the server to finish connecting, so the browser page
// reports success only when the server is connected. The state is single-use
// and in process; the flow names the server and operator the logs may carry,
// and nothing from the query string reaches them.
func (s *mcpServerService) CompleteMCPOAuth(ctx context.Context,
	callback types.MCPOAuthCallback,
) error {
	flow := s.flows.take(callback.State)
	if flow == nil {
		logger.Ctx(ctx).Info("mcp: oauth callback rejected")
		return errMCPOAuthCallbackFailed
	}
	log := logger.Ctx(ctx).With(
		zap.String("server", flow.name), zap.Stringer("principal", flow.principalID))
	refuse := func(reason string) error {
		flow.deliver(mcpOAuthResult{err: errMCPOAuthCallbackFailed})
		log.Info("mcp: oauth callback refused", zap.String("reason", reason))
		return errMCPOAuthCallbackFailed
	}
	if callback.Error != "" || callback.Code == "" {
		return refuse("consent")
	}
	record, err := s.repo.GetMCPServer(ctx, flow.name)
	switch {
	case errors.Is(err, repository.ErrMCPServerNotFound):
		return refuse("server_missing")
	case err != nil:
		log.Warn("mcp: could not read the OAuth server for its callback", zap.Error(err))
		return refuse("storage")
	case storedAuthKind(record.AuthKind) != types.MCPAuthOAuth:
		return refuse("kind_changed")
	case record.AuthGeneration != flow.generation:
		return refuse("changed")
	}
	flow.deliver(mcpOAuthResult{code: callback.Code, state: callback.State, iss: callback.Iss})

	timer := time.NewTimer(storedTimeout(record))
	defer timer.Stop()
	select {
	case outcome := <-flow.outcome:
		if outcome != nil {
			// The outcome can wrap the token endpoint's own error response,
			// whose text carries the vendor's body; only the classified cause
			// may reach a record.
			failure := mcpclient.Classify(outcome)
			fields := []zap.Field{zap.String("cause", failure.Cause)}
			if failure.Cause == types.MCPFailureServerError {
				fields = append(fields, zap.Int64("code", failure.Code))
			}
			log.Info("mcp: oauth callback failed", fields...)
			return errMCPOAuthCallbackFailed
		}
		log.Info("mcp: oauth callback received")
		return nil
	case <-timer.C:
		log.Info("mcp: oauth callback timed out")
		return errMCPOAuthCallbackFailed
	case <-ctx.Done():
		return errMCPOAuthCallbackFailed
	}
}

// SaveMCPOAuthToken seals the token and stores it as the server's only token
// row, unless the server's auth generation moved on since the exchange began.
func (s *mcpServerService) SaveMCPOAuthToken(ctx context.Context, name string,
	serverID uuid.UUID, authGeneration int64, token *types.MCPOAuthToken,
) error {
	if s.box == nil {
		return secrets.ErrNoSecretKey
	}
	access, err := s.box.Seal([]byte(token.AccessToken), mcpTokenAAD(serverID, aadAccessToken))
	if err != nil {
		return err
	}
	record := &types.MCPServerOAuthTokenRecord{
		ServerID:       serverID,
		AccessTokenEnc: access,
		TokenType:      token.TokenType,
		ExpiresAt:      token.ExpiresAt,
		TokenURL:       token.TokenURL,
		AuthStyle:      token.AuthStyle,
		ClientID:       token.ClientID,
		Scopes:         token.Scopes,
		AuthGeneration: authGeneration,
	}
	refresh, err := s.sealOptional(token.RefreshToken, mcpTokenAAD(serverID, aadRefreshToken))
	if err != nil {
		return err
	}
	record.RefreshTokenEnc = refresh
	secret, err := s.sealOptional(token.ClientSecret, mcpTokenAAD(serverID, aadClientSecret))
	if err != nil {
		return err
	}
	record.ClientSecretEnc = secret
	if record.Scopes == nil {
		record.Scopes = []string{}
	}
	written, err := s.repo.SaveMCPServerOAuthToken(ctx, record)
	if err != nil {
		return err
	}
	if !written {
		logger.Ctx(ctx).Warn("mcp: stale OAuth token ignored", zap.String("server", name))
		return nil
	}
	logger.Ctx(ctx).Info("mcp: oauth token saved", zap.String("server", name))
	return nil
}

// sealOptional seals a secret when it is set, so an absent one stores NULL.
func (s *mcpServerService) sealOptional(value, aad string) ([]byte, error) {
	if value == "" {
		return nil, nil
	}
	return s.box.Seal([]byte(value), aad)
}

// MarkMCPOAuthNeedsReconnect records a refused token and drops the server's
// tools from the next snapshot. The tools go first: a failed flag write must
// not leave them offered.
func (s *mcpServerService) MarkMCPOAuthNeedsReconnect(ctx context.Context, name string,
	serverID uuid.UUID, owner *types.MCPAuthOwner,
) error {
	s.manager.Fail(ctx, name, types.MCPFailureNeedsReconnect, owner)
	if err := s.repo.MarkMCPServerOAuthTokenNeedsReconnect(ctx, serverID); err != nil {
		logger.Ctx(ctx).Warn("mcp: could not record the refused OAuth token",
			zap.String("server", name), zap.Error(err))
	}
	return nil
}

// storedServerConfig turns a stored row into the dialable config, adding its
// authentication. A nil failure means the row is ready to dial; a classified
// failure means a secret is missing or unreadable and the server must not be
// dialled.
func (s *mcpServerService) storedServerConfig(ctx context.Context,
	record types.MCPServerRecord,
) (config.MCPServer, *types.MCPFailure, error) {
	server := storedServerBase(record)
	server.Auth = storedAuthKind(record.AuthKind)
	switch server.Auth {
	case types.MCPAuthNone:
		return server, nil, nil
	case types.MCPAuthHeader:
		if s.box == nil {
			return config.MCPServer{}, &types.MCPFailure{Cause: types.MCPFailureSecretKeyMissing}, nil
		}
		if record.HeaderName == "" || len(record.HeaderValueEnc) == 0 {
			return config.MCPServer{}, &types.MCPFailure{Cause: types.MCPFailureSecretUnreadable}, nil
		}
		value, ok := s.openSecret(record.HeaderValueEnc, mcpHeaderValueAAD(record.ID))
		if !ok {
			return config.MCPServer{}, &types.MCPFailure{Cause: types.MCPFailureSecretUnreadable}, nil
		}
		server.HeaderName, server.HeaderValue = record.HeaderName, value
		return server, nil, nil
	case types.MCPAuthOAuth:
		creds, failure, err := s.oauthCredentials(ctx, &record)
		if err != nil || failure != nil {
			return config.MCPServer{}, failure, err
		}
		handler, err := s.oauthHandler(ctx, server, &record, creds, nonInteractiveFetcher(creds))
		if err != nil {
			return config.MCPServer{}, nil, err
		}
		server.OAuth = handler
		return server, nil, nil
	default:
		return config.MCPServer{}, nil, fmt.Errorf(
			"mcp server %q has an unsupported auth kind %q", record.Name, record.AuthKind)
	}
}

// storedTimeout is the timeout one stored row dials with, or the default.
func storedTimeout(record *types.MCPServerRecord) time.Duration {
	return config.MCPServer{Timeout: record.Timeout}.TimeoutOrDefault()
}

// storedServerBase is one stored row's dialable config without authentication.
func storedServerBase(record types.MCPServerRecord) config.MCPServer {
	return config.MCPServer{
		Name:      record.Name,
		Transport: config.MCPTransportHTTP,
		URL:       record.URL,
		Tools:     record.Tools,
		Timeout:   record.Timeout,
		Auth:      types.MCPAuthNone,
	}
}

// sameMCPServerDefinition reports whether two reads describe the same dialable
// server, so a Connect flow that started on one definition does not replace a
// newer one. The token row's state is not part of the definition: a completed
// connect changes it.
func sameMCPServerDefinition(before, after *types.MCPServerRecord) bool {
	if before.URL != after.URL || storedAuthKind(before.AuthKind) != storedAuthKind(after.AuthKind) ||
		before.OAuthClientID != after.OAuthClientID || before.HeaderName != after.HeaderName ||
		!slices.Equal(before.Tools, after.Tools) ||
		!bytes.Equal(before.HeaderValueEnc, after.HeaderValueEnc) ||
		!bytes.Equal(before.OAuthClientSecretEnc, after.OAuthClientSecretEnc) {
		return false
	}
	switch {
	case before.Timeout == nil && after.Timeout == nil:
		return true
	case before.Timeout == nil || after.Timeout == nil:
		return false
	default:
		return *before.Timeout == *after.Timeout
	}
}

// errMCPConnectFailure is the 502 a failed Connect or test connection answers,
// naming the classified cause only.
func errMCPConnectFailure(failure *types.MCPFailure) error {
	message := "could not connect to the MCP server: " + failure.Cause
	if failure.Cause == types.MCPFailureServerError {
		message += fmt.Sprintf(" (code %d)", failure.Code)
	}
	return apperrors.NewBadGatewayError(message)
}
