# ADR 0001 — An HTTP JSON tool server instead of native MCP

**Status:** accepted. Revisit when an external MCP client needs these tools.

## Context

The agent needs business tools (search consultants, analyze an engagement's skill gap, open
a staffing request). The obvious protocol is the Model Context Protocol: JSON-RPC over stdio or
streamable HTTP, with `tools/list` and `tools/call`, supported by a growing set of clients.

Two things pulled the other way:

- The only client is our own Flask agent, and it discovers tools over HTTP at request time.
  A JSON-RPC session layer would add framing, initialization and capability negotiation
  without changing what the agent does with the answer.
- Everything must be inspectable with `curl` during a demo: a reviewer should be able to
  list the tools and run one in two commands, and see exactly what the model saw.

The name stayed: the server is referred to as an MCP-style tool server, and the repo keeps
the directory name `mcp-server/`.

## Decision

Implement a small HTTP JSON contract with four endpoints — `GET /health`,
`GET /list_tools`, `POST /execute_tool`, `GET /context` — and keep the tool definitions in
a single Go slice (`toolDefinitions()`) that both the contract and any future transport can
read.

The shape deliberately mirrors MCP: a tool is a name, a description and a parameter list;
execution takes a tool name and a parameter object and returns a result or a typed error
code. The differences are that it is plain request/response HTTP, that errors are HTTP 200
with `success:false` plus a `code`, and that there is no session negotiation — the session
is just an id passed in the parameters.

## Consequences

Good:

- The contract fits on one page ([DEVELOPMENT.md](../DEVELOPMENT.md#4-the-tool-server-http-contract))
  and is testable with `curl` and with Go tests that stand up a fake staffing-api.
- Adding a tool is one Go change; the agent picks it up on the next `/list_tools` (cached
  for `TOOLS_CACHE_TTL`).
- Authentication is an ordinary header (`X-Agent-Token`), and the same middleware protects
  the context endpoint.
- The tool definitions are already the right shape for MCP, so the port is additive.

Bad, and accepted:

- **No MCP client can use these tools today.** An editor or desktop client that speaks MCP
  sees nothing. This is the real cost, and it is the first item in
  [ROADMAP.md](../ROADMAP.md).
- We carry our own error taxonomy (`validation_error`, `not_found`, `upstream_error`,
  `unauthorized`, `unknown_tool`, `internal`) instead of inheriting one.
- Anyone reading "MCP" in the repo may expect JSON-RPC; the documentation has to say
  plainly that it is MCP-shaped, not MCP.
- Features MCP gives for free — resources, prompts, progress notifications, server-initiated
  messages — would have to be designed here if they were ever needed.

## Alternatives considered

- **Native MCP over stdio.** Best fit for a desktop client, worst fit for a three-container
  demo where the tool server must also be reachable from a browser-driven smoke test.
- **Native MCP over streamable HTTP.** The right long-term answer, and the reason the tool
  definitions were kept in one place. Deferred because it buys nothing for the only client
  that exists.
- **Tools inside the Flask agent.** Fewer moving parts, but business logic and orchestration
  would share a process, and the write path would lose the network boundary where the shared
  secret is checked.
