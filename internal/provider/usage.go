package provider

import (
	"encoding/json"

	"github.com/Lord1Egypt/atum/internal/budget"
)

// ParseUsage extracts billed tokens from a successful response body. Known
// is false when the response carries no usage metadata; categories billed
// as input (cache reads and writes, tool-use prompts) or output (reasoning
// or thinking tokens reported separately) are included.
func ParseUsage(p Protocol, body []byte) budget.Usage {
	switch p {
	case Anthropic:
		var raw struct {
			Usage *struct {
				Input      int64 `json:"input_tokens"`
				Output     int64 `json:"output_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
				CacheRead  int64 `json:"cache_read_input_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &raw) != nil || raw.Usage == nil {
			return budget.Usage{}
		}
		u := raw.Usage
		return budget.Usage{Known: true, InputTokens: u.Input + u.CacheWrite + u.CacheRead, OutputTokens: u.Output}
	case ChatCompletions:
		var raw struct {
			Usage *struct {
				Prompt     int64 `json:"prompt_tokens"`
				Completion int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &raw) != nil || raw.Usage == nil {
			return budget.Usage{}
		}
		return budget.Usage{Known: true, InputTokens: raw.Usage.Prompt, OutputTokens: raw.Usage.Completion}
	case Responses:
		var raw struct {
			Usage *struct {
				Input  int64 `json:"input_tokens"`
				Output int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &raw) != nil || raw.Usage == nil {
			return budget.Usage{}
		}
		return budget.Usage{Known: true, InputTokens: raw.Usage.Input, OutputTokens: raw.Usage.Output}
	case Gemini:
		var raw struct {
			Usage *struct {
				Prompt   int64 `json:"promptTokenCount"`
				Output   int64 `json:"candidatesTokenCount"`
				Thoughts int64 `json:"thoughtsTokenCount"`
				ToolUse  int64 `json:"toolUsePromptTokenCount"`
			} `json:"usageMetadata"`
		}
		if json.Unmarshal(body, &raw) != nil || raw.Usage == nil {
			return budget.Usage{}
		}
		u := raw.Usage
		return budget.Usage{Known: true, InputTokens: u.Prompt + u.ToolUse, OutputTokens: u.Output + u.Thoughts}
	}
	return budget.Usage{}
}
