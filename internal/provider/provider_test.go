package provider

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveBuiltinsOverridesAndErrors(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test")
	r, err := Resolve(nil, "openai")
	if err != nil || r.APIKey() != "sk-test" || r.Protocol != ChatCompletions {
		t.Fatalf("builtin: %+v %v", r, err)
	}

	if _, err := Resolve(nil, "openrouter"); !errors.Is(err, ErrUnknownProvider) || !strings.Contains(err.Error(), "not built in") {
		t.Fatalf("openrouter must not be built in: %v", err)
	}
	if _, err := Resolve(nil, "nope"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown: %v", err)
	}

	t.Setenv("OPENCODE_API_KEY", "")
	if _, err := Resolve(nil, "opencode"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("missing key: %v", err)
	}
	if r, err := Resolve(nil, "ollama"); err != nil || r.APIKey() != "" {
		t.Fatalf("key-optional local provider: %v", err)
	}

	keyFile := filepath.Join(t.TempDir(), "key")
	os.WriteFile(keyFile, []byte(" from-file \n"), 0o600)
	custom := []Spec{{ID: "openai", Protocol: ChatCompletions, BaseURL: "https://proxy.example/v1", APIKeyFile: keyFile}}
	r, err = Resolve(custom, "openai")
	if err != nil || r.BaseURL != "https://proxy.example/v1" || r.APIKey() != "from-file" {
		t.Fatalf("override: %+v %v", r, err)
	}
	if _, err := Resolve([]Spec{{ID: "openai", Protocol: ChatCompletions, BaseURL: "https://x.example", Disabled: true}}, "openai"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
}

func TestValidateRejectsUnsafeSpecs(t *testing.T) {
	bad := map[string]Spec{
		"remote http": {ID: "a", Protocol: ChatCompletions, BaseURL: "http://api.example/v1"},
		"userinfo":    {ID: "a", Protocol: ChatCompletions, BaseURL: "https://u:p@api.example/v1"},
		"query":       {ID: "a", Protocol: ChatCompletions, BaseURL: "https://api.example/v1?key=x"},
		"relative":    {ID: "a", Protocol: ChatCompletions, BaseURL: "/v1"},
		"scheme":      {ID: "a", Protocol: ChatCompletions, BaseURL: "file:///etc/passwd"},
		"protocol":    {ID: "a", Protocol: "completions", BaseURL: "https://api.example/v1"},
		"auth header": {ID: "a", Protocol: ChatCompletions, BaseURL: "https://api.example/v1", Headers: map[string]string{"Authorization": "x"}},
	}
	for name, s := range bad {
		if err := s.Validate(); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("%s: want ErrInvalidSpec, got %v", name, err)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:8080/v1", "http://localhost:11434/v1", "http://[::1]:9/v1", "https://api.example/v1"} {
		if err := (Spec{ID: "a", Protocol: ChatCompletions, BaseURL: ok}).Validate(); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}

func TestEndpointJoin(t *testing.T) {
	cases := map[string]string{
		"https://x.example/v1":                  "https://x.example/v1/chat/completions",
		"https://x.example/v1/":                 "https://x.example/v1/chat/completions",
		"https://x.example/v1/chat/completions": "https://x.example/v1/chat/completions",
	}
	for base, want := range cases {
		r, _ := New(Spec{ID: "a", Protocol: ChatCompletions, BaseURL: base}, "")
		if got := r.Endpoint("/chat/completions"); got != want {
			t.Errorf("%s: %s", base, got)
		}
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	var leaked bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization") != ""
	}))
	defer target.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()

	r, _ := New(Spec{ID: "a", Protocol: ChatCompletions, BaseURL: src.URL}, "secret-key")
	req, _ := http.NewRequest("POST", r.Endpoint("/chat/completions"), nil)
	r.Apply(req, "")
	resp, err := r.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := ReadBody(resp)
	if resp.StatusCode != http.StatusTemporaryRedirect || leaked {
		t.Fatalf("redirect followed: status %d leaked=%v", resp.StatusCode, leaked)
	}
	if err := StatusError("a", resp, body); !strings.Contains(err.Error(), "redirect refused") {
		t.Fatalf("status error: %v", err)
	}
}

func TestReadBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, MaxResponseBytes+10))
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadBody(resp); !errors.Is(err, ErrResponseTooLong) {
		t.Fatalf("want ErrResponseTooLong, got %v", err)
	}
}

func TestApplyHeadersPerProtocol(t *testing.T) {
	cases := []struct {
		p      Protocol
		header string
	}{{ChatCompletions, "Authorization"}, {Anthropic, "X-Api-Key"}, {Gemini, "X-Goog-Api-Key"}}
	for _, c := range cases {
		r, _ := New(Spec{ID: "a", Protocol: c.p, BaseURL: "https://x.example", SessionHeader: "x-opencode-session",
			Headers: map[string]string{"X-Custom": "1"}}, "k")
		req, _ := http.NewRequest("POST", "https://x.example", nil)
		r.Apply(req, "sess-1")
		if req.Header.Get(c.header) == "" || req.Header.Get("X-Custom") != "1" || req.Header.Get("x-opencode-session") != "sess-1" {
			t.Errorf("%s: headers %v", c.p, req.Header)
		}
	}
}
