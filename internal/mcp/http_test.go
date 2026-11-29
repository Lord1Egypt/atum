package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// httpFixture is a Streamable HTTP MCP server. Replies to tools/call use SSE
// with a notification first; everything else uses plain JSON.
type httpFixture struct {
	token       string
	sessionSeen atomic.Bool
	srv         *httptest.Server
}

func newHTTPFixture(t *testing.T, token string, tools ...string) *httpFixture {
	f := &httpFixture{token: token}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.token != "" && r.Header.Get("Authorization") != "Bearer "+f.token {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method != "initialize" && r.Header.Get("Mcp-Session-Id") == "sess-42" {
			f.sessionSeen.Store(true)
		}
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		reply := func(result any) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-42")
			reply(map[string]any{"protocolVersion": protocolVersion})
		case "tools/list":
			var list []map[string]any
			for _, n := range tools {
				list = append(list, map[string]any{"name": n, "description": n, "inputSchema": map[string]any{"type": "object"}})
			}
			reply(map[string]any{"tools": list})
		case "tools/call":
			var p struct {
				Name string `json:"name"`
			}
			json.Unmarshal(req.Params, &p)
			if p.Name == "slow" {
				time.Sleep(3 * time.Second)
			}
			id, _ := json.Marshal(req.ID)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"%s from http\"}]}}\n\n", id, p.Name)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestHTTPClientJSONSSESessionAndAuth(t *testing.T) {
	f := newHTTPFixture(t, "secret-token", "get_news", "slow")
	c, err := NewHTTPClient("news", f.srv.URL+"/mcp", "secret-token", map[string]string{"X-Team": "atum"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if len(c.Tools()) != 2 {
		t.Fatalf("tools %+v", c.Tools())
	}
	out, err := c.CallTool(context.Background(), "get_news", nil)
	if err != nil || out != "get_news from http" {
		t.Fatalf("call: %q %v", out, err)
	}
	if !f.sessionSeen.Load() {
		t.Fatal("session id from initialize must be sent on later requests")
	}
	if _, err := c.CallTool(context.Background(), "slow", nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}

	bad, _ := NewHTTPClient("news", f.srv.URL, "wrong", nil, time.Second)
	if err := bad.Start(); err == nil || !strings.Contains(err.Error(), "authorization failed") {
		t.Fatalf("bad token: %v", err)
	}
}

func TestHTTPClientRefusesRedirectsAndUnsafeConfig(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(r.Header.Get("Authorization") != "")
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	c, _ := NewHTTPClient("r", redir.URL, "tok", nil, time.Second)
	if err := c.Start(); err == nil || !strings.Contains(err.Error(), "redirect refused") || leaked.Load() {
		t.Fatalf("redirect: %v leaked=%v", err, leaked.Load())
	}
	for _, u := range []string{"http://mcp.example.com/x", "ftp://127.0.0.1/x", "https://u:p@mcp.example.com/", "/relative"} {
		if _, err := NewHTTPClient("x", u, "", nil, 0); err == nil {
			t.Errorf("%s must be rejected", u)
		}
	}
	if _, err := NewHTTPClient("x", "https://mcp.example.com", "", map[string]string{"Authorization": "x"}, 0); err == nil {
		t.Error("managed header must be rejected")
	}
}

// Five servers at once (RD-002 section 16.5): three stdio and two HTTP,
// namespaced tools, one failing server, execution tools denied everywhere.
func TestFiveServerComposition(t *testing.T) {
	cm := NewClientManager()
	defer cm.StopAll()
	allow := []string{"get_quote", "get_orders", "place_order", "inject"}
	for _, n := range []string{"ctrader", "crypto", "macro"} {
		if err := cm.AddWithPolicy(fixtureClient(t, n), Policy{Allow: allow}); err != nil {
			t.Fatal(err)
		}
	}
	news := newHTTPFixture(t, "", "get_news", "submit_order")
	hc, _ := NewHTTPClient("news", news.srv.URL, "", nil, time.Second)
	if err := cm.AddWithPolicy(hc, Policy{Allow: []string{"get_news", "submit_order"}}); err != nil {
		t.Fatal(err)
	}
	down, _ := NewHTTPClient("calendar", "http://127.0.0.1:1/mcp", "", nil, 500*time.Millisecond)
	if err := cm.AddWithPolicy(down, Policy{Allow: []string{"get_events"}}); err == nil {
		t.Fatal("unreachable server must fail to add")
	}

	names := map[string]bool{}
	for _, tool := range cm.GetAllTools() {
		names[tool.Name] = true
	}
	for _, want := range []string{"ctrader__get_quote", "crypto__get_quote", "macro__get_quote", "news__get_news"} {
		if !names[want] {
			t.Errorf("missing %s in %v", want, names)
		}
	}
	for n := range names {
		if strings.Contains(n, "place_order") || strings.Contains(n, "submit_order") {
			t.Errorf("execution tool exposed: %s", n)
		}
	}
	if len(names) != 3*3+1 {
		t.Errorf("want 10 tools (3 x get_quote/get_orders/inject + get_news), got %d", len(names))
	}
	a, err1 := cm.CallTool(context.Background(), "crypto__get_quote", nil)
	b, err2 := cm.CallTool(context.Background(), "news__get_news", nil)
	if err1 != nil || err2 != nil || !strings.Contains(a, "server crypto") || !strings.Contains(b, "server news") {
		t.Fatalf("composed calls: %q %v / %q %v", a, err1, b, err2)
	}
	if _, err := cm.CallTool(context.Background(), "calendar__get_events", nil); !errors.Is(err, ErrToolNotFound) {
		t.Fatalf("failed server's tools must not be callable: %v", err)
	}
}
