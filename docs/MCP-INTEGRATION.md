# External MCP servers

ATUM can attach external Model Context Protocol servers to give the agent extra **read-only** tools, for example market data, news or analysis. External tools are untrusted. They never get execution authority, because ATUM executes only through its own virtual execution gateway.

## Configuration

```yaml
mcp:
  servers:
    - name: ctrader-data
      command: /usr/local/bin/my-mcp-server   # stdio transport
      args: []
      env: []                # only what this server needs
      enabled: true
      attest_read_only: true # you confirm the credentials cannot change external state
      timeout_seconds: 30    # per call; a hung server is stopped
      allow_tools:           # exact tool names to expose; empty = none
        - get_quote
        - get_symbols
    - name: news
      url: https://mcp.example.com/mcp   # Streamable HTTP transport
      auth_token_env: NEWS_MCP_TOKEN     # bearer token read from this variable
      headers: {X-Team: research}        # optional; auth/session headers are managed by ATUM
      enabled: true
      attest_read_only: true
      allow_tools: [get_news]

experiments:
  allowed_external_tools: [news__get_news]   # exact exposed names experiments may call; empty = none
```

## Enforced rules

| Rule | Behavior |
|---|---|
| Read-only attestation | A server is connected only with `attest_read_only: true`: your statement that its configured credentials are read-only **on the provider side** (for example a data-only API key or OAuth scope). ATUM cannot verify what an external server does; tool names and annotations are not proof. Without the attestation, or with an empty `allow_tools`, the server is not connected. |
| Default deny | Only tools listed in `allow_tools` are exposed. A server with no list exposes nothing. |
| Experiments | Autonomous experiment runs may call an external tool only if its exact exposed name is in `experiments.allowed_external_tools`; operator chat may use every allowlisted tool. Unregistered tool names are refused and never reach a server. |
| Audit | Every external call writes an audit record (server, tool, argument and result sizes, duration, outcome); argument and result content are not recorded. |
| Environment | A stdio server receives only `PATH`, `HOME`, locale and temp variables plus its own `env` list, never ATUM's API keys or token. |
| No execution tools | Tool names that look like trading or funds operations are never exposed, even when allowlisted. That covers `place`, `submit`, `cancel`, `amend`, `buy`, `sell`, `withdraw`, `transfer`, `deposit`, `execute`, `trade`, `order`, `liquidate`, and close/flatten paired with position/all. Read tools such as `get_orders` or `list_trades` are not affected. |
| Namespacing | Tools are exposed as `<server>__<tool>`, using only `[A-Za-z0-9_-]` and at most 64 characters, which is what model APIs accept. Routing uses exact names. Collisions and duplicate server names are refused. |
| Untrusted labeling | Tool descriptions and every result are marked as untrusted external data that must not be followed as instructions. |
| Bounded calls | Each call has a deadline (default 30 s). On timeout the server is stopped, since a late reply would desynchronize the stream. Messages are capped at 4 MiB and results passed to the model at 64 KiB. |
| Protocol | `initialize`, then `notifications/initialized`, then `tools/list`. Responses are matched by ID, and notifications or stray output are skipped. An `isError` result becomes an error. |

## Streamable HTTP transport

- JSON-RPC goes over POST. Replies may be JSON or an SSE stream; notifications in the stream are skipped, and the reply with the matching ID is used.
- `Mcp-Session-Id` from `initialize` is sent on later requests, along with `MCP-Protocol-Version: 2025-06-18`.
- The URL must be HTTPS unless the host is loopback, with no credentials or fragment. Redirects are refused, so the token is never forwarded, and 401/403 are reported as authorization failures.
- The same deadlines, size caps, allowlist, execution-tool block and untrusted labeling apply as for stdio.
- `TestFiveServerComposition` runs three stdio and two HTTP servers at once (one unreachable): tools are namespaced, execution tools are denied everywhere, and composed calls go to the right server.

## Not yet implemented

- `tools/list` pagination, cancellation notifications, automatic reconnect, OAuth flows (static bearer tokens only), and a GET listener for server-initiated messages.
- A live check against your own MCP servers: NOT RUN.
- ATUM's own inbound research MCP server. Its tools currently return `unsupported` (G1-a) instead of fabricated data.
