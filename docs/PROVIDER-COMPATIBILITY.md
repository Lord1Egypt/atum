# Model provider compatibility

The chat agent and the sub-agents resolve their model through one registry, `internal/provider`. You select a model with `agent.model.primary: <provider-id>/<model-id>`. Connecting another OpenAI-compatible service is a configuration change only. ATUM never picks a provider on its own and never falls back to another one.

## Built-in providers

| ID | Protocol | Base URL | Key | Status |
|---|---|---|---|---|
| `anthropic` | Anthropic Messages | `https://api.anthropic.com/v1` | `ANTHROPIC_API_KEY` | Existing integration; not re-tested against the live API in this change |
| `openai` | Chat Completions | `https://api.openai.com/v1` | `OPENAI_API_KEY` | Contract tested with a mock server |
| `deepseek` | Chat Completions | `https://api.deepseek.com/v1` | `DEEPSEEK_API_KEY` | Contract tested with a mock server |
| `google` | Gemini generateContent | `https://generativelanguage.googleapis.com/v1beta` | `GOOGLE_AI_API_KEY`, sent in the `x-goog-api-key` header | Mock tested; key never appears in the URL |
| `ollama` | Chat Completions | `http://localhost:11434/v1` | optional | Local |
| `opencode` | Chat Completions | `https://opencode.ai/inference/openai/v1` | `OPENCODE_API_KEY` | Endpoint from the OpenCode console docs; **live call NOT RUN** |
| `opencode-go` | Chat Completions | `https://opencode.ai/inference/go/openai/v1` | `OPENCODE_API_KEY` | Sends a stable `x-opencode-session` per agent; **live call NOT RUN** |
| `mock` | scripted | none | none | Offline fixture agent (`mock/fixture-agent`) |

**OpenRouter is not built in.** A `openrouter/...` model fails with an explicit error until you add an `openrouter` provider under `providers:` yourself.

## Adding or overriding a provider

```yaml
providers:
  - id: my-gateway              # used as agent.model.primary: my-gateway/<model>
    protocol: chat_completions  # chat_completions | responses | anthropic | gemini
    base_url: https://llm.example.com/v1
    api_key_env: MY_GATEWAY_KEY # or api_key_file: /run/secrets/my_gateway_key
    headers:                    # optional extra headers (auth headers are managed by ATUM)
      X-Team: research
    session_header: ""          # e.g. x-opencode-session
    timeout_seconds: 120
    key_optional: false
    disabled: false
    price_input_per_mtok: 0.27   # USD per million tokens; check the provider's current price list
    price_output_per_mtok: 1.10  # omit if unknown (then cost caps cannot be used)
```

An entry whose `id` matches a built-in replaces that built-in. This is how you point `openai` at a compatible proxy.

## OpenAI Responses API

`protocol: responses` uses `POST /responses`. The system prompt is sent as `instructions`, the conversation as `input`, and tools as `{"type":"function"}`. Each `function_call` output item is echoed back, followed by its `function_call_output`. `store: false` is always set, so the provider does not keep conversation state, and usage is added up from `usage.input_tokens` and `usage.output_tokens`. Sub-agents support the same protocol. A mock-server round trip is tested; a live call is NOT RUN.

## Safety rules enforced in code

- `base_url` must be absolute. Remote hosts must use HTTPS; plain HTTP is accepted only for loopback (`localhost`, `127.0.0.1`, `::1`).
- `base_url` may not contain credentials, a query string or a fragment.
- `Authorization`, `x-api-key`, `x-goog-api-key`, `Host` and `Content-Length` cannot be set through `headers`.
- Authenticated requests **never follow redirects**. A 3xx is reported as an error, so a key cannot be bounced to another host.
- Response bodies are capped at 8 MiB. Error messages include at most 512 bytes of the provider's response.
- Each provider's key goes only to that provider's configured endpoint. Keys are loaded from an environment variable or a file, never from the config file itself.
- The route is appended without duplication. A `base_url` that already ends in `/chat/completions` is used as is.

## Not yet implemented

- Global daily and monthly spend limits across experiments and chat. Per-experiment token and USD caps exist (docs/EXPERIMENTS.md).
- Model discovery (`/models`), capability negotiation, streaming, retries with `Retry-After`, circuit breakers.
- Live checks against OpenCode, DeepSeek, GLM, Qwen, MiniMax or Kimi. These need your credentials and explicit approval to spend.
- API keys stored by `atum models setup` in the encrypted vault are **not** read by the agent; only environment variables and key files are (audit G0-22).
