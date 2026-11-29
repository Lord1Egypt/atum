package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/engine"
)

func newStaticServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "assets"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>dashboard</html>"), 0o644)
	os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log(1)"), 0o644)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1"), 0o644)
	os.WriteFile(filepath.Join(filepath.Dir(dir), "outside.txt"), []byte("outside"), 0o644)
	cfg, _ := config.Load("")
	cfg.Server.AuthToken = testToken
	cfg.Server.StaticDir = dir
	return NewServer(cfg, engine.NewEventBus(), nil, nil, nil, nil, nil)
}

func TestStaticDashboard(t *testing.T) {
	srv := newStaticServer(t)
	if w := do(srv, "GET", "/", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "dashboard") {
		t.Fatalf("index: %d %q", w.Code, w.Body.String())
	}
	if w := do(srv, "GET", "/assets/app.js", "", ""); w.Code != 200 || w.Body.String() != "console.log(1)" {
		t.Fatalf("asset: %d", w.Code)
	}
	if w := do(srv, "GET", "/portfolio/overview", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "dashboard") {
		t.Fatalf("SPA fallback: %d", w.Code)
	}
	if w := do(srv, "GET", "/missing.js", "", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing asset: %d", w.Code)
	}
	for _, p := range []string{"/.env", "/assets/../.env", "/../outside.txt", "/%2e%2e/outside.txt"} {
		w := do(srv, "GET", p, "", "")
		if strings.Contains(w.Body.String(), "SECRET") || strings.Contains(w.Body.String(), "outside") {
			t.Fatalf("%s leaked: %d %q", p, w.Code, w.Body.String())
		}
	}
	if w := do(srv, "POST", "/", "", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST static: %d", w.Code)
	}
}

// Odd spellings of API paths must not reach handlers without a token.
func TestAPIPathVariantsStayProtected(t *testing.T) {
	srv := newStaticServer(t)
	for _, p := range []string{"/api/v1/exchanges", "//api/v1/exchanges", "/api/v1//exchanges", "/api/v1/./exchanges", "/x/../api/v1/exchanges", "/api/v2/anything"} {
		w := do(srv, "GET", p, "", "")
		if w.Code == 200 && !strings.Contains(w.Body.String(), "dashboard") {
			t.Errorf("%s returned data without a token: %q", p, w.Body.String())
		}
	}
	if w := do(srv, "GET", "/api/v1/nope", testToken, ""); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("unknown API path: %d %q", w.Code, w.Body.String())
	}
}

// Regression: module scripts and stylesheets are fetched with an Origin
// header. They must load on any port, and same-origin API calls must pass,
// while foreign origins are still refused on the API.
func TestDashboardAssetsAndSameOriginOnAnyPort(t *testing.T) {
	srv := newStaticServer(t)
	get := func(path, origin, host, token string) int {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		return w.Code
	}
	if c := get("/assets/app.js", "http://127.0.0.1:19195", "127.0.0.1:19195", ""); c != 200 {
		t.Fatalf("asset with same-origin Origin: %d", c)
	}
	if c := get("/assets/app.js", "https://evil.example", "127.0.0.1:19195", ""); c != 200 {
		t.Fatalf("static assets carry no data and are not origin-filtered: %d", c)
	}
	if c := get("/api/v1/exchanges", "http://127.0.0.1:19195", "127.0.0.1:19195", testToken); c != 200 {
		t.Fatalf("same-origin API call on a non-default port: %d", c)
	}
	if c := get("/api/v1/exchanges", "https://evil.example", "127.0.0.1:19195", testToken); c != 403 {
		t.Fatalf("foreign origin on API: %d", c)
	}
	if c := get("/api/v1/exchanges", "http://127.0.0.1:19195.evil.example", "127.0.0.1:19195", testToken); c != 403 {
		t.Fatalf("lookalike origin on API: %d", c)
	}
}

func TestSecurityHeaders(t *testing.T) {
	srv := newStaticServer(t)
	for _, p := range []string{"/", "/api/v1/system/health", "/api/v1/exchanges"} {
		w := do(srv, "GET", p, "", "")
		if w.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
			!strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self';") ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers %v", p, w.Header())
		}
	}
}
