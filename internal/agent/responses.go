package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Lord1Egypt/atum/internal/budget"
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
		respBody, done, err := a.providerCall(ctx, prov, prov.Endpoint("/responses"), raw)
		if err != nil {
			return nil, err
		}

		var rr struct {
			Model  string            `json:"model"`
			Status string            `json:"status"`
			Output []json.RawMessage `json:"output"`
			Usage  *struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(respBody, &rr); err != nil {
			done(budget.Usage{})
			return nil, fmt.Errorf("parse response: %w", err)
		}
		u := budget.Usage{}
		if rr.Usage != nil {
			u = budget.Usage{Known: true, InputTokens: rr.Usage.InputTokens, OutputTokens: rr.Usage.OutputTokens}
		}
		if err := usage.add(u, done); err != nil {
			return nil, err
		}
		if rr.Error != nil {
			return nil, fmt.Errorf("%s error: %s", prov.ID, rr.Error.Message)
		}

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
				args, argsErr := parseToolArgs([]byte(head.Arguments))
				calls = append(calls, ToolCall{ID: head.CallID, Name: head.Name, Input: args, ArgsError: argsErr})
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
