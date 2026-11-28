package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/Lord1Egypt/atum/internal/provider"
)

// runResponses is the tool loop for the OpenAI Responses API (POST
// /responses). Conversation state is sent each turn and store=false keeps
// it out of the provider's storage.
func (a *Agent) runResponses(ctx context.Context, prov provider.Resolved, model, systemPrompt string, messages []Message, toolDefs []ToolDef) (*Response, error) {
	var input []any
	for _, m := range messages {
		if m.Role == "user" || m.Role == "assistant" {
			input = append(input, map[string]any{"role": m.Role, "content": m.Content})
		}
	}
	var tools []map[string]any
	for _, t := range toolDefs {
		tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.InputSchema})
	}

	var used []ToolCall
	var usage Usage
	for i := 0; i < maxToolIterations; i++ {
		body := map[string]any{
			"model":             model,
			"instructions":      systemPrompt,
			"input":             input,
			"tools":             tools,
			"max_output_tokens": a.cfg.Agent.Model.MaxTokens,
			"store":             false,
		}
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, "POST", prov.Endpoint("/responses"), bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		prov.Apply(req, a.sessionID)
		resp, err := prov.Client().Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s request failed: %w", prov.ID, err)
		}
		respBody, err := provider.ReadBody(resp)
		if err != nil {
			return nil, fmt.Errorf("%s response: %w", prov.ID, err)
		}
		if resp.StatusCode != 200 {
			return nil, provider.StatusError(prov.ID, resp, respBody)
		}

		var rr struct {
			Model  string            `json:"model"`
			Status string            `json:"status"`
			Output []json.RawMessage `json:"output"`
			Usage  struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(respBody, &rr); err != nil {
			return nil, fmt.Errorf("parse response: %w", err)
		}
		if rr.Error != nil {
			return nil, fmt.Errorf("%s error: %s", prov.ID, rr.Error.Message)
		}
		usage.InputTokens += rr.Usage.InputTokens
		usage.OutputTokens += rr.Usage.OutputTokens

		var texts []string
		var calls []ToolCall
		for _, item := range rr.Output {
			var head struct {
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(item, &head) != nil {
				continue
			}
			switch head.Type {
			case "message":
				for _, c := range head.Content {
					if c.Type == "output_text" {
						texts = append(texts, c.Text)
					}
				}
			case "function_call":
				var args map[string]any
				json.Unmarshal([]byte(head.Arguments), &args)
				calls = append(calls, ToolCall{ID: head.CallID, Name: head.Name, Input: args})
				// The function_call item must be echoed back before its output.
				input = append(input, item)
			}
		}
		if len(calls) == 0 {
			return &Response{Content: strings.Join(texts, "\n"), Model: rr.Model, ToolsUsed: used, Usage: &usage}, nil
		}
		for _, tc := range calls {
			used = append(used, tc)
			res := a.tools.Execute(ctx, tc)
			input = append(input, map[string]any{"type": "function_call_output", "call_id": tc.ID, "output": res.Content})
		}
	}
	return &Response{Content: "Agent reached maximum tool iterations.", ToolsUsed: used, Usage: &usage}, nil
}
