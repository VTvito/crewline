"""
chat_store.py — SQLite-backed persistence for chat conversations (Crewline).

Why this exists
---------------
Originally the chat history lived only in the Flask *signed-cookie* session: it was
capped to the last 20 messages (to stay under the ~4KB cookie limit), expired after
1h, and was lost on every server restart. There was no way to keep, list, or reopen
past conversations.

This module gives each user (identified by a durable ``client_id`` cookie, since the
app has no login) a persistent, multi-conversation history stored in a single SQLite
file — durable across restarts, with no extra service to run.

IMPORTANT — persistence vs. context window (cost):
This module stores the *full* history on disk. It does NOT decide how much of it is
sent to the LLM. ``app.py`` keeps sending only a bounded recent window (plus an
optional compaction summary), so the per-message token cost stays flat regardless of
how long a conversation grows. See ``get_recent_messages`` / ``set_summary``.

Schema
------
conversations(id, client_id, title, model, lang, summary, summary_upto, created_at,
              updated_at)
messages(id, conversation_id, role, content, created_at,
         tool_calls, tool_call_id, name, turn_id, model,
         usage_prompt_tokens, usage_completion_tokens)
    role ∈ user | assistant | tool. An assistant message may carry ``tool_calls``
    (JSON, OpenAI shape) and a ``tool`` message carries ``tool_call_id`` + ``name``,
    so the replayed history includes what the tools returned (memory of actions).
turn_events(id, conversation_id, turn_id, seq, kind, payload_json, duration_ms,
            created_at)
    Per-turn trace (tool_call | tool_result | usage | confirmation |
    confirm_result | error) shown in the Agent panel.
pending_actions(token PK, conversation_id, client_id, tool, arguments_json, summary,
                created_at, expires_at, used_at, decision, tool_call_id, turn_id,
                lang, model)
    Server-side HITL state: the browser only ever sees the token.
audit_log(id, ts, client_id, conversation_id, tool, arguments_json, summary,
          decision, result_status, error)
    One row per confirmed/cancelled write.

Concurrency
-----------
The Flask dev server is threaded, so we open a fresh connection per call with
``check_same_thread=False``, enable WAL journaling, and set a busy timeout to avoid
"database is locked" under light concurrent access. This is more than enough for a
single-instance demo; swap for Postgres if you ever need real multi-process scale.
"""

import os
import json
import uuid
import sqlite3
import logging
from contextlib import closing
from datetime import datetime, timezone, timedelta

logger = logging.getLogger(__name__)

# Resolve the DB path once. Default lives under flask-agent/data/ so it sits next to
# the app and is easy to .gitignore. Override with CHAT_DB_PATH.
_DEFAULT_DB_PATH = os.path.join(os.path.dirname(__file__), "data", "chat.db")
DB_PATH = os.getenv("CHAT_DB_PATH", _DEFAULT_DB_PATH)

# Columns added to ``messages`` after the first release. init_db() applies them with
# ALTER TABLE, guarding "duplicate column" so it stays idempotent on old DB files.
_MESSAGE_COLUMNS_V2 = (
    ("tool_calls", "TEXT"),
    ("tool_call_id", "TEXT"),
    ("name", "TEXT"),
    ("turn_id", "TEXT"),
    ("model", "TEXT"),
    ("usage_prompt_tokens", "INTEGER"),
    ("usage_completion_tokens", "INTEGER"),
)


def _now():
    """UTC timestamp as an ISO-8601 string (sortable, locale-neutral)."""
    return datetime.now(timezone.utc).isoformat()


def _connect():
    """Open a tuned SQLite connection. Caller is responsible for closing it
    (use ``with closing(_connect()) as conn``)."""
    conn = sqlite3.connect(DB_PATH, timeout=5.0, check_same_thread=False)
    conn.row_factory = sqlite3.Row
    # WAL allows readers concurrent with a writer; busy_timeout retries instead of
    # failing immediately when the (brief) write lock is held.
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute("PRAGMA busy_timeout=5000")
    conn.execute("PRAGMA foreign_keys=ON")
    return conn


def init_db():
    """Create tables and indexes if they don't exist. Safe to call on every boot."""
    os.makedirs(os.path.dirname(DB_PATH) or ".", exist_ok=True)
    with closing(_connect()) as conn, conn:
        conn.executescript(
            """
            CREATE TABLE IF NOT EXISTS conversations (
                id            TEXT PRIMARY KEY,
                client_id     TEXT NOT NULL,
                title         TEXT,
                model         TEXT,
                lang          TEXT,
                summary       TEXT,
                summary_upto  INTEGER NOT NULL DEFAULT 0,
                created_at    TEXT NOT NULL,
                updated_at    TEXT NOT NULL
            );

            CREATE TABLE IF NOT EXISTS messages (
                id               INTEGER PRIMARY KEY AUTOINCREMENT,
                conversation_id  TEXT NOT NULL,
                role             TEXT NOT NULL,
                content          TEXT NOT NULL,
                created_at       TEXT NOT NULL,
                FOREIGN KEY (conversation_id) REFERENCES conversations(id) ON DELETE CASCADE
            );

            CREATE TABLE IF NOT EXISTS turn_events (
                id               INTEGER PRIMARY KEY AUTOINCREMENT,
                conversation_id  TEXT NOT NULL,
                turn_id          TEXT NOT NULL,
                seq              INTEGER NOT NULL,
                kind             TEXT NOT NULL,
                payload_json     TEXT NOT NULL,
                duration_ms      INTEGER,
                created_at       TEXT NOT NULL,
                FOREIGN KEY (conversation_id) REFERENCES conversations(id) ON DELETE CASCADE
            );

            CREATE TABLE IF NOT EXISTS pending_actions (
                token            TEXT PRIMARY KEY,
                conversation_id  TEXT NOT NULL,
                client_id        TEXT NOT NULL,
                tool             TEXT NOT NULL,
                arguments_json   TEXT NOT NULL,
                summary          TEXT,
                created_at       TEXT NOT NULL,
                expires_at       TEXT NOT NULL,
                used_at          TEXT,
                decision         TEXT,
                tool_call_id     TEXT,
                turn_id          TEXT,
                lang             TEXT,
                model            TEXT
            );

            CREATE TABLE IF NOT EXISTS audit_log (
                id               INTEGER PRIMARY KEY AUTOINCREMENT,
                ts               TEXT NOT NULL,
                client_id        TEXT NOT NULL,
                conversation_id  TEXT,
                tool             TEXT NOT NULL,
                arguments_json   TEXT NOT NULL,
                summary          TEXT,
                decision         TEXT NOT NULL,
                result_status    TEXT NOT NULL,
                error            TEXT
            );

            CREATE INDEX IF NOT EXISTS idx_conv_client
                ON conversations(client_id, updated_at DESC);
            CREATE INDEX IF NOT EXISTS idx_msg_conv
                ON messages(conversation_id, id);
            CREATE INDEX IF NOT EXISTS idx_turn_events_conv
                ON turn_events(conversation_id, id);
            CREATE INDEX IF NOT EXISTS idx_audit_client
                ON audit_log(client_id, id DESC);
            """
        )
        # Additive migration for DB files created before the v2 message columns.
        for col, decl in _MESSAGE_COLUMNS_V2:
            try:
                conn.execute(f"ALTER TABLE messages ADD COLUMN {col} {decl}")
            except sqlite3.OperationalError as e:
                if "duplicate column" not in str(e).lower():
                    raise
    logger.info(f"🗄️  Chat store ready at {DB_PATH}")


# ── Conversations ────────────────────────────────────────────────────────────
def create_conversation(client_id, title=None, model=None, lang=None):
    """Insert a new (empty) conversation and return its id."""
    conv_id = str(uuid.uuid4())
    ts = _now()
    with closing(_connect()) as conn, conn:
        conn.execute(
            "INSERT INTO conversations "
            "(id, client_id, title, model, lang, summary, summary_upto, created_at, updated_at) "
            "VALUES (?, ?, ?, ?, ?, NULL, 0, ?, ?)",
            (conv_id, client_id, title, model, lang, ts, ts),
        )
    return conv_id


def get_conversation(conv_id):
    """Return the conversation row as a dict, or None if it doesn't exist."""
    with closing(_connect()) as conn:
        row = conn.execute(
            "SELECT * FROM conversations WHERE id = ?", (conv_id,)
        ).fetchone()
    return dict(row) if row else None


def list_conversations(client_id):
    """Return this client's conversations (most-recently-updated first) with a
    lightweight message count, for the sidebar."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            """
            SELECT c.id, c.title, c.model, c.lang, c.created_at, c.updated_at,
                   (SELECT COUNT(*) FROM messages m
                     WHERE m.conversation_id = c.id AND m.role IN ('user', 'assistant'))
                       AS message_count
            FROM conversations c
            WHERE c.client_id = ?
            ORDER BY c.updated_at DESC
            """,
            (client_id,),
        ).fetchall()
    return [dict(r) for r in rows]


def rename_conversation(conv_id, title):
    """Set a conversation's title. Returns True if a row was updated."""
    with closing(_connect()) as conn, conn:
        cur = conn.execute(
            "UPDATE conversations SET title = ?, updated_at = ? WHERE id = ?",
            (title, _now(), conv_id),
        )
    return cur.rowcount > 0


def delete_conversation(conv_id):
    """Delete a conversation and (via ON DELETE CASCADE) its messages/events."""
    with closing(_connect()) as conn, conn:
        cur = conn.execute("DELETE FROM conversations WHERE id = ?", (conv_id,))
    return cur.rowcount > 0


def set_conversation_meta(conv_id, model=None, lang=None):
    """Best-effort update of the model/lang last used in a conversation."""
    sets, params = [], []
    if model is not None:
        sets.append("model = ?")
        params.append(model)
    if lang is not None:
        sets.append("lang = ?")
        params.append(lang)
    if not sets:
        return
    params.append(conv_id)
    with closing(_connect()) as conn, conn:
        conn.execute(
            f"UPDATE conversations SET {', '.join(sets)} WHERE id = ?", params
        )


# ── Messages ─────────────────────────────────────────────────────────────────
def append_message(conv_id, role, content, tool_calls=None, tool_call_id=None,
                   name=None, turn_id=None, model=None, usage_prompt_tokens=None,
                   usage_completion_tokens=None):
    """Append a message and bump the conversation's updated_at. Returns the new
    message id.

    ``tool_calls`` is the OpenAI-shaped list for an assistant message that
    requested tools; ``tool_call_id``/``name`` identify a ``role='tool'`` result.
    ``content`` is coerced to a string (assistant tool-call turns may have None)."""
    ts = _now()
    tc_json = json.dumps(tool_calls, ensure_ascii=False) if tool_calls else None
    with closing(_connect()) as conn, conn:
        cur = conn.execute(
            "INSERT INTO messages (conversation_id, role, content, created_at, "
            "tool_calls, tool_call_id, name, turn_id, model, "
            "usage_prompt_tokens, usage_completion_tokens) "
            "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
            (conv_id, role, content if content is not None else "", ts,
             tc_json, tool_call_id, name, turn_id, model,
             usage_prompt_tokens, usage_completion_tokens),
        )
        conn.execute(
            "UPDATE conversations SET updated_at = ? WHERE id = ?", (ts, conv_id)
        )
    return cur.lastrowid


def _row_to_openai(r):
    """Map a messages row to the OpenAI chat message shape."""
    role = r["role"]
    m = {"role": role, "content": r["content"]}
    if role == "assistant" and r["tool_calls"]:
        try:
            m["tool_calls"] = json.loads(r["tool_calls"])
        except (TypeError, ValueError):
            pass
        if not m["content"]:
            m["content"] = None
    elif role == "tool":
        m["tool_call_id"] = r["tool_call_id"] or ""
        if r["name"]:
            m["name"] = r["name"]
    return m


def get_messages(conv_id):
    """Return ALL messages for a conversation (for re-populating the UI), oldest
    first, as {id, role, content, created_at, tool_calls?, tool_call_id?, name?,
    turn_id, model} dicts. The UI decides how to render tool rows."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT id, role, content, created_at, tool_calls, tool_call_id, name, "
            "turn_id, model, usage_prompt_tokens, usage_completion_tokens "
            "FROM messages WHERE conversation_id = ? ORDER BY id ASC",
            (conv_id,),
        ).fetchall()
    out = []
    for r in rows:
        d = {"id": r["id"], "role": r["role"], "content": r["content"],
             "created_at": r["created_at"], "turn_id": r["turn_id"], "model": r["model"]}
        if r["tool_calls"]:
            try:
                d["tool_calls"] = json.loads(r["tool_calls"])
            except (TypeError, ValueError):
                d["tool_calls"] = []
        if r["role"] == "tool":
            d["tool_call_id"] = r["tool_call_id"]
            d["name"] = r["name"]
        if r["usage_prompt_tokens"] is not None or r["usage_completion_tokens"] is not None:
            d["usage"] = {"prompt_tokens": r["usage_prompt_tokens"],
                          "completion_tokens": r["usage_completion_tokens"]}
        out.append(d)
    return out


def get_message_count(conv_id, after_id=0):
    """Number of messages in a conversation (optionally only those with id >
    after_id — used to decide when a compaction pass is worthwhile)."""
    with closing(_connect()) as conn:
        row = conn.execute(
            "SELECT COUNT(*) AS n FROM messages "
            "WHERE conversation_id = ? AND id > ?",
            (conv_id, after_id),
        ).fetchone()
    return row["n"] if row else 0


def normalize_window(msgs):
    """Make a slice of history valid for the chat API:
      - never start the window with an orphan ``tool`` message;
      - drop ``tool`` messages whose assistant ``tool_calls`` message is outside
        the window (or was dropped);
      - an assistant ``tool_calls`` message missing one of its tool results (e.g.
        an interrupted turn) loses its ``tool_calls`` (kept as plain text if it
        had any, dropped otherwise).
    Pure function over OpenAI-shaped dicts, so it can be unit-tested directly."""
    # Pass 1: drop tool messages not preceded (in-window) by a matching tool call.
    known_ids = set()
    pass1 = []
    for m in msgs:
        if m.get("role") == "tool":
            if m.get("tool_call_id") in known_ids:
                pass1.append(m)
            continue
        if m.get("role") == "assistant" and m.get("tool_calls"):
            for tc in m["tool_calls"]:
                if isinstance(tc, dict) and tc.get("id"):
                    known_ids.add(tc["id"])
        pass1.append(m)
    # Pass 2: every tool_call must have its result; otherwise strip the calls.
    # Stripping an assistant turn also orphans the results it DID get, so those
    # tool messages are dropped as well — a tool message with no preceding
    # tool_calls makes the provider reject the whole request.
    answered = {m.get("tool_call_id") for m in pass1 if m.get("role") == "tool"}
    kept_ids = set()
    pass2 = []
    for m in pass1:
        if m.get("role") == "assistant" and m.get("tool_calls"):
            ids = [tc.get("id") for tc in m["tool_calls"] if isinstance(tc, dict)]
            if all(i in answered for i in ids):
                kept_ids.update(i for i in ids if i)
                pass2.append(m)
            elif m.get("content"):
                pass2.append({"role": "assistant", "content": m["content"]})
            # else: drop the dangling tool-call turn entirely
            continue
        pass2.append(m)
    return [m for m in pass2 if m.get("role") != "tool" or m.get("tool_call_id") in kept_ids]


def get_recent_messages(conv_id, limit, after_id=0):
    """Return the LAST ``limit`` messages with id > ``after_id`` as OpenAI-shaped
    dicts in chronological order (assistant ``tool_calls`` and ``tool`` results
    included). This is what gets sent to the LLM (the cost-bounded window); pass
    ``after_id`` = the conversation's summary_upto so already summarized messages
    are not resent. The slice is normalized so it never starts with an orphan
    tool message."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT role, content, tool_calls, tool_call_id, name FROM messages "
            "WHERE conversation_id = ? AND id > ? "
            "ORDER BY id DESC LIMIT ?",
            (conv_id, after_id, limit),
        ).fetchall()
    return normalize_window([_row_to_openai(r) for r in reversed(rows)])


# ── Compaction support ───────────────────────────────────────────────────────
def get_messages_for_compaction(conv_id, keep_recent, after_id=0):
    """Return the messages that should be folded into the summary: those with
    id > ``after_id``, EXCLUDING the most recent ``keep_recent`` (which stay in the
    live window). Returns (rows, new_summary_upto) where rows is a list of
    {id, role, content, tool_calls?, name?} oldest-first and new_summary_upto is
    the highest id covered (0 if there's nothing to compact). The cut is moved
    forward past any ``tool`` rows so the live window never opens on an orphan
    tool result."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT id, role, content, tool_calls, name FROM messages "
            "WHERE conversation_id = ? AND id > ? ORDER BY id ASC",
            (conv_id, after_id),
        ).fetchall()
    if len(rows) <= keep_recent:
        return [], 0
    cut = len(rows) - keep_recent if keep_recent > 0 else len(rows)
    while cut < len(rows) and rows[cut]["role"] == "tool":
        cut += 1
    to_compact = rows[:cut]
    if not to_compact:
        return [], 0
    new_upto = to_compact[-1]["id"]
    out = []
    for r in to_compact:
        d = {"id": r["id"], "role": r["role"], "content": r["content"], "name": r["name"]}
        if r["tool_calls"]:
            try:
                d["tool_calls"] = json.loads(r["tool_calls"])
            except (TypeError, ValueError):
                d["tool_calls"] = []
        out.append(d)
    return out, new_upto


def set_summary(conv_id, summary, summary_upto):
    """Store the (incremental) compaction summary and the highest message id it
    covers."""
    with closing(_connect()) as conn, conn:
        conn.execute(
            "UPDATE conversations SET summary = ?, summary_upto = ?, updated_at = ? "
            "WHERE id = ?",
            (summary, summary_upto, _now(), conv_id),
        )


# ── Turn events (trace) ──────────────────────────────────────────────────────
def record_turn_event(conv_id, turn_id, kind, payload, duration_ms=None):
    """Append a trace event for a turn. ``seq`` is assigned per (conversation,
    turn) inside the transaction, so callers don't need to track it. Returns the
    assigned seq."""
    with closing(_connect()) as conn, conn:
        row = conn.execute(
            "SELECT COALESCE(MAX(seq), 0) + 1 AS n FROM turn_events "
            "WHERE conversation_id = ? AND turn_id = ?",
            (conv_id, turn_id),
        ).fetchone()
        seq = row["n"] if row else 1
        conn.execute(
            "INSERT INTO turn_events (conversation_id, turn_id, seq, kind, payload_json, "
            "duration_ms, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
            (conv_id, turn_id, seq, kind, json.dumps(payload, ensure_ascii=False),
             duration_ms, _now()),
        )
    return seq


def get_turn_events(conv_id, limit=1000):
    """Return the trace of a conversation oldest-first as
    {turn_id, seq, kind, payload, duration_ms, created_at} dicts."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT turn_id, seq, kind, payload_json, duration_ms, created_at "
            "FROM turn_events WHERE conversation_id = ? ORDER BY id ASC LIMIT ?",
            (conv_id, limit),
        ).fetchall()
    out = []
    for r in rows:
        try:
            payload = json.loads(r["payload_json"])
        except (TypeError, ValueError):
            payload = {}
        out.append({"turn_id": r["turn_id"], "seq": r["seq"], "kind": r["kind"],
                    "payload": payload, "duration_ms": r["duration_ms"],
                    "created_at": r["created_at"]})
    return out


# ── Pending actions (HITL) ───────────────────────────────────────────────────
def create_pending_action(conv_id, client_id, tool, arguments, summary, ttl_s,
                          tool_call_id=None, turn_id=None, lang=None, model=None):
    """Store a write action awaiting human confirmation. Returns
    (token, expires_at). Only the token travels to the browser."""
    token = str(uuid.uuid4())
    now = datetime.now(timezone.utc)
    expires_at = (now + timedelta(seconds=max(int(ttl_s), 1))).isoformat()
    with closing(_connect()) as conn, conn:
        conn.execute(
            "INSERT INTO pending_actions (token, conversation_id, client_id, tool, "
            "arguments_json, summary, created_at, expires_at, used_at, decision, "
            "tool_call_id, turn_id, lang, model) "
            "VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, ?, ?)",
            (token, conv_id, client_id, tool, json.dumps(arguments, ensure_ascii=False),
             summary, now.isoformat(), expires_at, tool_call_id, turn_id, lang, model),
        )
    return token, expires_at


def get_pending_action(token):
    """Return the pending action row as a dict (``arguments`` parsed), or None."""
    if not token:
        return None
    with closing(_connect()) as conn:
        row = conn.execute(
            "SELECT * FROM pending_actions WHERE token = ?", (token,)
        ).fetchone()
    if not row:
        return None
    d = dict(row)
    try:
        d["arguments"] = json.loads(d.pop("arguments_json") or "{}")
    except (TypeError, ValueError):
        d["arguments"] = {}
    return d


def is_pending_action_expired(action, now=None):
    """True when the row's expires_at is in the past."""
    try:
        exp = datetime.fromisoformat(action["expires_at"])
    except (KeyError, TypeError, ValueError):
        return True
    now = now or datetime.now(timezone.utc)
    return exp <= now


def claim_pending_action(token, decision):
    """Atomically mark a pending action as used with the given decision
    ('confirmed' | 'cancelled'). Returns False if it was already used, so a
    double submit cannot execute the write twice."""
    with closing(_connect()) as conn, conn:
        cur = conn.execute(
            "UPDATE pending_actions SET used_at = ?, decision = ? "
            "WHERE token = ? AND used_at IS NULL",
            (_now(), decision, token),
        )
    return cur.rowcount > 0


def purge_expired_pending_actions(older_than_s=86400):
    """Housekeeping: drop rows expired more than ``older_than_s`` ago."""
    cutoff = (datetime.now(timezone.utc) - timedelta(seconds=older_than_s)).isoformat()
    with closing(_connect()) as conn, conn:
        cur = conn.execute("DELETE FROM pending_actions WHERE expires_at < ?", (cutoff,))
    return cur.rowcount


# ── Audit log ────────────────────────────────────────────────────────────────
def add_audit_entry(client_id, conv_id, tool, arguments, summary, decision,
                    result_status, error=None):
    """Record a confirmed/cancelled write. Returns the new audit id."""
    with closing(_connect()) as conn, conn:
        cur = conn.execute(
            "INSERT INTO audit_log (ts, client_id, conversation_id, tool, arguments_json, "
            "summary, decision, result_status, error) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
            (_now(), client_id, conv_id, tool, json.dumps(arguments, ensure_ascii=False),
             summary, decision, result_status, error),
        )
    return cur.lastrowid


def list_audit(client_id, limit=50):
    """Return this client's audit entries, newest first, as
    {id, ts, conversation_id, tool, arguments, summary, decision, result_status,
    error?} dicts."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT * FROM audit_log WHERE client_id = ? ORDER BY id DESC LIMIT ?",
            (client_id, max(1, min(int(limit), 500))),
        ).fetchall()
    out = []
    for r in rows:
        try:
            args = json.loads(r["arguments_json"] or "{}")
        except (TypeError, ValueError):
            args = {}
        entry = {"id": r["id"], "ts": r["ts"], "conversation_id": r["conversation_id"],
                 "tool": r["tool"], "arguments": args, "summary": r["summary"],
                 "decision": r["decision"], "result_status": r["result_status"]}
        if r["error"]:
            entry["error"] = r["error"]
        out.append(entry)
    return out
