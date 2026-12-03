package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver"
	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver/mockservertest"
)

// headerTransport adds one Authorization header to every request.
type headerTransport struct{ value string }

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", h.value)
	return http.DefaultTransport.RoundTrip(r)
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(requireBearer(zap.NewNop(), "s3cret",
		mockserver.StreamableHandler(newServer(zap.NewNop(), &outbox{}))))
	t.Cleanup(srv.Close)
	return srv
}

func TestNotifyRejectsARequestWithoutTheBearerToken(t *testing.T) {
	srv := newTestServer(t)
	for name, header := range map[string]string{"missing": "", "wrong": "Bearer nope", "bare token": "s3cret"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(`{}`))
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s header: status %d, want 401", name, resp.StatusCode)
		}
	}
}

func TestSendEmailIsRecordedAndListed(t *testing.T) {
	srv := newTestServer(t)
	cs := mockservertest.ConnectHTTP(t, srv.URL, &http.Client{Transport: headerTransport{"Bearer s3cret"}})

	text, isError := mockservertest.Call(t, cs, "send_email",
		map[string]any{"to": "boss@example.com", "subject": "Leave", "body": "Two days off."})
	if isError || !strings.Contains(text, "#1") {
		t.Fatalf("send_email = %q (error %t)", text, isError)
	}
	if _, isError := mockservertest.Call(t, cs, "post_message", map[string]any{"channel": "finance", "text": "hi"}); !isError {
		t.Error("a channel without # is not a tool error")
	}
	sent, _ := mockservertest.Call(t, cs, "list_sent", nil)
	if !strings.Contains(sent, "boss@example.com") || strings.Count(sent, "\n") != 0 {
		t.Errorf("list_sent = %q, want the one email", sent)
	}
}
