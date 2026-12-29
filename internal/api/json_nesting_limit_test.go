package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
)

// A small request with a deeply nested tool schema could exhaust the hub's memory in the schema
// translators, so every model route refuses it before it reaches them.
func TestDeepJSONIsRefusedOnEveryModelRoute(t *testing.T) {
	server := newTestServerWithConfig(t, parseTestServerConfigYAML(t, "config-version: 8\naccess:\n  api-keys:\n    - test-key\n"))
	deep := `{"model":"m","tools":[{"parameters":` + strings.Repeat(`{"items":`, 600) + `{}` + strings.Repeat("}", 600) + `}]}`

	for _, path := range []string{
		"/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/messages", "/v1/messages/count_tokens",
		"/v1/images/generations", "/v1beta/models/m:generateContent", "/v1beta/interactions",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(deep))
			req.Header.Set("Authorization", "Bearer test-key")
			req.Header.Set("Content-Type", "application/json")
			rr := httptest.NewRecorder()
			server.engine.ServeHTTP(rr, req)
			if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "nested more than") {
				t.Fatalf("status = %d, want 400 for the nesting; body=%s", rr.Code, rr.Body.String())
			}
		})
	}

	t.Run("behind a junk byte", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("x"+deep))
		req.Header.Set("Authorization", "Bearer test-key")
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "nested more than") {
			t.Fatalf("status = %d, want 400 for the nesting; body=%s", rr.Code, rr.Body.String())
		}
	})

	t.Run("websocket message", func(t *testing.T) {
		upstream := httptest.NewServer(server.engine)
		defer upstream.Close()
		conn, _, errDial := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(upstream.URL, "http")+"/v1/responses", http.Header{"Authorization": {"Bearer test-key"}})
		if errDial != nil {
			t.Fatal(errDial)
		}
		defer func() { _ = conn.Close() }()
		if errWrite := conn.WriteMessage(websocket.TextMessage, []byte(deep)); errWrite != nil {
			t.Fatal(errWrite)
		}
		if errDeadline := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); errDeadline != nil {
			t.Fatal(errDeadline)
		}
		if _, _, errRead := conn.ReadMessage(); !websocket.IsCloseError(errRead, websocket.CloseMessageTooBig) {
			t.Fatalf("read error = %v, want close 1009", errRead)
		}
	})
}

func TestDeepJSONCountsOnlyRealNesting(t *testing.T) {
	nest := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"at the limit":            {nest(handlers.MaxJSONNesting), false},
		"past the limit":          {" " + nest(handlers.MaxJSONNesting+1), true},
		"wide but shallow":        {"[" + strings.Repeat("{},", 2000) + "{}]", false},
		"brackets in a string":    {`{"a":"` + strings.Repeat("[", 2000) + `"}`, false},
		"after an escaped quote":  {`{"a":"\\\"` + strings.Repeat("[", 2000) + `"}`, false},
		"after an escaped escape": {`{"a":"\\\\","b":` + nest(2000) + `}`, true},
		"small malformed body":    {`x{"a":[1,2]`, false},
		// The handlers' lenient parser still reads these, so they must not slip past the limit (t46272).
		"behind a junk byte":       {"x" + nest(2000), true},
		"behind a byte order mark": {"\xef\xbb\xbf" + nest(2000), true},
		"behind a stray quote":     {`{"x":1","a":` + nest(2000) + `}`, true},
	} {
		if got := handlers.JSONNestingTooDeep([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: too deep = %v, want %v", name, got, tc.want)
		}
	}
}
