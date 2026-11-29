// internal/subagent/llm.go
package subagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/provider"
)

// LLMCaller makes single-shot LLM API calls (system+user -> text response).
// Unlike the main agent, it has no tool calling or message history —
// sub-agents use it for analysis only.
type LLMCaller struct {
	Provider  string
	Model     string
	MaxTokens int
	// BaseURL is the full request endpoint (Gemini: the API base; the model
	// path is added per call). Empty when the provider is unknown.
	BaseURL string

	// Meter, when set, budgets every request (reserve an upper bound, then
	// settle actual usage). Without a meter requests are refused unless
	// AllowUnmetered is set (tests and offline tools only).
	Meter          budget.Meter
	AllowUnmetered bool

	prov provider.Resolved
	err  error
}

// NewLLMCaller creates an LLMCaller for a built-in provider from a
// "provider/model" string and a key. Unknown providers (including OpenRouter,
// which is not built in) produce a caller whose Call returns an error.
func NewLLMCaller(modelString, apiKey string, maxTokens int) *LLMCaller {
	id, model, _ := strings.Cut(modelString, "/")
	spec, ok := provider.Builtins[id]
	if !ok {
		return &LLMCaller{Provider: id, Model: model, MaxTokens: maxTokens,
			err: fmt.Errorf("%w %q", provider.ErrUnknownProvider, id)}
	}
	prov, err := provider.New(spec, apiKey)
	return newCaller(prov, err, model, maxTokens)
}

// NewLLMCallerFromProvider creates an LLMCaller for a resolved provider.
func NewLLMCallerFromProvider(prov provider.Resolved, model string, maxTokens int) *LLMCaller {
	return newCaller(prov, nil, model, maxTokens)
}

func newCaller(prov provider.Resolved, err error, model string, maxTokens int) *LLMCaller {
	c := &LLMCaller{Provider: prov.ID, Model: model, MaxTokens: maxTokens, prov: prov, err: err}
	if err == nil {
		switch prov.Protocol {
		case provider.Anthropic:
			c.BaseURL = prov.Endpoint("/messages")
		case provider.ChatCompletions:
			c.BaseURL = prov.Endpoint("/chat/completions")
		case provider.Responses:
			c.BaseURL = prov.Endpoint("/responses")
		default:
			c.BaseURL = strings.TrimRight(prov.BaseURL, "/")
		}
	}
	return c
}

// Call sends a single-shot request to the configured LLM provider and returns
// the text response. No tool calling, no message history.
func (c *LLMCaller) Call(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	switch c.prov.Protocol {
	case provider.Anthropic:
		return c.callAnthropic(ctx, systemPrompt, userMessage)
	case provider.ChatCompletions:
		return c.callOpenAI(ctx, systemPrompt, userMessage)
	case provider.Responses:
		return c.callResponses(ctx, systemPrompt, userMessage)
	case provider.Gemini:
		return c.callGoogle(ctx, systemPrompt, userMessage)
	default:
		return "", fmt.Errorf("unsupported provider: %s", c.Provider)
	}
}

func (c *LLMCaller) post(ctx context.Context, endpoint string, body map[string]any) ([]byte, error) {
	raw, _ := json.Marshal(body)
	var ticket budget.Ticket
	switch {
	case c.Meter != nil:
		b, err := budget.UpperBound(len(raw), c.MaxTokens)
		if err != nil {
			return nil, err
		}
		if ticket, err = c.Meter.Reserve(ctx, b); err != nil {
			return nil, fmt.Errorf("sub-agent %s: %w", c.Provider, err)
		}
	case !c.AllowUnmetered:
		return nil, fmt.Errorf("sub-agent %s: %w: no budget meter configured", c.Provider, budget.ErrUndeterminable)
	}
	settle := func(o budget.Outcome, u budget.Usage) error {
		if ticket == nil {
			return nil
		}
		return ticket.Settle(o, u)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
	if err != nil {
		settle(budget.NotSent, budget.Usage{})
		return nil, err
	}
	c.prov.Apply(req, "")
	resp, err := c.prov.Client().Do(req)
	if err != nil {
		settle(budget.Failed, budget.Usage{})
		return nil, fmt.Errorf("%s request failed: %w", c.Provider, err)
	}
	respBody, err := provider.ReadBody(resp)
	if err != nil {
		settle(budget.Failed, budget.Usage{})
		return nil, fmt.Errorf("%s response: %w", c.Provider, err)
	}
	if resp.StatusCode != 200 {
		settle(budget.Failed, budget.Usage{})
		return nil, provider.StatusError(c.Provider, resp, respBody)
	}
	if err := settle(budget.Completed, provider.ParseUsage(c.prov.Protocol, respBody)); err != nil {
		return nil, fmt.Errorf("sub-agent %s: recording usage: %w", c.Provider, err)
	}
	return respBody, nil
}

// ─── Anthropic ───────────────────────────────────────────────────────

func (c *LLMCaller) buildAnthropicBody(system, user string) map[string]any {
	return map[string]any{
		"model":      c.Model,
		"max_tokens": c.MaxTokens,
		"system":     system,
		"messages": []map[string]any{
			{"role": "user", "content": user},
		},
	}
}

func (c *LLMCaller) callAnthropic(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	respBody, err := c.post(ctx, c.BaseURL, c.buildAnthropicBody(systemPrompt, userMessage))
	if err != nil {
		return "", err
	}
	var ar struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text,omitempty"`
		} `json:"content"`
	}
	if err := json.Unmarshal(respBody, &ar); err != nil {
		return "", fmt.Errorf("parse anthropic response: %w", err)
	}

	var textParts []string
	for _, block := range ar.Content {
		if block.Type == "text" {
			textParts = append(textParts, block.Text)
		}
	}
	return strings.Join(textParts, "\n"), nil
}

// ─── OpenAI-compatible Chat Completions ──────────────────────────────

func (c *LLMCaller) buildOpenAIBody(system, user string) map[string]any {
	return map[string]any{
		"model": c.Model,
		"messages": []map[string]any{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"max_tokens": c.MaxTokens,
	}
}

func (c *LLMCaller) callOpenAI(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	respBody, err := c.post(ctx, c.BaseURL, c.buildOpenAIBody(systemPrompt, userMessage))
	if err != nil {
		return "", err
	}
	var or struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBody, &or); err != nil {
		return "", fmt.Errorf("parse response: %w", err)
	}

	if len(or.Choices) == 0 {
		return "", fmt.Errorf("no response from model")
	}
	return or.Choices[0].Message.Content, nil
}

// ─── OpenAI Responses API ────────────────────────────────────────────

func (c *LLMCaller) callResponses(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	respBody, err := c.post(ctx, c.BaseURL, map[string]any{
		"model": c.Model, "instructions": systemPrompt, "input": userMessage,
		"max_output_tokens": c.MaxTokens, "store": false,
	})
	if err != nil {
		return "", err
	}
	var rr struct {
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if err := json.Unmarshal(respBody, &rr); err != nil {
		return "", fmt.Errorf("parse responses output: %w", err)
	}
	var parts []string
	for _, o := range rr.Output {
		if o.Type == "message" {
			for _, ct := range o.Content {
				if ct.Type == "output_text" {
					parts = append(parts, ct.Text)
				}
			}
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("no text output from model")
	}
	return strings.Join(parts, "\n"), nil
}

// ─── Google Gemini ───────────────────────────────────────────────────

func (c *LLMCaller) buildGoogleBody(system, user string) map[string]any {
	return map[string]any{
		"contents": []map[string]any{
			{
				"role":  "user",
				"parts": []map[string]any{{"text": user}},
			},
		},
		"systemInstruction": map[string]any{
			"parts": []map[string]any{{"text": system}},
		},
		"generationConfig": map[string]any{
			"maxOutputTokens": c.MaxTokens,
		},
	}
}

func (c *LLMCaller) callGoogle(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	// The key is sent in the x-goog-api-key header, never in the URL.
	endpoint := c.prov.Endpoint("/models/" + url.PathEscape(c.Model) + ":generateContent")
	respBody, err := c.post(ctx, endpoint, c.buildGoogleBody(systemPrompt, userMessage))
	if err != nil {
		return "", err
	}
	var gr struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text,omitempty"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBody, &gr); err != nil {
		return "", fmt.Errorf("parse google response: %w", err)
	}

	if len(gr.Candidates) == 0 {
		return "", fmt.Errorf("no response from model")
	}

	var textParts []string
	for _, part := range gr.Candidates[0].Content.Parts {
		if part.Text != "" {
			textParts = append(textParts, part.Text)
		}
	}
	return strings.Join(textParts, "\n"), nil
}
