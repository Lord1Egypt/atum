package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// protocolVersion is sent on every request after initialization.
const protocolVersion = "2025-06-18"

// HTTPClient connects to a remote MCP server over Streamable HTTP. The
// operator configures the URL; models never choose it. Requests carry a
// deadline, redirects are refused (a bearer token is never sent to another
// host), and responses are size-bounded.
type HTTPClient struct {
	name    string
	url     string
	token   string
	headers map[string]string
	timeout time.Duration
	http    *http.Client

	mu      sync.Mutex
	session string
	nextID  atomic.Int64
	tools   []Tool
	running atomic.Bool
	// slots bounds concurrent tool calls to this server.
	slots chan struct{}
}

// NewHTTPClient validates the endpoint and returns a client. token may be
// empty. Remote endpoints must use HTTPS; plain HTTP is allowed only for
// loopback hosts.
func NewHTTPClient(name, endpoint, token string, headers map[string]string, timeout time.Duration) (*HTTPClient, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("mcp %s: url must be absolute without credentials or fragment", name)
	}
	switch u.Scheme {
	case "https":
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("mcp %s: plain http is allowed only for loopback hosts", name)
		}
	default:
		return nil, fmt.Errorf("mcp %s: unsupported scheme %q", name, u.Scheme)
	}
	for k := range headers {
		switch strings.ToLower(k) {
		case "authorization", "mcp-session-id", "mcp-protocol-version", "host", "content-length", "content-type", "accept":
			return nil, fmt.Errorf("mcp %s: header %q is managed by ATUM", name, k)
		}
	}
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	return &HTTPClient{
		slots: make(chan struct{}, maxConcurrentCalls),
		name:  name, url: endpoint, token: token, headers: headers, timeout: timeout,
		http: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

func (c *HTTPClient) Name() string    { return c.name }
func (c *HTTPClient) Tools() []Tool   { return c.tools }
func (c *HTTPClient) IsRunning() bool { return c.running.Load() }
func (c *HTTPClient) Stop()           { c.running.Store(false) }

// Start performs initialize, notifications/initialized and tools/list.
func (c *HTTPClient) Start() error {
	c.running.Store(true)
	if _, err := c.call(context.Background(), "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "atum", "version": "0.4.0"},
	}); err != nil {
		c.Stop()
		return fmt.Errorf("mcp %s: initialize: %w", c.name, err)
	}
	if err := c.post(context.Background(), map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, 0, nil); err != nil {
		c.Stop()
		return fmt.Errorf("mcp %s: initialized: %w", c.name, err)
	}
	res, err := c.call(context.Background(), "tools/list", nil)
	if err != nil {
		c.Stop()
		return fmt.Errorf("mcp %s: tools/list: %w", c.name, err)
	}
	var tl struct {
		Tools []Tool `json:"tools"`
	}
	raw, _ := json.Marshal(res)
	if err := json.Unmarshal(raw, &tl); err != nil {
		c.Stop()
		return fmt.Errorf("mcp %s: tools/list: %w", c.name, err)
	}
	c.tools = tl.Tools
	return nil
}

// maxConcurrentCalls bounds in-flight tool calls per HTTP MCP server.
const maxConcurrentCalls = 4

// CallTool invokes a tool and returns its text content, bounded like stdio.
func (c *HTTPClient) CallTool(ctx context.Context, name string, args map[string]any) (string, error) {
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	res, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	return toolText(name, res)
}

func (c *HTTPClient) call(ctx context.Context, method string, params any) (any, error) {
	if !c.running.Load() {
		return nil, fmt.Errorf("%w: %s", ErrNotRunning, c.name)
	}
	id := c.nextID.Add(1)
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	var out rpcReply
	if err := c.post(ctx, req, id, &out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, fmt.Errorf("mcp error %d: %s", out.Error.Code, out.Error.Message)
	}
	return out.Result, nil
}

type rpcReply struct {
	ID     *json.RawMessage `json:"id"`
	Result any              `json:"result"`
	Error  *RPCError        `json:"error"`
}

// post sends one JSON-RPC message. For requests (id > 0) it reads the reply
// with that ID from a JSON body or an SSE stream.
func (c *HTTPClient) post(parent context.Context, msg any, id int64, out *rpcReply) error {
	body, _ := json.Marshal(msg)
	ctx, cancel := context.WithTimeout(parent, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", protocolVersion)
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	c.mu.Lock()
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	c.mu.Unlock()

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %s after %s", ErrTimeout, c.name, c.timeout)
		}
		return fmt.Errorf("mcp %s: %w", c.name, err)
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.mu.Lock()
		c.session = sid
		c.mu.Unlock()
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("mcp %s: redirect refused", c.name)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("mcp %s: authorization failed (%d)", c.name, resp.StatusCode)
	}
	if id == 0 {
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("mcp %s: notification rejected (%d)", c.name, resp.StatusCode)
		}
		return nil
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("mcp %s: HTTP %d: %s", c.name, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	limited := io.LimitReader(resp.Body, maxLineBytes)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return readSSE(limited, id, out, c.name)
	}
	if err := json.NewDecoder(limited).Decode(out); err != nil {
		return fmt.Errorf("mcp %s: bad response: %w", c.name, err)
	}
	return checkID(out, id, c.name)
}

// readSSE returns the first JSON-RPC message in the stream with our ID,
// skipping notifications and other events.
func readSSE(r io.Reader, id int64, out *rpcReply, name string) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLineBytes)
	var data strings.Builder
	flush := func() bool {
		defer data.Reset()
		if data.Len() == 0 {
			return false
		}
		var msg rpcReply
		if json.Unmarshal([]byte(data.String()), &msg) != nil || checkID(&msg, id, name) != nil {
			return false
		}
		*out = msg
		return true
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if flush() {
				return nil
			}
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if flush() {
		return nil
	}
	return fmt.Errorf("mcp %s: stream ended without a reply", name)
}

func checkID(m *rpcReply, id int64, name string) error {
	var got int64
	if m.ID == nil || json.Unmarshal(*m.ID, &got) != nil || got != id {
		return fmt.Errorf("mcp %s: reply id mismatch", name)
	}
	return nil
}

// toolText extracts text content from a tools/call result.
func toolText(name string, result any) (string, error) {
	raw, _ := json.Marshal(result)
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	text := string(raw)
	if err := json.Unmarshal(raw, &r); err == nil && len(r.Content) > 0 {
		var parts []string
		for _, ct := range r.Content {
			if ct.Type == "text" {
				parts = append(parts, ct.Text)
			}
		}
		text = strings.Join(parts, "\n")
		if r.IsError {
			return "", fmt.Errorf("mcp tool %s reported an error: %.500s", name, text)
		}
	}
	if len(text) > MaxResultBytes {
		text = text[:MaxResultBytes] + "\n[truncated by ATUM]"
	}
	return text, nil
}
