# ADR 0003 — Server-side pending actions for human-in-the-loop writes

**Status:** accepted.

## Context

Five of the fifteen tools change staffing data: they open a staffing request, create an
engagement, enroll consultants in a course, change availability, submit a proposal. A language model decides
when to call them, from text a user typed, sometimes with data the model read from another
tool's output. Executing those calls directly is not acceptable, and asking the model to
ask for permission in prose is not a control: the same model that can be talked into a
write can be talked into skipping the question.

So the pause has to be enforced by code. The question is where the pending call is kept
while the user decides.

The obvious implementation is to send the tool name and arguments to the browser, show
them, and have the browser post them back on confirmation. That makes the browser the
source of truth for what gets executed.

## Decision

When a turn produces a call to a tool flagged `Mutating: true`:

1. the turn **stops** before executing it;
2. the tool name, arguments, a human summary, the owning conversation and `client_id`, the
   language and the model are stored in the `pending_actions` table with a TTL
   (`PENDING_ACTION_TTL_S`), returning a random token;
3. the SSE `confirmation` event carries the token, the summary and the arguments **for
   display**;
4. `POST /chat/confirm` accepts only `{token, confirmed, lang?, model?}`. The executed
   arguments are read from the store, never from the request;
5. the token is claimed atomically, then passed to the tool call as
   `params.idempotency_key`, which the tool server forwards to staffing-api as `Idempotency-Key`;
6. the decision — `confirmed` or `cancelled` — and its outcome are written to `audit_log`,
   and a `confirm_result` trace event is recorded.

A shared secret on each hop (`MCP_SHARED_TOKEN`, `STAFFING_API_TOKEN`) plus a JSON content-type
rule on staffing-api writes keep callers without the secret from reaching the lower services
directly. This holds only with a non-default secret: the tool server does not itself check
that a write was confirmed, so whoever holds the token can call a mutating tool.

## Consequences

Good:

- **Tampering with the browser changes nothing.** Editing the arguments in the
  confirmation payload, or posting a crafted body to `/chat/confirm`, cannot change what
  runs.
- **One token, one write.** `claim_pending_action` is atomic (a second submit gets 409) and
  the same token is the idempotency key downstream, so even a replay that somehow passed
  the claim would replay staffing-api's stored response instead of writing twice.
- **Ownership and expiry are checked**: unknown or expired token 404, already decided 409,
  token belonging to another browser 403, read-only mode 403.
- **Cancelling is a real outcome**: it writes a `cancelled` tool message so the transcript
  stays valid for the next turn, records an audit row, and answers `confirmed:false`.
- The audit log answers "who changed what, and was it approved" without reading logs.

Bad, and accepted:

- **The turn is split in two.** The confirmation path does not resume the loop:
  `/chat/confirm` rebuilds the message window from the persisted history and makes one
  LLM call, with tools disabled, to phrase the outcome. That is a second code path to keep in agreement with
  the main loop, and one of the recorded open findings is that the interrupted turn may not
  persist its assistant message.
- **Pending actions hold user-supplied data at rest**, including whatever personal fields
  the write needed. An hourly housekeeping thread deletes rows that expired more than a
  day ago, so an unconfirmed action stays on disk for up to about 24 hours after its TTL.
- **Only one pending action is shown at a time** in the UI, and a turn that wanted several
  writes halts on the first one; the remaining calls of that round receive a "skipped"
  result.
- **Batch writes are awkward.** Approving twenty enrollments means twenty confirmations
  unless the model groups them into one call.

## Alternatives considered

- **Arguments round-tripped through the browser.** Simplest to build, and it makes the
  client authoritative over a privileged operation. Rejected.
- **Signed arguments (a JWT-like blob the client returns).** Removes the table, but the
  ciphertext still lives in the browser, revocation and single-use need server state
  anyway, and the audit row has to be written server-side regardless.
- **A confirmation the model asks for in prose.** No enforcement, no audit, no idempotency.
  This is what the prompt is told *not* to do: the system shows the card, the model does not
  ask.
- **An allow-list of "safe" writes executed without confirmation.** Tempting for
  low-impact updates such as availability, but the boundary would be a judgement call made
  at development time about data whose sensitivity depends on the organization. Every write
  goes through the same gate.
