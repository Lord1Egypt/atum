// Package provider resolves model providers from configuration: endpoint,
// protocol, credentials and headers. Adding an OpenAI-compatible provider is
// a configuration change, not a code change. No provider is ever selected
// implicitly and there is no fallback between providers.
package provider

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Protocol is the wire API a provider speaks.
type Protocol string

const (
	ChatCompletions Protocol = "chat_completions" // OpenAI-compatible /chat/completions
	Responses       Protocol = "responses"        // OpenAI Responses API /responses
	Anthropic       Protocol = "anthropic"        // Anthropic Messages API
	Gemini          Protocol = "gemini"           // Google generateContent
)

// Spec describes one provider. Secrets are referenced (environment variable
// or file), never stored inline.
type Spec struct {
	ID         string            `yaml:"id"`
	Protocol   Protocol          `yaml:"protocol"`
	BaseURL    string            `yaml:"base_url"`
	APIKeyEnv  string            `yaml:"api_key_env"`
	APIKeyFile string            `yaml:"api_key_file"`
	Headers    map[string]string `yaml:"headers"`
	// SessionHeader, when set, carries a stable per-agent session ID
	// (for example x-opencode-session for OpenCode Go).
	SessionHeader  string `yaml:"session_header"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
	// KeyOptional allows calls without a key (local servers such as Ollama).
	KeyOptional bool `yaml:"key_optional"`
	Disabled    bool `yaml:"disabled"`
	// Prices in USD per million tokens, checked by the operator against the
	// provider's current price list. Nil means unknown; unknown prices are
	// never treated as free.
	PriceInputPerMTok  *float64 `yaml:"price_input_per_mtok,omitempty"`
	PriceOutputPerMTok *float64 `yaml:"price_output_per_mtok,omitempty"`
}

// Prices returns the per-token prices and whether both are known.
func (s Spec) Prices() (in, out float64, known bool) {
	if s.PriceInputPerMTok == nil || s.PriceOutputPerMTok == nil || *s.PriceInputPerMTok < 0 || *s.PriceOutputPerMTok < 0 {
		return 0, 0, false
	}
	return *s.PriceInputPerMTok / 1e6, *s.PriceOutputPerMTok / 1e6, true
}

// Builtins are the providers available without configuration. OpenRouter is
// deliberately absent: it must be configured explicitly if wanted.
var Builtins = map[string]Spec{
	"anthropic": {ID: "anthropic", Protocol: Anthropic, BaseURL: "https://api.anthropic.com/v1", APIKeyEnv: "ANTHROPIC_API_KEY"},
	"openai":    {ID: "openai", Protocol: ChatCompletions, BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY"},
	"deepseek":  {ID: "deepseek", Protocol: ChatCompletions, BaseURL: "https://api.deepseek.com/v1", APIKeyEnv: "DEEPSEEK_API_KEY"},
	"google":    {ID: "google", Protocol: Gemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKeyEnv: "GOOGLE_AI_API_KEY"},
	"ollama":    {ID: "ollama", Protocol: ChatCompletions, BaseURL: "http://localhost:11434/v1", APIKeyEnv: "OLLAMA_API_KEY", KeyOptional: true},
	"opencode":  {ID: "opencode", Protocol: ChatCompletions, BaseURL: "https://opencode.ai/inference/openai/v1", APIKeyEnv: "OPENCODE_API_KEY"},
	"opencode-go": {ID: "opencode-go", Protocol: ChatCompletions, BaseURL: "https://opencode.ai/inference/go/openai/v1",
		APIKeyEnv: "OPENCODE_API_KEY", SessionHeader: "x-opencode-session"},
}

// DefaultTimeout bounds a single provider request.
const DefaultTimeout = 120 * time.Second

// MaxResponseBytes caps a provider response body.
const MaxResponseBytes = 8 << 20

var (
	ErrUnknownProvider = errors.New("provider: unknown provider")
	ErrDisabled        = errors.New("provider: disabled")
	ErrNoKey           = errors.New("provider: no API key")
	ErrInvalidSpec     = errors.New("provider: invalid configuration")
	ErrResponseTooLong = errors.New("provider: response exceeds size limit")
)

// Resolved is a validated provider with its credential loaded.
type Resolved struct {
	Spec
	apiKey string
}

// APIKey returns the credential. Callers must never log it.
func (r Resolved) APIKey() string { return r.apiKey }

// Resolve finds a provider by ID among configured specs (which override
// built-ins with the same ID) and loads its credential.
func Resolve(configured []Spec, id string) (Resolved, error) {
	spec, ok := Builtins[id]
	for _, s := range configured {
		if s.ID == id {
			spec, ok = s, true
		}
	}
	if !ok {
		hint := ""
		if id == "openrouter" {
			hint = " (OpenRouter is not built in; add it under providers: with protocol chat_completions if you want it)"
		}
		return Resolved{}, fmt.Errorf("%w %q%s", ErrUnknownProvider, id, hint)
	}
	if spec.Disabled {
		return Resolved{}, fmt.Errorf("%w: %s", ErrDisabled, id)
	}
	if err := spec.Validate(); err != nil {
		return Resolved{}, err
	}
	key, err := spec.loadKey()
	if err != nil {
		return Resolved{}, err
	}
	if key == "" && !spec.KeyOptional {
		src := spec.APIKeyEnv
		if spec.APIKeyFile != "" {
			src = spec.APIKeyFile
		}
		return Resolved{}, fmt.Errorf("%w for %s (set %s)", ErrNoKey, id, src)
	}
	return Resolved{Spec: spec, apiKey: key}, nil
}

// New validates a spec and pairs it with an already-resolved key.
func New(spec Spec, apiKey string) (Resolved, error) {
	if err := spec.Validate(); err != nil {
		return Resolved{}, err
	}
	return Resolved{Spec: spec, apiKey: apiKey}, nil
}

// Validate checks protocol and base URL. Remote endpoints must use HTTPS;
// plain HTTP is accepted only for loopback hosts. Credentials, queries and
// fragments in the URL are rejected.
func (s Spec) Validate() error {
	switch s.Protocol {
	case ChatCompletions, Responses, Anthropic, Gemini:
	default:
		return fmt.Errorf("%w: %s: protocol %q", ErrInvalidSpec, s.ID, s.Protocol)
	}
	u, err := url.Parse(s.BaseURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: %s: base_url must be an absolute URL", ErrInvalidSpec, s.ID)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: %s: base_url must not contain credentials, query or fragment", ErrInvalidSpec, s.ID)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return fmt.Errorf("%w: %s: plain http is allowed only for loopback hosts", ErrInvalidSpec, s.ID)
		}
	default:
		return fmt.Errorf("%w: %s: unsupported scheme %q", ErrInvalidSpec, s.ID, u.Scheme)
	}
	for k := range s.Headers {
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "x-goog-api-key", "host", "content-length":
			return fmt.Errorf("%w: %s: header %q is managed by ATUM", ErrInvalidSpec, s.ID, k)
		}
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s Spec) loadKey() (string, error) {
	if s.APIKeyFile != "" {
		data, err := os.ReadFile(s.APIKeyFile)
		if err != nil {
			return "", fmt.Errorf("provider %s: read api_key_file: %w", s.ID, err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	if s.APIKeyEnv != "" {
		return strings.TrimSpace(os.Getenv(s.APIKeyEnv)), nil
	}
	return "", nil
}

// Endpoint joins the base URL and a route without duplicating slashes or a
// route the base URL already ends with.
func (r Resolved) Endpoint(route string) string {
	base := strings.TrimRight(r.BaseURL, "/")
	route = "/" + strings.TrimLeft(route, "/")
	if strings.HasSuffix(base, route) {
		return base
	}
	return base + route
}

// Timeout returns the configured request timeout.
func (r Resolved) Timeout() time.Duration {
	if r.TimeoutSeconds > 0 {
		return time.Duration(r.TimeoutSeconds) * time.Second
	}
	return DefaultTimeout
}

// Client returns an HTTP client that never follows redirects, so an
// authenticated request cannot be bounced to another host.
func (r Resolved) Client() *http.Client {
	return &http.Client{
		Timeout: r.Timeout(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Apply sets the protocol's auth header plus configured and session headers.
func (r Resolved) Apply(req *http.Request, sessionID string) {
	req.Header.Set("Content-Type", "application/json")
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	if r.SessionHeader != "" && sessionID != "" {
		req.Header.Set(r.SessionHeader, sessionID)
	}
	if r.apiKey == "" {
		return
	}
	switch r.Protocol {
	case Anthropic:
		req.Header.Set("x-api-key", r.apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	case Gemini:
		req.Header.Set("x-goog-api-key", r.apiKey)
	default:
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}
}

// ReadBody reads at most MaxResponseBytes and closes the body.
func ReadBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxResponseBytes {
		return nil, ErrResponseTooLong
	}
	return data, nil
}

// StatusError formats a non-success response without echoing an unbounded
// body.
func StatusError(id string, resp *http.Response, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 512 {
		msg = msg[:512] + "..."
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		msg = "redirect refused (location not followed for authenticated requests)"
	}
	return fmt.Errorf("%s API error (%d): %s", id, resp.StatusCode, msg)
}
