"""
chat_store.py — SQLite-backed persistence for chat conversations.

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
messages(id, conversation_id, role, content, created_at)

Concurrency
-----------
The Flask dev server is threaded, so we open a fresh connection per call with
``check_same_thread=False``, enable WAL journaling, and set a busy timeout to avoid
"database is locked" under light concurrent access. This is more than enough for a
single-instance demo; swap for Postgres if you ever need real multi-process scale.
"""

import os
import uuid
import sqlite3
import logging
from contextlib import closing
from datetime import datetime, timezone

logger = logging.getLogger(__name__)

# Resolve the DB path once. Default lives under flask-agent/data/ so it sits next to
# the app and is easy to .gitignore. Override with CHAT_DB_PATH.
_DEFAULT_DB_PATH = os.path.join(os.path.dirname(__file__), "data", "chat.db")
DB_PATH = os.getenv("CHAT_DB_PATH", _DEFAULT_DB_PATH)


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

            CREATE INDEX IF NOT EXISTS idx_conv_client
                ON conversations(client_id, updated_at DESC);
            CREATE INDEX IF NOT EXISTS idx_msg_conv
                ON messages(conversation_id, id);
            """
        )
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
                   (SELECT COUNT(*) FROM messages m WHERE m.conversation_id = c.id)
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
    """Delete a conversation and (via ON DELETE CASCADE) its messages."""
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
def append_message(conv_id, role, content):
    """Append a message and bump the conversation's updated_at. Returns the new
    message id."""
    ts = _now()
    with closing(_connect()) as conn, conn:
        cur = conn.execute(
            "INSERT INTO messages (conversation_id, role, content, created_at) "
            "VALUES (?, ?, ?, ?)",
            (conv_id, role, content, ts),
        )
        conn.execute(
            "UPDATE conversations SET updated_at = ? WHERE id = ?", (ts, conv_id)
        )
    return cur.lastrowid


def get_messages(conv_id):
    """Return ALL messages for a conversation (for re-populating the UI), oldest
    first, as {id, role, content, created_at} dicts."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT id, role, content, created_at FROM messages "
            "WHERE conversation_id = ? ORDER BY id ASC",
            (conv_id,),
        ).fetchall()
    return [dict(r) for r in rows]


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


def get_recent_messages(conv_id, limit, after_id=0):
    """Return the LAST ``limit`` messages with id > ``after_id`` as {role, content}
    dicts in chronological order. This is what gets sent to the LLM (the cost-
    bounded window); pass ``after_id`` = the conversation's summary_upto so already
    summarized messages are not resent."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT role, content FROM messages "
            "WHERE conversation_id = ? AND id > ? "
            "ORDER BY id DESC LIMIT ?",
            (conv_id, after_id, limit),
        ).fetchall()
    return [{"role": r["role"], "content": r["content"]} for r in reversed(rows)]


# ── Compaction support ───────────────────────────────────────────────────────
def get_messages_for_compaction(conv_id, keep_recent, after_id=0):
    """Return the messages that should be folded into the summary: those with
    id > ``after_id``, EXCLUDING the most recent ``keep_recent`` (which stay in the
    live window). Returns (rows, new_summary_upto) where rows is a list of
    {id, role, content} oldest-first and new_summary_upto is the highest id covered
    (0 if there's nothing to compact)."""
    with closing(_connect()) as conn:
        rows = conn.execute(
            "SELECT id, role, content FROM messages "
            "WHERE conversation_id = ? AND id > ? ORDER BY id ASC",
            (conv_id, after_id),
        ).fetchall()
    if len(rows) <= keep_recent:
        return [], 0
    to_compact = rows[:-keep_recent] if keep_recent > 0 else rows
    new_upto = to_compact[-1]["id"]
    return [dict(r) for r in to_compact], new_upto


def set_summary(conv_id, summary, summary_upto):
    """Store the (incremental) compaction summary and the highest message id it
    covers."""
    with closing(_connect()) as conn, conn:
        conn.execute(
            "UPDATE conversations SET summary = ?, summary_upto = ?, updated_at = ? "
            "WHERE id = ?",
            (summary, summary_upto, _now(), conv_id),
        )
