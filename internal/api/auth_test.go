package api

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/engine"
)

const testToken = "0123456789abcdef0123456789abcdef" // gitleaks:allow (fixed test value, not a credential)

func newAuthServer(t *testing.T, token string) *Server {
	t.Helper()
	cfg, _ := config.Load("")
	cfg.Server.AuthToken = token
	return NewServer(cfg, engine.NewEventBus(), nil, nil, nil, nil, nil)
}

func do(srv *Server, method, path, token, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	return w
}

// Regression for G0-09: protected endpoints require the bearer token.
func TestAuthProtectsAPI(t *testing.T) {
	srv := newAuthServer(t, testToken)

	if w := do(srv, "GET", "/api/v1/system/health", "", ""); w.Code != http.StatusOK {
		t.Fatalf("health should be public, got %d", w.Code)
	}
	for _, path := range []string{"/api/v1/exchanges", "/api/v1/portfolio", "/api/v1/agents"} {
		if w := do(srv, "GET", path, "", ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without token: got %d", path, w.Code)
		}
		if w := do(srv, "GET", path, "wrong-token-wrong-token-wrong-tok", ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with wrong token: got %d", path, w.Code)
		}
		if w := do(srv, "GET", path, testToken, ""); w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden {
			t.Errorf("%s with token: got %d", path, w.Code)
		}
	}
	if w := do(srv, "POST", "/api/v1/chat", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("chat without token: got %d", w.Code)
	}
	// The token is accepted in the query string only for the WebSocket path.
	if w := do(srv, "GET", "/api/v1/exchanges?access_token="+testToken, "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("query token on REST: got %d", w.Code)
	}
}

func TestAuthFailsClosedWithoutToken(t *testing.T) {
	srv := newAuthServer(t, "")
	if w := do(srv, "GET", "/api/v1/exchanges", "", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when auth is unconfigured, got %d", w.Code)
	}
	if w := do(srv, "GET", "/api/v1/exchanges", "anything", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when auth is unconfigured, got %d", w.Code)
	}
}

func TestForeignOriginRejected(t *testing.T) {
	srv := newAuthServer(t, testToken)
	if w := do(srv, "GET", "/api/v1/exchanges", testToken, "https://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: got %d", w.Code)
	}
	w := do(srv, "GET", "/api/v1/exchanges", testToken, "http://localhost:5173")
	if w.Code != http.StatusOK {
		t.Fatalf("dashboard origin: got %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("CORS allow-origin %q", got)
	}
}

func TestWebSocketAuthAndOrigin(t *testing.T) {
	srv := newAuthServer(t, testToken)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()
	base := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	if _, resp, err := websocket.DefaultDialer.Dial(base, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ws without token should get 401, err=%v resp=%v", err, resp)
	}
	evil := http.Header{"Origin": {"https://evil.example"}}
	if _, resp, err := websocket.DefaultDialer.Dial(base+"?ticket="+issueTicket(t, ts.URL), evil); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ws from foreign origin should get 403, err=%v resp=%v", err, resp)
	}
	// The long-lived token is no longer accepted in the URL.
	if _, resp, err := websocket.DefaultDialer.Dial(base+"?access_token="+testToken, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token in query must be refused, err=%v resp=%v", err, resp)
	}
	ticket := issueTicket(t, ts.URL)
	conn, _, err := websocket.DefaultDialer.Dial(base+"?ticket="+ticket, http.Header{"Origin": {"http://127.0.0.1:5173"}})
	if err != nil {
		t.Fatalf("ws with ticket: %v", err)
	}
	conn.Close()
	if _, resp, err := websocket.DefaultDialer.Dial(base+"?ticket="+ticket, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a ticket must be single-use, err=%v resp=%v", err, resp)
	}
	conn, _, err = websocket.DefaultDialer.Dial(base, http.Header{"Authorization": {"Bearer " + testToken}})
	if err != nil {
		t.Fatalf("ws with header token: %v", err)
	}
	conn.Close()
}

func issueTicket(t *testing.T, base string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/api/v1/auth/ws-ticket", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("issue ticket: %v %v", err, resp)
	}
	defer resp.Body.Close()
	var out struct{ Ticket string }
	json.NewDecoder(resp.Body).Decode(&out)
	if len(out.Ticket) != 64 {
		t.Fatalf("ticket %q", out.Ticket)
	}
	return out.Ticket
}

func TestTicketExpires(t *testing.T) {
	s := newTicketStore()
	now := time.Now()
	s.now = func() time.Time { return now }
	tk, _ := s.issue()
	now = now.Add(wsTicketTTL + time.Second)
	if s.redeem(tk) {
		t.Fatal("expired ticket accepted")
	}
	if s.redeem("") || s.redeem("guess") {
		t.Fatal("unknown ticket accepted")
	}
}

// lockedBuffer is safe for concurrent log writes from lingering handlers.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRequestLoggerOmitsQuery(t *testing.T) {
	var buf lockedBuffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	srv := newAuthServer(t, testToken)
	do(srv, "GET", "/ws?ticket=secret-ticket-value", "", "")
	if strings.Contains(buf.String(), "secret-ticket-value") || strings.Contains(buf.String(), "ticket=") {
		t.Fatalf("token leaked into log: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "/ws") {
		t.Fatalf("expected path in log, got %q", buf.String())
	}
}
