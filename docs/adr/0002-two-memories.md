# ADR 0002 — Two memories: durable chat history and in-RAM tool context

**Status:** accepted.

## Context

Two different questions have to be answered across turns.

1. *What did we say?* — the transcript, which must survive a restart, must be re-openable
   from the conversation list, and must not grow the cost of every future turn.
2. *What does "the second engagement" refer to?* — the exact list a tool returned, in the order
   it returned it, with the ids the next tool call needs.

Answering the second question from the transcript is possible but fragile: the model would
have to re-read its own prose, where the list may have been truncated, reformatted or
summarized away by compaction. Answering the first question from the tool server is worse:
the tool server would become a conversation store with no durability requirements of its
own.

## Decision

Keep two memories, each owned by the service that produces it.

- **Chat history** lives in SQLite next to the Flask agent (`chat_store.py`:
  `conversations`, `messages`, `turn_events`, `pending_actions`, `audit_log`). It is the
  durable record, scoped to the `crewline_client_id` cookie. Only a bounded window of it is sent
  to the model, plus a compaction summary.
- **Tool session context** lives in the Go tool server's process memory, keyed by the same
  `conversation_id`: defined projects, `last_queried_engagements`, `last_search_results`. The
  tools write it as a side effect of returning results; the agent reads it through
  `GET /context` and injects a condensed index into the system prompt.

The `conversation_id` doubles as the tool-server `session_id`, so re-opening a conversation
reuses its tool context when the server has not evicted it.

## Consequences

Good:

- Ordinal references work on the data the tool actually returned, not on the model's
  rendering of it.
- The tool context is small and disposable: capped lists (`MAX_SESSION_RESULTS`), LRU
  eviction at `MAX_SESSIONS`, cleanup after `SESSION_TTL_MIN`. It can be lost without
  losing anything the user owns.
- The history can grow without bound on disk while per-turn token cost stays bounded, because
  what reaches the model is a window plus a summary.
- Each store can be inspected on its own: `GET /conversations/<id>/messages` and
  `GET /conversations/<id>/trace` on one side, `GET /context?session_id=` on the other.

Bad, and accepted:

- **The tool context is lost on restart.** After a restart "the second engagement" cannot be
  resolved until the user asks for a list again. Business data is unaffected; only the
  shortcut is.
- **The tool server cannot be scaled horizontally.** Two replicas would answer from two
  different session maps. Single process is a deliberate limit, recorded in
  [ROADMAP.md](../ROADMAP.md).
- **Two places to look** when a reference resolves oddly: the injected index in the prompt,
  and the window of history.
- **Compaction is lossy by design.** Once older turns are folded into a summary, detail
  that was never in the tool context is gone from what the model sees, although it is still
  on disk.

## Alternatives considered

- **One memory: everything in the transcript.** Simplest, but ordinal resolution then
  depends on prose surviving truncation and summarization, and the tool server would need
  the full history passed to it on every call.
- **One memory: everything in the tool server.** Would have made the tool server the
  conversation store, with durability, ownership and deletion concerns it has no business
  having.
- **Tool context in SQLite too.** Would remove the restart limitation and allow several
  replicas, at the cost of a schema and a write on every read tool. Reasonable next step if
  the tool server ever needs to scale; not worth it for a single-process demo.
