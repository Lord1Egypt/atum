// internal/agent/agent.go
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/engine"
	"github.com/Lord1Egypt/atum/internal/memory"
	"github.com/Lord1Egypt/atum/internal/provider"
	"github.com/Lord1Egypt/atum/internal/risk"
)

const maxToolIterations = 10

// Message represents a chat message with optional tool use.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`  // assistant requested tool calls
	ToolResult string     `json:"tool_result,omitempty"` // result of a tool call
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// Response is what the agent returns to the API handler.
type Response struct {
	Content   string     `json:"content"`
	Model     string     `json:"model"`
	ToolsUsed []ToolCall `json:"tools_used,omitempty"`
	Usage     *Usage     `json:"usage,omitempty"`
}

// Usage tracks token consumption.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	// Unknown is true when at least one provider response carried no usage
	// metadata, so the totals are a lower bound.
	Unknown bool `json:"usage_unknown,omitempty"`
}

// Agent orchestrates the LLM + tool use loop.
type Agent struct {
	cfg     *config.Config
	tools   *ToolRegistry
	context *ContextBuilder
	memory  *memory.Store
	// sessionID is stable for the agent's lifetime and sent to providers
	// that document a session header.
	sessionID string
	// global is the process-wide daily budget (see SetGlobalMeter).
	global *budget.DailyMeter
}

// New creates a new market agent.
func New(cfg *config.Config, adapters map[string]adapter.TradingAdapter, riskEngine *risk.Engine, mem *memory.Store, bus *engine.EventBus, db *sql.DB) *Agent {
	return &Agent{
		sessionID: uuid.NewString(),
		cfg:       cfg,
		tools:     NewToolRegistry(adapters, riskEngine, bus, db),
		context:   NewContextBuilder(cfg, adapters, riskEngine, mem),
		memory:    mem,
	}
}

// SetSubAgentInsight feeds a sub-agent's latest analysis into this agent's
// system prompt.
func (a *Agent) SetSubAgentInsight(eventType, text string) {
	a.context.SetSubAgentInsight(eventType, text)
}

// SetMCPBridge connects external MCP tools to the agent.
func (a *Agent) SetMCPBridge(bridge MCPBridge) {
	a.tools.SetMCPBridge(bridge)
}

// SetAlertService connects the alert service to agent tools.
func (a *Agent) SetAlertService(svc AlertService) {
	a.tools.SetAlertService(svc)
}

// Run executes the agent loop: build context → send to LLM → handle tool calls → repeat.
func (a *Agent) Run(ctx context.Context, messages []Message) (*Response, error) {
	providerID := a.cfg.Agent.Model.Provider()
	model := a.cfg.Agent.Model.ModelName()

	if providerID == "" || model == "" {
		return nil, fmt.Errorf("no LLM model configured. Run: atum models setup")
	}
	// Order idempotency keys are namespaced by this run, so provider tool-call
	// IDs (which may repeat across runs or restarts) never collide.
	ctx = withRunID(ctx, uuid.NewString())
	if providerID == "mock" {
		return a.runMock(ctx, model, messages)
	}
	prov, err := provider.Resolve(a.cfg.Providers, providerID)
	if err != nil {
		return nil, err
	}

	// Build rich system prompt with real-time data
	systemPrompt := a.context.BuildSystemPrompt(ctx)
	toolDefs := a.tools.DefinitionsFor(ctx)

	var allToolsUsed []ToolCall
	var totalUsage Usage

	switch prov.Protocol {
	case provider.Anthropic:
		return a.runAnthropic(ctx, prov, model, systemPrompt, messages, toolDefs, allToolsUsed, totalUsage)
	case provider.ChatCompletions:
		return a.runOpenAI(ctx, prov, model, systemPrompt, messages, toolDefs, allToolsUsed, totalUsage)
	case provider.Responses:
		return a.runResponses(ctx, prov, model, systemPrompt, messages, toolDefs)
	case provider.Gemini:
		return a.runGoogle(ctx, prov, model, systemPrompt, messages, toolDefs, allToolsUsed, totalUsage)
	default:
		return nil, fmt.Errorf("unsupported protocol %q for provider %s", prov.Protocol, prov.ID)
	}
}

// ─── Anthropic Agent Loop ────────────────────────────────────────────

func (a *Agent) runAnthropic(ctx context.Context, prov provider.Resolved, model, systemPrompt string, messages []Message, toolDefs []ToolDef, allToolsUsed []ToolCall, totalUsage Usage) (*Response, error) {
	// Build Anthropic messages
	var anthMsgs []map[string]any
	for _, m := range messages {
		if m.Role == "system" {
			continue
		}
		anthMsgs = append(anthMsgs, map[string]any{"role": m.Role, "content": m.Content})
	}

	// Build Anthropic tools
	var anthTools []map[string]any
	for _, t := range toolDefs {
		anthTools = append(anthTools, map[string]any{
			"name":         t.Name,
			"description":  t.Description,
			"input_schema": t.InputSchema,
		})
	}

	for i := 0; i < maxToolIterations; i++ {
		body := map[string]any{
			"model":      model,
			"max_tokens": a.cfg.Agent.Model.MaxTokens,
			"system":     systemPrompt,
			"messages":   anthMsgs,
			"tools":      anthTools,
		}

		raw, _ := json.Marshal(body)
		respBody, done, err := a.providerCall(ctx, prov, prov.Endpoint("/messages"), raw)
		if err != nil {
			return nil, err
		}

		var ar struct {
			Content []struct {
				Type  string          `json:"type"`
				Text  string          `json:"text,omitempty"`
				ID    string          `json:"id,omitempty"`
				Name  string          `json:"name,omitempty"`
				Input json.RawMessage `json:"input,omitempty"`
			} `json:"content"`
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
			Usage      *struct {
				InputTokens              int64 `json:"input_tokens"`
				OutputTokens             int64 `json:"output_tokens"`
				CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
				CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(respBody, &ar); err != nil {
			done(budget.Usage{})
			return nil, fmt.Errorf("parse response: %w", err)
		}
		u := budget.Usage{}
		if ar.Usage != nil {
			u = budget.Usage{Known: true, OutputTokens: ar.Usage.OutputTokens,
				InputTokens: ar.Usage.InputTokens + ar.Usage.CacheCreationInputTokens + ar.Usage.CacheReadInputTokens}
		}
		if err := totalUsage.add(u, done); err != nil {
			return nil, err
		}

		// Check if we have tool calls
		var textParts []string
		var toolCalls []ToolCall
		var assistantContent []map[string]any

		for _, block := range ar.Content {
			switch block.Type {
			case "text":
				textParts = append(textParts, block.Text)
				assistantContent = append(assistantContent, map[string]any{
					"type": "text",
					"text": block.Text,
				})
			case "tool_use":
				input, argsErr := parseToolArgs(block.Input)
				tc := ToolCall{ID: block.ID, Name: block.Name, Input: input, ArgsError: argsErr}
				toolCalls = append(toolCalls, tc)
				allToolsUsed = append(allToolsUsed, tc)
				assistantContent = append(assistantContent, map[string]any{
					"type":  "tool_use",
					"id":    block.ID,
					"name":  block.Name,
					"input": input,
				})
			}
		}

		// If no tool calls, we're done
		if len(toolCalls) == 0 || ar.StopReason == "end_turn" {
			return &Response{
				Content:   strings.Join(textParts, "\n"),
				Model:     ar.Model,
				ToolsUsed: allToolsUsed,
				Usage:     &totalUsage,
			}, nil
		}

		// Add assistant message with tool_use blocks
		anthMsgs = append(anthMsgs, map[string]any{
			"role":    "assistant",
			"content": assistantContent,
		})

		// Execute tools and add results
		var toolResults []map[string]any
		for _, tc := range toolCalls {
			result := a.tools.Execute(ctx, tc)
			toolResults = append(toolResults, map[string]any{
				"type":        "tool_result",
				"tool_use_id": tc.ID,
				"content":     result.Content,
				"is_error":    result.IsError,
			})
		}

		anthMsgs = append(anthMsgs, map[string]any{
			"role":    "user",
			"content": toolResults,
		})
	}

	return &Response{
		Content:   "Agent reached maximum tool iterations. Please try a simpler request.",
		ToolsUsed: allToolsUsed,
		Usage:     &totalUsage,
	}, nil
}

// ─── OpenAI-compatible Agent Loop ────────────────────────────────────

func (a *Agent) runOpenAI(ctx context.Context, prov provider.Resolved, model, systemPrompt string, messages []Message, toolDefs []ToolDef, allToolsUsed []ToolCall, totalUsage Usage) (*Response, error) {
	// Build OpenAI messages
	oaiMsgs := []map[string]any{
		{"role": "system", "content": systemPrompt},
	}
	for _, m := range messages {
		if m.Role == "system" {
			continue
		}
		oaiMsgs = append(oaiMsgs, map[string]any{"role": m.Role, "content": m.Content})
	}

	// Build OpenAI tools (function calling format)
	var oaiTools []map[string]any
	for _, t := range toolDefs {
		oaiTools = append(oaiTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.InputSchema,
			},
		})
	}

	for i := 0; i < maxToolIterations; i++ {
		body := map[string]any{
			"model":       model,
			"messages":    oaiMsgs,
			"tools":       oaiTools,
			"max_tokens":  a.cfg.Agent.Model.MaxTokens,
			"temperature": a.cfg.Agent.Model.Temperature,
		}

		raw, _ := json.Marshal(body)
		respBody, done, err := a.providerCall(ctx, prov, prov.Endpoint("/chat/completions"), raw)
		if err != nil {
			return nil, err
		}

		var or struct {
			Choices []struct {
				Message struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls,omitempty"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Model string `json:"model"`
			Usage *struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(respBody, &or); err != nil {
			done(budget.Usage{})
			return nil, fmt.Errorf("parse response: %w", err)
		}
		u := budget.Usage{}
		if or.Usage != nil {
			u = budget.Usage{Known: true, InputTokens: or.Usage.PromptTokens, OutputTokens: or.Usage.CompletionTokens}
		}
		if err := totalUsage.add(u, done); err != nil {
			return nil, err
		}

		if len(or.Choices) == 0 {
			return nil, fmt.Errorf("no response from model")
		}

		choice := or.Choices[0]

		// If no tool calls, we're done
		if len(choice.Message.ToolCalls) == 0 || choice.FinishReason == "stop" {
			return &Response{
				Content:   choice.Message.Content,
				Model:     or.Model,
				ToolsUsed: allToolsUsed,
				Usage:     &totalUsage,
			}, nil
		}

		// Add assistant message with tool calls
		assistantMsg := map[string]any{
			"role":       "assistant",
			"content":    choice.Message.Content,
			"tool_calls": choice.Message.ToolCalls,
		}
		oaiMsgs = append(oaiMsgs, assistantMsg)

		// Execute tools and add results
		for _, tc := range choice.Message.ToolCalls {
			input, argsErr := parseToolArgs([]byte(tc.Function.Arguments))
			toolCall := ToolCall{ID: tc.ID, Name: tc.Function.Name, Input: input, ArgsError: argsErr}
			allToolsUsed = append(allToolsUsed, toolCall)

			result := a.tools.Execute(ctx, toolCall)
			oaiMsgs = append(oaiMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      result.Content,
			})
		}
	}

	return &Response{
		Content:   "Agent reached maximum tool iterations.",
		ToolsUsed: allToolsUsed,
		Usage:     &totalUsage,
	}, nil
}

// ─── Google Gemini Agent Loop ────────────────────────────────────────

func (a *Agent) runGoogle(ctx context.Context, prov provider.Resolved, model, systemPrompt string, messages []Message, toolDefs []ToolDef, allToolsUsed []ToolCall, totalUsage Usage) (*Response, error) {
	// Build Gemini contents
	var contents []map[string]any
	for _, m := range messages {
		if m.Role == "system" {
			continue
		}
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]any{{"text": m.Content}},
		})
	}

	// Build Gemini tools
	var funcDecls []map[string]any
	for _, t := range toolDefs {
		funcDecls = append(funcDecls, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"parameters":  t.InputSchema,
		})
	}

	geminiTools := []map[string]any{
		{"function_declarations": funcDecls},
	}

	for i := 0; i < maxToolIterations; i++ {
		body := map[string]any{
			"contents":          contents,
			"systemInstruction": map[string]any{"parts": []map[string]any{{"text": systemPrompt}}},
			"tools":             geminiTools,
			"generationConfig": map[string]any{
				"maxOutputTokens": a.cfg.Agent.Model.MaxTokens,
				"temperature":     a.cfg.Agent.Model.Temperature,
			},
		}

		raw, _ := json.Marshal(body)
		// The key travels in the x-goog-api-key header, never in the URL,
		// so it cannot appear in errors or logs.
		respBody, done, err := a.providerCall(ctx, prov, prov.Endpoint("/models/"+url.PathEscape(model)+":generateContent"), raw)
		if err != nil {
			return nil, err
		}

		var gr struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text         string `json:"text,omitempty"`
						FunctionCall *struct {
							Name string          `json:"name"`
							Args json.RawMessage `json:"args"`
						} `json:"functionCall,omitempty"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			UsageMetadata *struct {
				PromptTokenCount        int64 `json:"promptTokenCount"`
				CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
				ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
				ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal(respBody, &gr); err != nil {
			done(budget.Usage{})
			return nil, fmt.Errorf("parse response: %w", err)
		}
		u := budget.Usage{}
		if m := gr.UsageMetadata; m != nil {
			// Thinking tokens are billed as output.
			u = budget.Usage{Known: true, InputTokens: m.PromptTokenCount + m.ToolUsePromptTokenCount,
				OutputTokens: m.CandidatesTokenCount + m.ThoughtsTokenCount}
		}
		if err := totalUsage.add(u, done); err != nil {
			return nil, err
		}

		if len(gr.Candidates) == 0 {
			return nil, fmt.Errorf("no response from model")
		}

		var textParts []string
		var functionCalls []struct {
			Name    string
			Args    map[string]any
			ArgsErr string
		}

		for _, part := range gr.Candidates[0].Content.Parts {
			if part.Text != "" {
				textParts = append(textParts, part.Text)
			}
			if part.FunctionCall != nil {
				args, argsErr := parseToolArgs(part.FunctionCall.Args)
				functionCalls = append(functionCalls, struct {
					Name    string
					Args    map[string]any
					ArgsErr string
				}{Name: part.FunctionCall.Name, Args: args, ArgsErr: argsErr})
			}
		}

		if len(functionCalls) == 0 {
			return &Response{
				Content:   strings.Join(textParts, "\n"),
				Model:     model,
				ToolsUsed: allToolsUsed,
				Usage:     &totalUsage,
			}, nil
		}

		// Add model response to contents
		var modelParts []map[string]any
		for _, t := range textParts {
			modelParts = append(modelParts, map[string]any{"text": t})
		}
		for _, fc := range functionCalls {
			modelParts = append(modelParts, map[string]any{
				"functionCall": map[string]any{"name": fc.Name, "args": fc.Args},
			})
		}
		contents = append(contents, map[string]any{
			"role":  "model",
			"parts": modelParts,
		})

		// Execute and add function responses
		var responseParts []map[string]any
		for j, fc := range functionCalls {
			// Gemini calls carry no ID; make one unique within the run.
			tc := ToolCall{ID: fmt.Sprintf("gemini-%d-%d-%s", i, j, fc.Name), Name: fc.Name, Input: fc.Args, ArgsError: fc.ArgsErr}
			allToolsUsed = append(allToolsUsed, tc)
			result := a.tools.Execute(ctx, tc)
			responseParts = append(responseParts, map[string]any{
				"functionResponse": map[string]any{
					"name":     fc.Name,
					"response": map[string]any{"result": result.Content},
				},
			})
		}
		contents = append(contents, map[string]any{
			"role":  "user",
			"parts": responseParts,
		})
	}

	return &Response{
		Content:   "Agent reached maximum tool iterations.",
		ToolsUsed: allToolsUsed,
		Usage:     &totalUsage,
	}, nil
}
