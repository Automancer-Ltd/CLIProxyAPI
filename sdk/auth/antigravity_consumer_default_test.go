package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/antigravity"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// New Antigravity logins stay on the Consumer client until no hub build without
// Unified support can take over or be rolled back to (t44897). An older build
// refreshes a Unified credential with the wrong client.

func assertConsumerLoginURL(t *testing.T, raw string) {
	t.Helper()
	parsed, errParse := url.Parse(raw)
	if errParse != nil {
		t.Fatalf("parse login URL: %v", errParse)
	}
	q := parsed.Query()
	if q.Get("client_id") != antigravity.ClientID {
		t.Fatalf("client_id = %q, want the Consumer client", q.Get("client_id"))
	}
	if want := strings.Join(antigravity.Scopes, " "); q.Get("scope") != want {
		t.Fatalf("scope = %q, want %q", q.Get("scope"), want)
	}
}

// consumerLoginClient answers a login and fails the test if any token call uses
// another OAuth client or any request asks for a Unified account track.
func consumerLoginClient(t *testing.T, tokenCalls *int) *http.Client {
	return &http.Client{Transport: browserGrantTransport(func(r *http.Request) (*http.Response, error) {
		reply := func(body string) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
		if got := r.Header.Get(antigravity.AccountTrackHeader); got != "" {
			t.Errorf("%s = %q, want none", antigravity.AccountTrackHeader, got)
		}
		switch {
		case strings.HasPrefix(r.URL.String(), antigravity.TokenEndpoint):
			*tokenCalls++
			body, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(body))
			if form.Get("client_id") != antigravity.ClientID || form.Get("client_secret") != antigravity.ClientSecret {
				t.Errorf("token call %d did not use the Consumer client", *tokenCalls)
			}
			return reply(`{"access_token":"at","refresh_token":"rt","expires_in":3600,"token_type":"Bearer","scope":"https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/aicode"}`)
		case strings.HasPrefix(r.URL.String(), "https://www.googleapis.com/oauth2/v2/userinfo"):
			return reply(`{"email":"user@example.com","id":"10001","verified_email":true}`)
		default:
			return reply(`{"cloudaicompanionProject":"aicode-consumers","currentTier":{"id":"standard-tier"}}`)
		}
	})}
}

func assertConsumerRecord(t *testing.T, record *coreauth.Auth, err error, tokenCalls int) {
	t.Helper()
	if err != nil || record == nil {
		t.Fatalf("login = (%v, %v)", record, err)
	}
	if tokenCalls == 0 {
		t.Fatal("login made no token call")
	}
	if antigravity.IsUnifiedOAuthMetadata(record.Metadata) {
		t.Fatalf("new login is marked unified: oauth_client = %v", record.Metadata[antigravity.OAuthClientMetadataKey])
	}
}

func TestBrowserLoginAntigravityIssuesConsumerLogin(t *testing.T) {
	login, err := BeginBrowserLogin(t.Context(), nil, "antigravity", "state-ag", false)
	if err != nil {
		t.Fatalf("BeginBrowserLogin(antigravity) error: %v", err)
	}
	assertConsumerLoginURL(t, login.URL)
	tokenCalls := 0
	record, errComplete := CompleteBrowserLogin(t.Context(), nil, login.SessionProvider, "state-ag", "4/0Code", login.SessionData, consumerLoginClient(t, &tokenCalls))
	assertConsumerRecord(t, record, errComplete, tokenCalls)
}

func TestAntigravityCLIIssuesConsumerLogin(t *testing.T) {
	stdout := os.Stdout
	reader, writer, errPipe := os.Pipe()
	if errPipe != nil {
		t.Fatal(errPipe)
	}
	os.Stdout = writer
	t.Cleanup(func() { os.Stdout = stdout })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waitCtx := &doneSignalingContext{Context: ctx, entered: make(chan struct{})}
	port := allocateFreeCallbackPort(t)
	done := make(chan error, 1)
	go func() {
		_, errLogin := AntigravityAuthenticator{}.Login(waitCtx, &config.Config{}, &LoginOptions{NoBrowser: true, CallbackPort: port})
		done <- errLogin
	}()
	select {
	case <-waitCtx.entered:
	case errLogin := <-done:
		t.Fatalf("login ended early: %v", errLogin)
	case <-time.After(20 * time.Second):
		t.Fatal("login did not reach its callback wait")
	}
	cancel()
	if errLogin := <-done; !errors.Is(errLogin, context.Canceled) {
		t.Fatalf("login error = %v, want canceled", errLogin)
	}
	os.Stdout = stdout
	if errClose := writer.Close(); errClose != nil {
		t.Fatal(errClose)
	}
	out, errRead := io.ReadAll(reader)
	if errRead != nil {
		t.Fatal(errRead)
	}
	assertConsumerLoginURL(t, regexp.MustCompile(`https://accounts\.google\.com/\S+`).FindString(string(out)))

	// The exchange half of the same login.
	tokenCalls := 0
	authSvc := antigravity.NewAntigravityAuth(nil, consumerLoginClient(t, &tokenCalls))
	record, err := completeAntigravityLogin(t.Context(), authSvc, "4/0Code", AntigravityDefaultCallbackURI(), "verifier", antigravity.IssueUnifiedLogins)
	assertConsumerRecord(t, record, err, tokenCalls)
}
