package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/Lord1Egypt/atum/internal/agent"
)

// ChatRequest is the JSON body from the frontend.
type ChatRequest struct {
	Messages []ChatMessage `json:"messages"`
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatResponse is what we return to the frontend.
type ChatResponse struct {
	Content   string           `json:"content"`
	Model     string           `json:"model"`
	ToolsUsed []agent.ToolCall `json:"tools_used,omitempty"`
	Usage     *ChatUsage       `json:"usage,omitempty"`
}

type ChatUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// LLMHandler proxies chat requests through the AI agent.
type LLMHandler struct {
	agent *agent.Agent
}

func NewLLMHandler(ag *agent.Agent) *LLMHandler {
	return &LLMHandler{agent: ag}
}

// Chat request bounds: they cap the tokens one request can send to a paid
// provider.
const (
	maxChatBodyBytes = 1 << 20
	maxChatMessages  = 100
	maxChatChars     = 200_000
)

func (h *LLMHandler) HandleChat(w http.ResponseWriter, r *http.Request) {
	var req ChatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxChatBodyBytes)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "messages required")
		return
	}

	if len(req.Messages) > maxChatMessages {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d messages", maxChatMessages))
		return
	}
	total := 0
	for _, m := range req.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			writeError(w, http.StatusBadRequest, "message role must be user or assistant")
			return
		}
		total += len(m.Content)
	}
	if total > maxChatChars {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("messages exceed %d characters", maxChatChars))
		return
	}

	// Convert to agent messages
	var msgs []agent.Message
	for _, m := range req.Messages {
		msgs = append(msgs, agent.Message{Role: m.Role, Content: m.Content})
	}

	// Run the agent (context injection + tool use loop)
	resp, err := h.agent.Run(r.Context(), msgs)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("%s", err.Error()))
		return
	}

	chatResp := ChatResponse{
		Content:   resp.Content,
		Model:     resp.Model,
		ToolsUsed: resp.ToolsUsed,
	}
	if resp.Usage != nil {
		chatResp.Usage = &ChatUsage{
			InputTokens:  resp.Usage.InputTokens,
			OutputTokens: resp.Usage.OutputTokens,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(chatResp)
}
