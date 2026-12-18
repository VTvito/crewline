---
name: add-tool
description: Add a new tool to the Go tool server, or change an existing one, covering definition, handler, dispatch, confirmation, redaction, tests, prompts and docs. Use when asked to add, extend or modify a tool in mcp-server/tool_server.go.
---

# Add or change a tool

`mcp-server/tool_server.go` is the single source of tool truth. Flask discovers
tools from `/list_tools`, so a read tool needs no Python change. A write tool
does, see step 4.

Never rename an existing tool or parameter: the prompts and the UI use the names.

## 0. Decide first

- **Read or write?** Anything that changes staffing-api data is a write.
- **Does staffing-api have the endpoint?** Check `openapi/*.yaml` and
  `staffing-api/handlers.go`. If it is missing, extend the spec and the handler
  (with a test) before the tool. New write routes must stay behind `writeGuard`.

## 1. Definition: `toolDefinitions()`

- Copy the closest existing tool. Start `Parameters` with `sessionParam()`.
- `Description`: what it does, when to use it, what it returns. At least 40
  characters (tested).
- Every parameter has a `Type`, a `Description` and an `Example`. Add `Enum`
  (lower case, declared in the shared `enum*` vars) and `Format` where they apply.
- Array of objects: set `Items`, otherwise the model is told it holds strings.
- **Write tool: `Mutating: true`.** Without it Flask runs the call with no
  confirmation. Also say "Requires human confirmation." in the description.

## 2. Handler and `dispatch()`

Write `func (s *ToolServer) toolXxx(params map[string]interface{}) ToolResponse`
and add its `case` to `dispatch()`.

- Read tools: start with `requireSession`, call `s.apiGet`, map errors with
  `upstreamFailure`.
- Write tools: validate with `newValidator` (`requireID`, `optEnum`, `optDate`...)
  and return on `v.result()` **before** any request. Then, as in
  `toolCreateStaffingRequest`: take `v.idempotencyKey()`, pass it to
  `s.apiRequest`, call `auditWrite`, return `apiWriteResponse`.
- `url.PathEscape` for path segments, `url.QueryEscape` for query values.
- Comma-ok on every type assertion over a JSON map; use `listOf` for lists.

## 3. Personal data

`redactedKeys` (Go) and `redact_args()` (`flask-agent/app.py`) mask
`first_name`, `last_name`, `full_name`, `email`, `phone`. If the tool takes
another personal field, add it to **both**. Do not put personal values in
`log.Printf` or in the `ids` passed to `auditWrite`.

## 4. Flask and prompts

- Write tool: add a branch to `_summarize_action()` in `flask-agent/app.py`, in
  English and Italian. It is the sentence the user approves, so name the target
  and the effect. Without it the prompt falls back to "run action <name>".
- Write tool: add it to the data-modifying tools and to the fields to collect in
  **both** `SYSTEM_PROMPT.en.md` and `SYSTEM_PROMPT.it.md`.
- UI labels, in both languages of `static/i18n.js`: `tool_<name>` and an
  `arg_<name>` for each new parameter of a write. Without them the UI shows the
  bare name. Write tool: add its record id field to `RECORD_KEYS` in
  `static/js/gate.js`, so the receipt can show the id.
- Read tool: mention it in both prompts only if the model needs a routing hint.

## 5. Tests: `mcp-server/tool_server_test.go`

- `TestListToolsShape`: total count, `wantTools` and, for writes, `wantMutating`.
- `TestHealth`: `tools_count`.
- Writes: at least one invalid case in `TestWriteToolValidation`, plus the tool
  name in its `session_id` list. Extend `fakeStaffingAPI` if the path is new.
- New enum: a check in `TestEnumsCoverSeedData`. New personal field:
  `TestRedactParams`.

## 6. Counts in the docs

A new tool changes "15 tools (10 read, 5 mutating)". Find every mention:

```
git grep -nE "\b15 tools|fifteen|tools_count|10 read|5 (mutating|writes)"
```

Also update the tool lists in `docs/ARCHITECTURE.md` and the mapping table in
`openapi/README.md`.

## 7. Verify

1. Go: `go build ./...`, `go vet ./...` and `go test ./...` in each module you
   touched; `gofmt -l staffing-api mcp-server` prints nothing.
2. Python: `flask-agent\venv\Scripts\python.exe -m pytest flask-agent\tests -q`.
3. Follow `rebuild-mcp` to restart the server and call the tool once.
4. For a write, or any change to the gate, ask for a `hitl-reviewer` pass.
