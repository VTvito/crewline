# Roadmap

What exists, what is missing, what would be worth building. No dates: this is a portfolio
project, not a product plan.

## Done

Verified end to end against the running stack (three services started with their tokens,
then the same checks repeated under `docker compose`):

- **One agent loop** serving both `POST /chat/stream` (SSE) and `POST /chat`, so the
  streaming and non-streaming paths cannot diverge. Events: `meta`, `delta`, `tools`,
  `tool_call`, `status`, `tool_result`, `usage`, `heartbeat`, `confirmation`, `error`,
  `done`.
- **15 tools** discovered at request time from the Go tool server (10 read, 5 mutating),
  56 parameters all carrying a description, 5 with enums.
- **Human-in-the-loop writes**: server-side pending action, token-only in the browser,
  arguments never accepted from the client, 404 / 409 / 403 on unknown, replayed and
  foreign tokens, audit row for both confirmed and cancelled decisions.
- **Idempotency**: the confirmation token is forwarded to hr-api as `Idempotency-Key`;
  a repeated write replays the stored response and creates exactly one record.
- **Two-hop shared secret**: `X-Agent-Token` on the tool server (`/execute_tool` and
  `/context`, 401 without it) and on hr-api writes, plus a JSON content-type rule that
  blocks cross-site form posts. The tool server refuses to start without its token.
- **Session memory**: ordinal references ("the second tender") resolved from the tool
  server's per-conversation context, with LRU eviction and a TTL.
- **Durable chat history** in SQLite, scoped to a browser cookie, with a bounded window
  and compaction so per-turn cost stays flat.
- **Observability**: `request_id` on every log line and response header, `turn_id` per
  turn, structured logs with personal values redacted, token and cost per turn,
  `GET /conversations/<id>/trace`, `GET /audit`.
- **Guardrails**: tool output fenced as data with a per-turn nonce and forged fences
  neutralized, a defensive note on suspicious user messages, an output check that replaces
  an answer leaking the system prompt.
- **Tests**: 130 offline Python tests (fake LLM and fake tool server), Go tests for the
  write guard, idempotency, validation, token handling and enum-vs-seed coverage, a
  Playwright UI check with a mock backend, and PowerShell smoke tests against a live
  stack. CI runs the residue gate, Go, Python, the UI check and a Docker build.
- **A bilingual UI** (Italian and English) with a three-panel workspace, dark mode,
  Markdown rendering, streaming with a stop button, and no build step.

## Next

Ordered by what would most change the project's usefulness.

**A native MCP endpoint (JSON-RPC over stdio and HTTP).** Today the tool server speaks a
small HTTP JSON contract shaped like MCP but not MCP
([adr/0001](adr/0001-http-json-tool-server-vs-native-mcp.md)). Adding a real MCP transport
in front of the same `toolDefinitions()` would let any MCP client use these tools, and the
Flask agent would keep working unchanged.

**Authentication.** There is no login: identity is a durable cookie, and hr-api reads are
open. Before any shared deployment this needs real accounts (OIDC / SSO), per-user scoping
of conversations and audit entries, and per-role limits on which write tools are offered
at all.

**OpenTelemetry export.** The data is already collected per turn (durations, tool calls,
tokens, cost, outcomes); it is emitted as structured logs and stored in `turn_events`.
Exporting spans instead would make a turn readable in any tracing backend, with the tool
calls as child spans.

**Scenario evaluations in CI.** The current suite proves the plumbing, not the answers.
A fixed set of scenarios (skill gap on a known tender, ordinal reference, a write that
must trigger confirmation, a prompt-injection attempt in tool data) scored against
expected tool sequences would catch prompt regressions, which are today only caught by
running the live smoke tests by hand.

**Review findings not yet verified.** An adversarial review produced 29 findings; the
three high-severity ones and four security-related medium/low ones were fixed and tested.
The rest are recorded as hypotheses, not confirmed defects, and should be reproduced
before being fixed:

- A turn that stops on a confirmation may not persist the assistant message, so reopening
  the conversation shows the question without a reply.
- `/chat/confirm` does not return a `result_status`, so the UI may present a failed write
  as successful.
- A provider error may drop the user message from the transcript; the legacy "show all"
  rewrite can alter the persisted message; a model that rejects `stream_options` disables
  token counting for every model afterwards; `resolve_model` accepts an arbitrary id when
  the OpenRouter catalog is unreachable.
- Upstream exception text may reach the browser or the model on some provider paths.
- `analyze_skill_gap` may report every skill as missing, contradicting its own gap count;
  the `livello_competenza` and `ruolo` filters are exact matches against composite titles;
  `enroll_employees_in_course` accepts employee ids that do not exist.
- Smaller data issues: `risorse_assegnate` always null, `total_unfiltered` equal to the
  filtered count, application dates without a time component, `required_skills` returned
  as strings where objects would be more useful.

**Multi-replica tool server.** The session context lives in the process, so the tool
server cannot be scaled horizontally. Moving it to a shared store (or making it derivable
from the chat history) would remove the constraint.

## Ideas

Not planned, but the architecture invites them.

- **Aggregating several tool servers.** One agent, several domains (HR, finance,
  ticketing), with tool names namespaced per server and the confirmation gate applied
  uniformly.
- **An OpenAPI-to-tool bridge.** The tool definitions and the OpenAPI specs already
  describe the same operations by hand. Generating read tools directly from a spec would
  make adding a backend a configuration change, leaving only the curated, model-friendly
  tools hand-written.
- **Retrieval over HR documents.** Job descriptions, course syllabi and tender documents
  as a retrieval tool, so answers can cite text instead of only structured fields.
- **Chat platform front ends.** Slack or Teams as an alternative interface. The
  confirmation card is the hard part: it has to become an interactive message that carries
  the same one-time token.
- **Write previews.** Showing the diff a write would produce (before and after) inside the
  confirmation card, computed with a dry-run call.
