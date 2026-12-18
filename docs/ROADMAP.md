# Roadmap

What exists, what is known to be wrong, and what would be worth building. No dates: this
is a teaching codebase, not a product plan. Several items below are worked into
[EXERCISES.md](EXERCISES.md).

## Done

The mechanisms below were verified end to end against a running stack (three services
started with their tokens, then the same checks repeated under `docker compose`). That run
predates the current consulting-staffing dataset. On the current data the offline suites
(Python, Go, UI) pass and each of the 15 tools has been called against a live `staffing-api`;
the flows with a real model (`tests/*.ps1`) and the `docker compose` run have not been
repeated yet:

- **One agent loop** serving both `POST /chat/stream` (SSE) and `POST /chat`, so the
  streaming and non-streaming paths cannot diverge. Events: `meta`, `delta`, `tools`,
  `tool_call`, `status`, `tool_result`, `usage`, `heartbeat`, `confirmation`, `error`,
  `done`.
- **15 tools** discovered at request time from the Go tool server (10 read, 5 mutating),
  56 parameters all carrying a description, 5 with enums.
- **Human-in-the-loop writes**: server-side pending action, token-only in the browser,
  arguments never accepted from the client, 404 / 409 / 403 on unknown, replayed and
  foreign tokens, audit row for both confirmed and cancelled decisions.
- **Idempotency**: the confirmation token is forwarded to staffing-api as `Idempotency-Key`;
  a repeated write replays the stored response and creates exactly one record.
- **Two-hop shared secret**: `X-Agent-Token` on the tool server (`/execute_tool` and
  `/context`, 401 without it) and on staffing-api writes, plus a JSON content-type rule that
  blocks cross-site form posts. The tool server refuses to start without its token.
- **Session memory**: ordinal references ("the second engagement") resolved from the tool
  server's per-conversation context, with LRU eviction and a TTL.
- **Durable chat history** in SQLite, scoped to a browser cookie, with a bounded window
  and compaction so per-turn cost stays bounded.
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
- **A bilingual UI** (English and Italian) with a three-panel workspace, dark mode,
  Markdown rendering, streaming with a stop button, and no build step.

## Next

Ordered by how much a reader would learn from building them.

**A native MCP endpoint (JSON-RPC over stdio and HTTP).** Today the tool server speaks a
small HTTP JSON contract shaped like MCP but not MCP
([adr/0001](adr/0001-http-json-tool-server-vs-native-mcp.md)). Adding a real MCP transport
in front of the same `toolDefinitions()` would let any MCP client use these tools, and the
Flask agent would keep working unchanged.

**Authentication.** There is no login: identity is a durable cookie, and staffing-api reads are
open. Before any shared deployment this needs real accounts (OIDC / SSO), per-user scoping
of conversations and audit entries, and per-role limits on which write tools are offered
at all.

**OpenTelemetry export.** The data is already collected per turn (durations, tool calls,
tokens, cost, outcomes); it is emitted as structured logs and stored in `turn_events`.
Exporting spans instead would make a turn readable in any tracing backend, with the tool
calls as child spans.

**Tool-result pagination.** Results are cut at `TOOL_RESULT_MAX_CHARS` with a plain
character slice, so a broad `search_consultants` reaches the model truncated mid-record.
Returning whole records with a count of what was left out, or adding `limit`/`offset` to
the list tools, fixes a failure the system prompt's own examples can trigger.

**The gate at the tool boundary.** The confirmation is enforced in Flask. The tool server
runs a mutating tool for any caller holding `MCP_SHARED_TOKEN`. Requiring a proof of
approval for the exact call would make the gate hold even if the agent is bypassed.

**Resuming the loop after approval.** After a confirmed write the model gets one call with
tools disabled. A real resume would let it continue with the remaining steps of a plan.

**Scenario evaluations in CI.** The current suite proves the plumbing, not the answers.
A fixed set of scenarios (skill gap on a known engagement, ordinal reference, a write that
must trigger confirmation, a prompt-injection attempt in tool data) scored against
expected tool sequences would catch prompt regressions, which are today only caught by
running the live smoke tests by hand.

**Known issues.** An adversarial review produced 29 findings; the three high-severity ones
and four security-related medium/low ones were fixed and tested. The rest are open. Those
marked *confirmed* were verified by reading the code; the others still need reproducing:

- A turn that stops on a confirmation may not persist the assistant message, so reopening
  the conversation shows the question without a reply.
- *Confirmed.* `/chat/confirm` answers `confirmed: true` with no success flag, so the UI
  can present a failed write as successful.
- *Confirmed.* A provider error can drop the user message from the transcript; the legacy
  "show all" rewrite alters the persisted message; a model that rejects `stream_options`
  disables token counting for every model afterwards; `resolve_model` accepts an arbitrary
  id when the OpenRouter catalog is unreachable.
- Upstream exception text may reach the browser or the model on some provider paths.
- *Confirmed.* `analyze_skill_gap` reports every required skill as missing whenever the
  engagement is uncovered, contradicting its own gap count (`ENG-2026-001` lists four
  missing skills with `gap_count` 2); `enroll_consultants_in_course` accepts consultant ids
  that do not exist. The `skill_level` and `role` filters are exact matches, so
  `role=Architect` does not find a `Cloud Architect`.
- *Confirmed.* `GET /engagements/{engagement_id}/gap` is in `openapi/engagements.yaml` but
  is not served by staffing-api.
- *Confirmed.* The default model ids in `app.py` and `.env.example` are dated; pick a
  current one in the model picker or set `LLM_MODEL`.
- Smaller data issues: `assigned_consultants` always null, `total_unfiltered` equal to the
  filtered count, `proposed_at` a plain date on proposals created through the API while the
  seeded ones carry a time, `required_skills` returned as strings where objects would be
  more useful.
- Not from that review: `create_staffing_request` accepts a `daily_rate_min` and
  `daily_rate_max` anywhere between 0 and 10,000,000, a range far too wide for a daily rate
  in EUR.

**Multi-replica tool server.** The session context lives in the process, so the tool
server cannot be scaled horizontally. Moving it to a shared store (or making it derivable
from the chat history) would remove the constraint.

## Ideas

Not planned, but the architecture invites them.

- **Aggregating several tool servers.** One agent, several domains (staffing, finance,
  ticketing), with tool names namespaced per server and the confirmation gate applied
  uniformly.
- **An OpenAPI-to-tool bridge.** The tool definitions and the OpenAPI specs already
  describe the same operations by hand. Generating read tools directly from a spec would
  make adding a backend a configuration change, leaving only the curated, model-friendly
  tools hand-written.
- **Retrieval over staffing documents.** Role descriptions, course syllabi and statements
  of work as a retrieval tool, so answers can cite text instead of only structured fields.
- **Chat platform front ends.** Slack or Teams as an alternative interface. The
  confirmation card is the hard part: it has to become an interactive message that carries
  the same one-time token.
- **Write previews.** Showing the diff a write would produce (before and after) inside the
  confirmation card, computed with a dry-run call.
