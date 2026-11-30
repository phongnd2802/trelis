package service

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/types"
)

// The AAD field names seal a ciphertext to the row and column it belongs to.
const (
	aadHeaderValue  = "header_value"
	aadClientSecret = "oauth_client_secret"
	aadAccessToken  = "access_token"
	aadRefreshToken = "refresh_token"
)

// reservedMCPHeaders are headers a stored server must not be given as its
// static header: the transport sets them itself, or they are hop-by-hop, so an
// operator value would break the connection or be ignored.
var reservedMCPHeaders = map[string]struct{}{
	"accept":               {},
	"accept-encoding":      {},
	"connection":           {},
	"content-length":       {},
	"content-type":         {},
	"host":                 {},
	"keep-alive":           {},
	"mcp-protocol-version": {},
	"mcp-session-id":       {},
	"proxy-authenticate":   {},
	"proxy-authorization":  {},
	"te":                   {},
	"trailer":              {},
	"transfer-encoding":    {},
	"upgrade":              {},
}

// mcpStoredAuth is the authentication part of a create or update after the
// body was merged with the stored row. The secret fields are ciphertext.
type mcpStoredAuth struct {
	Kind            string
	HeaderName      string
	HeaderValueEnc  []byte
	ClientID        string
	ClientSecretEnc []byte
	// DropTokens reports that the stored OAuth token row no longer applies
	// and must be deleted.
	DropTokens bool
}

// buildMCPAuth validates a create or update body's auth and merges it with the
// stored row. existing is nil on create. endpoint is the URL the server will
// have: when it changes, the secrets issued for the old host no longer apply,
// so the body must resupply them.
func (s *mcpServerService) buildMCPAuth(id uuid.UUID, endpoint string,
	existing *types.MCPServerRecord, input *types.MCPServerAuthInput,
) (*mcpStoredAuth, error) {
	endpointChanged := existing != nil && existing.URL != endpoint

	if input == nil {
		if existing == nil {
			return &mcpStoredAuth{Kind: types.MCPAuthNone}, nil
		}
		kind := storedAuthKind(existing.AuthKind)
		// An omitted auth keeps the stored kind, but a URL change needs the
		// secrets re-entered: the old host's header or client secret must not
		// be sent to a new one.
		if endpointChanged {
			switch {
			case kind == types.MCPAuthHeader:
				return nil, apperrors.NewValidationError(
					"auth.header_value is required when the URL changes: re-enter the header secret")
			case kind == types.MCPAuthOAuth && len(existing.OAuthClientSecretEnc) > 0:
				return nil, apperrors.NewValidationError(
					"auth.client_secret is required when the URL changes: re-enter the client secret")
			}
		}
		return &mcpStoredAuth{
			Kind:            kind,
			HeaderName:      existing.HeaderName,
			HeaderValueEnc:  existing.HeaderValueEnc,
			ClientID:        existing.OAuthClientID,
			ClientSecretEnc: existing.OAuthClientSecretEnc,
			// A token was issued for the old endpoint.
			DropTokens: endpointChanged,
		}, nil
	}

	switch input.Kind {
	case types.MCPAuthNone:
		if err := validateMCPAuthNone(input); err != nil {
			return nil, err
		}
		return &mcpStoredAuth{
			Kind: types.MCPAuthNone,
			DropTokens: existing != nil &&
				(storedAuthKind(existing.AuthKind) != types.MCPAuthNone || endpointChanged),
		}, nil

	case types.MCPAuthHeader:
		if err := validateMCPAuthHeaderFields(input); err != nil {
			return nil, err
		}
		if s.box == nil {
			return nil, errMCPSecretKeyMissing()
		}
		name := input.HeaderName
		if name == "" && existing != nil && storedAuthKind(existing.AuthKind) == types.MCPAuthHeader {
			name = existing.HeaderName
		}
		if err := validateMCPHeaderName(name); err != nil {
			return nil, err
		}
		var value string
		switch {
		case input.HeaderValue != nil:
			if *input.HeaderValue == "" {
				return nil, apperrors.NewValidationError("auth.header_value must not be empty")
			}
			value = *input.HeaderValue
		case existing != nil && storedAuthKind(existing.AuthKind) == types.MCPAuthHeader &&
			len(existing.HeaderValueEnc) > 0 && !endpointChanged:
			// An omitted value keeps the stored one, unless the endpoint
			// changed and the secret must be re-entered.
		case endpointChanged:
			return nil, apperrors.NewValidationError(
				"auth.header_value is required when the URL changes: re-enter the header secret")
		default:
			return nil, apperrors.NewValidationError(
				"auth.header_value is required when auth.kind is header")
		}
		auth := &mcpStoredAuth{
			Kind:       types.MCPAuthHeader,
			HeaderName: name,
			DropTokens: existing != nil &&
				(storedAuthKind(existing.AuthKind) != types.MCPAuthHeader || endpointChanged),
		}
		if value != "" {
			enc, err := s.box.Seal([]byte(value), mcpHeaderValueAAD(id))
			if err != nil {
				return nil, err
			}
			auth.HeaderValueEnc = enc
		} else {
			auth.HeaderValueEnc = existing.HeaderValueEnc
		}
		return auth, nil

	case types.MCPAuthOAuth:
		if err := validateMCPAuthOAuthFields(input); err != nil {
			return nil, err
		}
		if s.box == nil {
			return nil, errMCPSecretKeyMissing()
		}
		auth := &mcpStoredAuth{Kind: types.MCPAuthOAuth}
		if input.ClientID != "" {
			auth.ClientID = input.ClientID
		} else if existing != nil && storedAuthKind(existing.AuthKind) == types.MCPAuthOAuth {
			auth.ClientID = existing.OAuthClientID
		}
		clientChanged := existing != nil && existing.OAuthClientID != auth.ClientID
		switch {
		case input.ClientSecret != nil:
			if *input.ClientSecret == "" {
				return nil, apperrors.NewValidationError("auth.client_secret must not be empty")
			}
			if auth.ClientID == "" {
				return nil, apperrors.NewValidationError(
					"auth.client_id is required when auth.client_secret is set")
			}
			enc, err := s.box.Seal([]byte(*input.ClientSecret), mcpClientSecretAAD(id))
			if err != nil {
				return nil, err
			}
			auth.ClientSecretEnc = enc
		case existing != nil && storedAuthKind(existing.AuthKind) == types.MCPAuthOAuth &&
			!clientChanged && !endpointChanged:
			// A kept client id and endpoint keep the stored secret; a changed
			// one must resupply it below.
			auth.ClientSecretEnc = existing.OAuthClientSecretEnc
		case endpointChanged && !clientChanged && existing != nil &&
			len(existing.OAuthClientSecretEnc) > 0:
			return nil, apperrors.NewValidationError(
				"auth.client_secret is required when the URL changes: re-enter the client secret")
		}
		auth.DropTokens = existing != nil &&
			(storedAuthKind(existing.AuthKind) != types.MCPAuthOAuth ||
				endpointChanged || clientChanged)
		return auth, nil

	default:
		return nil, apperrors.NewValidationError(
			"auth.kind must be \"none\", \"header\" or \"oauth\"")
	}
}

// validateMCPAuthNone rejects any auth value on a none server.
func validateMCPAuthNone(input *types.MCPServerAuthInput) error {
	if input.HeaderName != "" || input.HeaderValue != nil ||
		input.ClientID != "" || input.ClientSecret != nil {
		return apperrors.NewValidationError(
			"auth.kind none must not set header_name, header_value, client_id or client_secret")
	}
	return nil
}

// validateMCPAuthHeaderFields rejects OAuth fields on a header server.
func validateMCPAuthHeaderFields(input *types.MCPServerAuthInput) error {
	if input.ClientID != "" || input.ClientSecret != nil {
		return apperrors.NewValidationError(
			"auth.kind header must not set client_id or client_secret")
	}
	return nil
}

// validateMCPAuthOAuthFields rejects header fields on an OAuth server.
func validateMCPAuthOAuthFields(input *types.MCPServerAuthInput) error {
	if input.HeaderName != "" || input.HeaderValue != nil {
		return apperrors.NewValidationError(
			"auth.kind oauth must not set header_name or header_value")
	}
	return nil
}

// storedAuthKind reads a row's kind, treating an unset one as none.
func storedAuthKind(kind string) string {
	if kind == "" {
		return types.MCPAuthNone
	}
	return kind
}

// validateMCPHeaderName reports why name cannot be the static header.
func validateMCPHeaderName(name string) error {
	if name == "" {
		return apperrors.NewValidationError("auth.header_name is required when auth.kind is header")
	}
	if !validHTTPToken(name) {
		return apperrors.NewValidationError(fmt.Sprintf(
			"auth.header_name %q must be a valid HTTP header name", name))
	}
	if _, reserved := reservedMCPHeaders[strings.ToLower(name)]; reserved {
		return apperrors.NewValidationError(fmt.Sprintf(
			"auth.header_name %q is reserved by the MCP transport and cannot carry a static secret", name))
	}
	return nil
}

// validHTTPToken reports whether name is an RFC 7230 token, which is what a
// header field name must be.
func validHTTPToken(name string) bool {
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return name != ""
}

// mcpHeaderValueAAD binds a static header's ciphertext to its row and field.
func mcpHeaderValueAAD(id uuid.UUID) string {
	return "mcp_servers:" + id.String() + ":" + aadHeaderValue
}

// mcpClientSecretAAD binds a pre-registered client secret's ciphertext to its
// row and field.
func mcpClientSecretAAD(id uuid.UUID) string {
	return "mcp_servers:" + id.String() + ":" + aadClientSecret
}

// mcpTokenAAD binds one token ciphertext to its row and field.
func mcpTokenAAD(id uuid.UUID, field string) string {
	return "mcp_server_oauth_tokens:" + id.String() + ":" + field
}

// testAuthKind validates the auth of a test-connection request, which may only
// select none or a static header. OAuth needs the Connect action.
func testAuthKind(input *types.MCPServerAuthInput) (string, error) {
	if input == nil {
		return types.MCPAuthNone, nil
	}
	switch input.Kind {
	case types.MCPAuthNone:
		return types.MCPAuthNone, validateMCPAuthNone(input)
	case types.MCPAuthHeader:
		if err := validateMCPAuthHeaderFields(input); err != nil {
			return "", err
		}
		if err := validateMCPHeaderName(input.HeaderName); err != nil {
			return "", err
		}
		if input.HeaderValue == nil || *input.HeaderValue == "" {
			return "", apperrors.NewValidationError(
				"auth.header_value is required when auth.kind is header")
		}
		return types.MCPAuthHeader, nil
	case types.MCPAuthOAuth:
		return "", apperrors.NewValidationError(
			"a test connection cannot run OAuth: use the Connect action instead")
	default:
		return "", apperrors.NewValidationError(
			"auth.kind must be \"none\", \"header\" or \"oauth\"")
	}
}

// errMCPSecretKeyMissing is what the API answers for a server that needs a
// secret while TRELIS_SECRET_KEY is unset.
func errMCPSecretKeyMissing() error {
	return apperrors.NewConflictError(
		"secret storage is not configured: set TRELIS_SECRET_KEY")
}

// errMCPSecretUnreadable is what the API answers when a stored secret cannot be
// opened with the configured key.
func errMCPSecretUnreadable() error {
	return apperrors.NewConflictError(
		"the MCP server's stored secret cannot be read with the configured key")
}

// errMCPPublicURLMissing is what Connect answers while server.public_url is
// empty, because the authorization server would have nowhere to redirect.
func errMCPPublicURLMissing() error {
	return apperrors.NewConflictError(
		"the public base URL is not configured: set server.public_url")
}

// errMCPNotOAuth is what Connect answers for a server that does not use OAuth.
func errMCPNotOAuth(name string) error {
	return apperrors.NewConflictError(fmt.Sprintf("MCP server %q does not use OAuth", name))
}
