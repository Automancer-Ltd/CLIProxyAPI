package api

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/klauspost/compress/zstd"
	proxyconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// With no limit configured, a small compressed body or websocket message that expands past the
// built-in limit is refused instead of being decoded into memory.
func TestDefaultBodyLimitStopsExpandingRequests(t *testing.T) {
	server := newTestServerWithConfig(t, parseTestServerConfigYAML(t, "config-version: 8\nserver:\n  max-request-body-bytes: 0\naccess:\n  api-keys:\n    - test-key\n"))
	tooLarge := proxyconfig.DefaultMaxRequestBodyBytes + 1

	var streamed bytes.Buffer
	encoder, errEncoder := zstd.NewWriter(&streamed)
	if errEncoder != nil {
		t.Fatal(errEncoder)
	}
	if _, errCopy := io.CopyN(encoder, zeroReader{}, tooLarge); errCopy != nil {
		t.Fatal(errCopy)
	}
	if errClose := encoder.Close(); errClose != nil {
		t.Fatal(errClose)
	}
	nested := encoder.EncodeAll(streamed.Bytes(), nil)
	// A one-shot frame header that declares 1 GiB of content, which is also its window.
	declared := []byte{0x28, 0xb5, 0x2f, 0xfd, 0xa0, 0, 0, 0, 0x40, 0x01, 0, 0}

	for name, tc := range map[string]struct {
		encoding string
		body     []byte
	}{
		"zstd":                 {"zstd", streamed.Bytes()},
		"zstd in zstd":         {"zstd, zstd", nested},
		"declared zstd window": {"zstd", declared},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer test-key")
			req.Header.Set("Content-Encoding", tc.encoding)
			rr := httptest.NewRecorder()
			server.engine.ServeHTTP(rr, req)
			if rr.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413; body=%s", rr.Code, rr.Body.String())
			}
		})
	}

	t.Run("compressed websocket message", func(t *testing.T) {
		upstream := httptest.NewServer(server.engine)
		defer upstream.Close()
		dialer := websocket.Dialer{EnableCompression: true}
		conn, _, errDial := dialer.Dial("ws"+strings.TrimPrefix(upstream.URL, "http")+"/v1/responses", http.Header{"Authorization": {"Bearer test-key"}})
		if errDial != nil {
			t.Fatal(errDial)
		}
		defer func() { _ = conn.Close() }()
		writer, errWriter := conn.NextWriter(websocket.TextMessage)
		if errWriter != nil {
			t.Fatal(errWriter)
		}
		if _, errCopy := io.CopyN(writer, zeroReader{}, tooLarge); errCopy != nil {
			t.Fatal(errCopy)
		}
		if errClose := writer.Close(); errClose != nil {
			t.Fatal(errClose)
		}
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		if _, _, errRead := conn.ReadMessage(); !websocket.IsCloseError(errRead, websocket.CloseMessageTooBig) {
			t.Fatalf("read error = %v, want close 1009", errRead)
		}
	})
}

// The OAuth callbacks take a body without a key, so they stay small even with the limit turned off.
func TestOAuthCallbackBodiesAreSmall(t *testing.T) {
	server := newTestServerWithConfig(t, parseTestServerConfigYAML(t, "config-version: 8\nserver:\n  max-request-body-bytes: -1\naccess:\n  api-keys:\n    - test-key\nmanagement:\n  allow-remote: true\n  secret-key: mgmt-secret\n"))
	for _, path := range []string{"/v0/management/oauth-callback", "/v8/management/oauth/callback"} {
		counter := &countingBodyReader{reader: io.MultiReader(strings.NewReader(`{"code":"`), io.LimitReader(zeroReader{}, 8<<20))}
		req := httptest.NewRequest(http.MethodPost, path, counter)
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s status = %d, want 413; body=%s", path, rr.Code, rr.Body.String())
		}
		if got := counter.read.Load(); got > 1<<20 {
			t.Fatalf("%s read %d bytes before refusing", path, got)
		}

		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"provider":"codex","state":"unknown","code":"c"}`))
		rr = httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		if rr.Code == http.StatusRequestEntityTooLarge || rr.Code == http.StatusUnauthorized {
			t.Fatalf("%s ordinary callback status = %d; body=%s", path, rr.Code, rr.Body.String())
		}
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = '0'
	}
	return len(p), nil
}
