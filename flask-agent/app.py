"""
Crewline — Flask agent: web UI + LLM orchestrator (Agentic Staffing Copilot).

One agent loop (`_run_turn`, a generator of (kind, payload) events) serves both
`POST /chat/stream` (SSE) and `POST /chat` (JSON, consumes the same generator).
Tools are discovered from the Go tool server; mutating tools are gated by a
server-side pending action that the user confirms via `POST /chat/confirm`.

Heartbeat approach: the turn generator runs in a background thread that pushes
events into a queue; the request thread drains the queue and emits an empty
`heartbeat` frame whenever nothing arrived for HEARTBEAT_INTERVAL_S. When the
browser aborts the fetch, Flask closes the response iterator (GeneratorExit),
the wrapper sets an abort flag, and the turn stops at its next checkpoint (no
further LLM/tool calls) persisting the partial reply with an "[interrotto]" /
"[interrupted]" marker.
"""
import os
import re
import json
import time
import queue
import logging
import mimetypes
import threading
import traceback
from collections import deque
from datetime import timedelta, date, datetime, timezone

import requests
from flask import Flask, request, jsonify, send_from_directory, g, Response
from flask_cors import CORS
from openai import OpenAI
from dotenv import load_dotenv
from mcp_client import MCPClient, MCPError
import chat_store
import guardrails
import uuid

# Load environment variables before anything reads them (logging included).
load_dotenv()

# Windows can map .js to text/plain through a registry override, and browsers
# refuse to run ES modules served that way. Pin the JavaScript types.
mimetypes.add_type("text/javascript", ".js")
mimetypes.add_type("text/javascript", ".mjs")
mimetypes.add_type("font/woff2", ".woff2")


# ── Logging (LOG_FORMAT=text|json, LOG_LEVEL, request_id on every line) ───────
_log_ctx = threading.local()  # request_id for the current request/turn thread


class _RequestIdFilter(logging.Filter):
    def filter(self, record):
        if not hasattr(record, "request_id"):
            record.request_id = getattr(_log_ctx, "request_id", "-")
        return True


class _JsonFormatter(logging.Formatter):
    def format(self, record):
        obj = {
            "ts": datetime.now(timezone.utc).isoformat(),
            "level": record.levelname,
            "logger": record.name,
            "request_id": getattr(record, "request_id", "-"),
            "msg": record.getMessage(),
        }
        event = getattr(record, "event", None)
        if event:
            obj["event"] = event
            obj.update(getattr(record, "data", None) or {})
        if record.exc_info:
            obj["exc"] = self.formatException(record.exc_info)
        return json.dumps(obj, ensure_ascii=False, default=str)


def _configure_logging():
    level = os.getenv("LOG_LEVEL", "INFO").strip().upper() or "INFO"
    fmt = os.getenv("LOG_FORMAT", "text").strip().lower()
    handler = logging.StreamHandler()
    handler.addFilter(_RequestIdFilter())
    if fmt == "json":
        handler.setFormatter(_JsonFormatter())
    else:
        handler.setFormatter(logging.Formatter(
            "%(asctime)s - %(levelname)s - [%(request_id)s] %(name)s - %(message)s"))
    root = logging.getLogger()
    root.handlers[:] = [handler]
    root.setLevel(getattr(logging, level, logging.INFO))


_configure_logging()
logger = logging.getLogger(__name__)


def _fmt_field(v):
    if isinstance(v, (dict, list)):
        s = json.dumps(v, ensure_ascii=False, default=str)
        return s if len(s) <= 300 else s[:300] + "…"
    return v


# Tool-argument keys whose VALUE is personal data: logged as "<set>" so a log
# line still shows which fields were sent without copying names, e-mail
# addresses or phone numbers into the log (the Go tool server redacts the same
# way — see redactParams in tool_server.go).
_PII_ARG_KEYS = {"first_name", "last_name", "full_name", "email", "phone", "consultants",
                 "instructor", "notes", "description", "current_engagement"}


def redact_args(args):
    """Copy of a tool-argument mapping with personal-data values masked."""
    if not isinstance(args, dict):
        return args
    return {k: ("<set>" if k in _PII_ARG_KEYS and v not in (None, "", [], {}) else v)
            for k, v in args.items()}


def log_event(kind, level=logging.INFO, **fields):
    """Structured log line: `kind k=v k=v` in text mode, a JSON object in json
    mode (fields merged at top level, `event`=kind)."""
    text = kind + "".join(f" {k}={_fmt_field(v)}" for k, v in fields.items())
    logger.log(level, text, extra={"event": kind, "data": fields})


app = Flask(__name__, static_folder="static")
# Flask's signed session cookie is no longer used for chat state (history lives
# in SQLite, identity in the crewline_client_id cookie), but a secret key is still
# required by Flask; fall back to a per-process random key when unset.
app.secret_key = os.getenv("FLASK_SECRET_KEY") or os.urandom(32)

# Serve static assets without long-lived caching so UI changes reach the
# browser on a normal reload instead of being served stale.
app.config["SEND_FILE_MAX_AGE_DEFAULT"] = 0
app.config["SESSION_COOKIE_SAMESITE"] = "Lax"
app.config["SESSION_COOKIE_HTTPONLY"] = True
app.config["SESSION_COOKIE_SECURE"] = False
app.config["SESSION_COOKIE_NAME"] = "crewline_session"
app.config["PERMANENT_SESSION_LIFETIME"] = timedelta(hours=1)


def _flag(name, default):
    return os.getenv(name, default).strip().lower() in ("1", "true", "yes", "on")


def _int_env(name, default):
    try:
        return int(os.getenv(name, str(default)).strip() or default)
    except ValueError:
        logger.warning(f"⚠️  {name} is not an integer; using {default}")
        return default


def _float_env(name, default):
    raw = os.getenv(name)
    if raw is None or not raw.strip():
        return default
    try:
        return float(raw)
    except ValueError:
        logger.warning(f"⚠️  {name} is not a number; using {default}")
        return default


# ── Budgets & configuration (see .env.example) ──────────────────────────────
MAX_TOOL_CALL_ITERATIONS = _int_env("MAX_TOOL_CALL_ITERATIONS", 10)  # LLM rounds per turn
MAX_TOOL_CALLS_PER_TURN = _int_env("MAX_TOOL_CALLS_PER_TURN", 8)     # executed tool calls per turn
TURN_TIME_BUDGET_S = _int_env("TURN_TIME_BUDGET_S", 120)             # wall-clock per turn
OPENAI_REQUEST_TIMEOUT = _int_env("OPENAI_REQUEST_TIMEOUT", 30)      # per LLM call
LLM_MAX_TOKENS = _int_env("LLM_MAX_TOKENS", 0) or None               # unset = provider default
LLM_TEMPERATURE = _float_env("LLM_TEMPERATURE", 0.2)
TOOL_RESULT_MAX_CHARS = _int_env("TOOL_RESULT_MAX_CHARS", 12000)
TOOLS_CACHE_TTL = _int_env("TOOLS_CACHE_TTL", 60)
MCP_SHARED_TOKEN = os.getenv("MCP_SHARED_TOKEN", "")
RATE_LIMIT_PER_MIN = _int_env("RATE_LIMIT_PER_MIN", 30)              # per client_id, 0 = off
DISABLE_WRITE_TOOLS = _flag("DISABLE_WRITE_TOOLS", "false")          # read-only demo
PENDING_ACTION_TTL_S = _int_env("PENDING_ACTION_TTL_S", 600)
STRICT_TOOL_SCHEMAS = _flag("STRICT_TOOL_SCHEMAS", "false")
HEARTBEAT_INTERVAL_S = _int_env("HEARTBEAT_INTERVAL_S", 15)
RETRY_BACKOFF_S = 1.5
# Size of the recent-history window actually SENT to the LLM each turn. The full
# history is persisted in SQLite (chat_store); this only bounds the per-message
# token cost, so a long conversation never inflates the cost of the next reply.
MAX_HISTORY_MESSAGES = _int_env("MAX_HISTORY_MESSAGES", 20)
# When the number of not-yet-summarized messages exceeds this, a compaction pass
# folds the older ones into a running summary (keeping the last MAX_HISTORY_MESSAGES
# verbatim). Set to 0 to disable automatic compaction.
COMPACT_THRESHOLD = _int_env("COMPACT_THRESHOLD", 30)

# Durable per-browser identity. The app has no login, so conversations are scoped
# to this cookie. NOTE: with no auth, anyone who sets this cookie value can read
# those chats — fine for a localhost demo, add real auth before multi-user use.
CLIENT_ID_COOKIE = "crewline_client_id"
CLIENT_ID_MAX_AGE = 60 * 60 * 24 * 365  # 1 year

# ── Language / localization ──────────────────────────────────────────────────
SUPPORTED_LANGS = ("it", "en")
DEFAULT_LANG = os.getenv("APP_DEFAULT_LANG", "en").strip().lower()
if DEFAULT_LANG not in SUPPORTED_LANGS:
    DEFAULT_LANG = "en"

# User-facing strings returned by the API, per language. Prompt-engineering text
# fed to the model (tool budget notes, ordinal hints) stays English on purpose.
MESSAGES = {
    "it": {
        "message_required": "Il messaggio è obbligatorio",
        "connection_error": (
            "❌ **Errore di connessione al provider LLM**\n\n"
            "Possibili cause:\n"
            "1. **Nessuna connessione a internet** - Controlla la rete\n"
            "2. **Chiave API mancante o non valida** - Controlla la configurazione nel file .env\n"
            "3. **Firewall/Proxy che blocca il provider** - Controlla le impostazioni di rete\n\n"
            "💡 **Suggerimento**: verifica credenziali e connessione, poi riprova. "
            "(codice richiesta: {request_id})"
        ),
        "auth_error": (
            "❌ **Errore di autenticazione**\n\n"
            "Il provider LLM ha rifiutato la chiave API. Controlla `{key_var}` nel file "
            "`.env` (e `{url_var}` se usi un endpoint personalizzato), poi riavvia l'app."
        ),
        "timeout_error": (
            "La richiesta ha impiegato troppo tempo. Il provider LLM potrebbe essere sovraccarico. "
            "Riprova tra qualche secondo o semplifica la domanda."
        ),
        "content_filter": (
            "Spiacente, la richiesta è stata bloccata dalla policy sui contenuti del provider. "
            "Prova a riformularla. Puoi anche usare comandi più specifici come 'trova consulenti "
            "con skill AWS' invece di 'mostra tutti i consulenti'."
        ),
        "max_iterations": (
            "Non sono riuscito a completare la richiesta entro il numero di passaggi consentito. "
            "Puoi riformularla o restringerla?"
        ),
        "time_budget": (
            "Ho superato il tempo massimo previsto per questo turno e mi fermo qui. "
            "Puoi restringere la richiesta o riprovare?"
        ),
        "model_overloaded": (
            "Il modello selezionato è momentaneamente sovraccarico o non disponibile. "
            "Prova di nuovo tra poco oppure scegli un altro modello (cerca un pallino verde 🟢 nel selettore)."
        ),
        "internal_error": (
            "Si è verificato un errore interno. Riprova tra poco; se il problema persiste, "
            "segnala il codice richiesta {request_id}."
        ),
        "rate_limited": "Troppe richieste in poco tempo. Riprova tra {seconds} secondi.",
        "interrupted_marker": " [interrotto]",
        "summary_heading": "Riassunto della conversazione precedente",
        "compact_done": "🗜️ Conversazione compattata: {count} messaggi più vecchi riassunti. La memoria è preservata ma i token inviati restano contenuti.",
        "compact_nothing": "Non c'è ancora abbastanza cronologia da compattare.",
        "compact_error": "Non è stato possibile compattare la conversazione in questo momento.",
        "conv_default_title": "Nuova conversazione",
        "conv_not_found": "Conversazione non trovata",
        "confirm_prompt": "⚠️ Sto per **{summary}**. Confermi l'operazione?",
        "action_cancelled": "Operazione annullata. Non è stata apportata alcuna modifica.",
        "confirm_invalid": "Operazione non valida o non più disponibile.",
        "confirm_expired": "La richiesta di conferma è scaduta: ripeti l'operazione dalla chat.",
        "confirm_used": "Questa operazione è già stata confermata o annullata.",
        "confirm_forbidden": "Non sei autorizzato a decidere su questa operazione.",
        "action_done": "✅ Operazione completata.",
        "action_failed": "❌ L'operazione non è riuscita: {error}",
        "tool_result_truncated": "risultato troncato: {count} elementi totali",
        "reply_language": ("LINGUA DELLA RISPOSTA: la stessa dell'ultimo messaggio dell'utente, anche per "
                           "titoli ed etichette. If the user writes in English, reply entirely in English."),
    },
    "en": {
        "message_required": "Message is required",
        "connection_error": (
            "❌ **Connection error to the LLM provider**\n\n"
            "Possible causes:\n"
            "1. **No internet connection** - Check your network\n"
            "2. **Invalid or missing API key** - Check your .env configuration\n"
            "3. **Firewall/Proxy blocking the provider** - Check your network settings\n\n"
            "💡 **Tip**: Verify your credentials and connection, then try again. "
            "(request id: {request_id})"
        ),
        "auth_error": (
            "❌ **Authentication error**\n\n"
            "The LLM provider rejected the API key. Check `{key_var}` in your "
            "`.env` (and `{url_var}` if you use a custom endpoint), then "
            "restart the app."
        ),
        "timeout_error": (
            "The request took too long. The LLM provider may be overloaded. "
            "Try again in a few seconds or simplify your question."
        ),
        "content_filter": (
            "Sorry, the request was blocked by the provider's content policy. Try rephrasing it. "
            "You can also use more specific commands like 'find consultants with AWS skills' instead "
            "of 'show all consultants'."
        ),
        "max_iterations": (
            "I wasn't able to complete that request within the allowed number "
            "of steps. Could you rephrase or narrow it down?"
        ),
        "time_budget": (
            "I ran out of the time budget for this turn and stopped here. "
            "Could you narrow the request or try again?"
        ),
        "model_overloaded": (
            "The selected model is momentarily overloaded or unavailable. "
            "Try again shortly or pick another model (look for a green dot 🟢 in the picker)."
        ),
        "internal_error": (
            "An internal error occurred. Please retry shortly; if it persists, "
            "report request id {request_id}."
        ),
        "rate_limited": "Too many requests. Try again in {seconds} seconds.",
        "interrupted_marker": " [interrupted]",
        "summary_heading": "Summary of the earlier conversation",
        "compact_done": "🗜️ Conversation compacted: {count} older messages summarized. Memory is preserved while the tokens sent stay small.",
        "compact_nothing": "There isn't enough history to compact yet.",
        "compact_error": "Couldn't compact the conversation right now.",
        "conv_default_title": "New conversation",
        "conv_not_found": "Conversation not found",
        "confirm_prompt": "⚠️ I'm about to **{summary}**. Do you confirm this action?",
        "action_cancelled": "Action cancelled. No changes were made.",
        "confirm_invalid": "Invalid or no longer available action.",
        "confirm_expired": "The confirmation request expired: repeat the action from the chat.",
        "confirm_used": "This action has already been confirmed or cancelled.",
        "confirm_forbidden": "You are not allowed to decide on this action.",
        "action_done": "✅ Action completed.",
        "action_failed": "❌ The action failed: {error}",
        "tool_result_truncated": "result truncated: {count} items in total",
        "reply_language": ("REPLY LANGUAGE: the same as the user's latest message, titles and labels "
                           "included. Se l'utente scrive in italiano, rispondi interamente in italiano."),
    },
}

# Notes fed to the model (not shown to the user): kept in English.
TOOL_BUDGET_NOTE = (
    "Tool-call budget for this turn is exhausted (max {n} tool calls). Do not request "
    "more tools: answer with the data already collected, or ask the user to narrow the request."
)
TIME_BUDGET_NOTE = (
    "Time budget for this turn is exhausted. Do not request more tools: answer with the "
    "data already collected."
)
WRITE_DISABLED_NOTE = (
    "Write actions are disabled on this deployment (read-only mode). Tell the user the "
    "action cannot be performed here; do not retry it."
)
TOOL_SKIPPED_NOTE = (
    "Not executed: a previous action in this batch is awaiting human confirmation. "
    "Request it again after the user decides."
)

# Minimal inline prompt used only if no SYSTEM_PROMPT.<lang>.md file is found.
SYSTEM_PROMPT_FALLBACK = {
    "it": ("Sei un assistente AI per lo staffing di una società di consulenza. "
           "Rispondi in modo conciso e utile, nella lingua dell'utente."),
    "en": ("You are an AI staffing assistant for a consulting firm. "
           "Answer concisely and helpfully, in the user's language."),
}


def resolve_lang(requested):
    """Return a supported language code, falling back to DEFAULT_LANG."""
    requested = (requested or "").strip().lower()
    return requested if requested in SUPPORTED_LANGS else DEFAULT_LANG


_prompt_cache = {}  # path -> (mtime, text)
_prompt_lock = threading.Lock()


def load_system_prompt(lang):
    """Load SYSTEM_PROMPT.<lang>.md (cached by mtime), falling back to English
    then a minimal inline prompt, so a missing/renamed file never breaks /chat."""
    here = os.path.dirname(os.path.abspath(__file__))
    for fname in (f"SYSTEM_PROMPT.{lang}.md", "SYSTEM_PROMPT.en.md"):
        path = os.path.join(here, fname)
        try:
            mtime = os.path.getmtime(path)
        except OSError:
            continue
        with _prompt_lock:
            cached = _prompt_cache.get(path)
        if cached and cached[0] == mtime:
            return cached[1]
        try:
            with open(path, "r", encoding="utf-8") as f:
                text = f.read()
        except Exception as e:
            logger.error(f"⚠️  ERROR loading system prompt {path}: {e}")
            break
        with _prompt_lock:
            _prompt_cache[path] = (mtime, text)
        logger.debug(f"📄 Loaded system prompt from {path}")
        return text
    logger.warning("⚠️  WARNING: no SYSTEM_PROMPT.<lang>.md found, using inline fallback")
    return SYSTEM_PROMPT_FALLBACK.get(lang, SYSTEM_PROMPT_FALLBACK[DEFAULT_LANG])


def _summarize_action(tool_name, args, lang):
    """Human-readable one-line summary of a mutating action, for the HITL prompt."""
    it = lang == "it"
    if tool_name == "create_staffing_request":
        role = args.get("role", "?")
        return (
            f"aprire una richiesta di staffing per il profilo '{role}'" if it
            else f"open a staffing request for role '{role}'"
        )
    if tool_name == "enroll_consultants_in_course":
        course = args.get("course_id", "?")
        people = args.get("consultants") or []
        n = len(people) if isinstance(people, list) else 0
        return (
            f"iscrivere {n} consulente/i al corso {course}" if it
            else f"enroll {n} consultant(s) in course {course}"
        )
    if tool_name == "update_consultant_availability":
        con = args.get("consultant_id", "?")
        avail = args.get("available")
        state = (
            ("disponibile" if avail else "non disponibile") if it
            else ("available" if avail else "unavailable")
        )
        return (
            f"aggiornare la disponibilità del consulente {con} a '{state}'" if it
            else f"update consultant {con} availability to '{state}'"
        )
    if tool_name == "create_engagement":
        name = args.get("engagement_name", "?")
        return f"creare l'ingaggio '{name}'" if it else f"create engagement '{name}'"
    if tool_name == "submit_staffing_proposal":
        sr = args.get("staffing_request_id", "?")
        full_name = args.get("full_name", "?")
        return (
            f"registrare la proposta di {full_name} per la richiesta di staffing {sr}" if it
            else f"submit {full_name}'s proposal for staffing request {sr}"
        )
    return f"eseguire l'azione {tool_name}" if it else f"run action {tool_name}"


# CORS must specify origins explicitly when using credentials (can't use wildcard *)
CORS(
    app,
    supports_credentials=True,
    origins=["http://localhost:5000", "http://127.0.0.1:5000"],
    allow_headers=["Content-Type"],
    expose_headers=["Set-Cookie", "X-Request-Id"],
)


# ── Durable client identity + request id ─────────────────────────────────────
@app.before_request
def _ensure_client_id():
    cid = request.cookies.get(CLIENT_ID_COOKIE)
    if not cid:
        cid = str(uuid.uuid4())
        g.set_client_cookie = cid  # signal after_request to persist it
    g.client_id = cid
    g.request_id = uuid.uuid4().hex[:12]
    _log_ctx.request_id = g.request_id


@app.after_request
def _persist_client_id(response):
    cid = getattr(g, "set_client_cookie", None)
    if cid:
        response.set_cookie(
            CLIENT_ID_COOKIE, cid, max_age=CLIENT_ID_MAX_AGE, httponly=True,
            samesite="Lax", secure=False,  # localhost is HTTP; set True behind HTTPS
        )
    rid = getattr(g, "request_id", None)
    if rid:
        response.headers["X-Request-Id"] = rid
    return response


def _owned_conversation(conv_id):
    """Return the conversation dict iff it exists AND belongs to the current
    client_id; otherwise None. Prevents one browser from reading another's chats
    by guessing ids."""
    if not conv_id:
        return None
    conv = chat_store.get_conversation(conv_id)
    if conv and conv.get("client_id") == g.client_id:
        return conv
    return None


# ── Rate limiting (per client_id, in-memory sliding window) ──────────────────
_rate_lock = threading.Lock()
_rate_hits = {}  # client_id -> deque[timestamps]


def _rate_limit_retry_after(client_id):
    """Return seconds to wait when the client exceeded RATE_LIMIT_PER_MIN,
    else None (and record the hit)."""
    if RATE_LIMIT_PER_MIN <= 0:
        return None
    now = time.time()
    with _rate_lock:
        dq = _rate_hits.setdefault(client_id, deque())
        while dq and now - dq[0] > 60:
            dq.popleft()
        if len(dq) >= RATE_LIMIT_PER_MIN:
            return max(1, int(60 - (now - dq[0])) + 1)
        dq.append(now)
        if len(_rate_hits) > 10000:  # bound memory on a long-running demo
            for k in [k for k, v in _rate_hits.items() if not v][:5000]:
                _rate_hits.pop(k, None)
    return None


def _rate_limited_response(lang):
    retry = _rate_limit_retry_after(g.client_id)
    if retry is None:
        return None
    log_event("rate_limited", level=logging.WARNING, client=g.client_id[:8], retry_after=retry)
    body = {"error": MESSAGES[lang]["rate_limited"].format(seconds=retry),
            "code": "rate_limited", "retry_after": retry}
    return jsonify(body), 429, {"Retry-After": str(retry)}


# ── LLM provider configuration ───────────────────────────────────────────────
# Both providers are reached through the same OpenAI-compatible SDK:
#   LLM_PROVIDER=openai      -> OpenAI, Azure OpenAI, or any compatible endpoint
#   LLM_PROVIDER=openrouter  -> OpenRouter gateway (one key, many models)
# The legacy OPENAI_* variables keep working as fallbacks.
LLM_PROVIDER = os.getenv("LLM_PROVIDER", "openai").strip().lower()

if LLM_PROVIDER == "openrouter":
    _base_url = os.getenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1")
    _api_key = os.getenv("OPENROUTER_API_KEY") or os.getenv("OPENAI_API_KEY") or "MISSING_API_KEY"
    # Optional attribution headers OpenRouter uses for app rankings/analytics.
    _default_headers = {
        "HTTP-Referer": os.getenv("OPENROUTER_SITE_URL", "http://localhost:5000"),
        "X-Title": os.getenv("OPENROUTER_APP_NAME", "Crewline"),
    }
    # A small free model that supports tool calling: a new key works without credit.
    _free_model = "nvidia/nemotron-3.5-lightning:free"
    _default_model = os.getenv("LLM_MODEL") or os.getenv("OPENAI_MODEL") or _free_model
    _fallback_models = [
        _free_model,
        "openai/gpt-4o-mini",
        "openai/gpt-4o",
        "anthropic/claude-3.5-sonnet",
        "google/gemini-2.0-flash-001",
        "meta-llama/llama-3.3-70b-instruct",
    ]
else:
    LLM_PROVIDER = "openai"
    _base_url = os.getenv("OPENAI_BASE_URL") or None
    _api_key = os.getenv("OPENAI_API_KEY") or "MISSING_API_KEY"
    _default_headers = None
    _default_model = os.getenv("LLM_MODEL") or os.getenv("OPENAI_MODEL") or "gpt-4o-mini"
    _fallback_models = ["gpt-4o-mini", "gpt-4o", "gpt-4-turbo"]

# Initialize the OpenAI-compatible client. Fall back to a placeholder key so the
# app can still boot and serve the UI/health endpoints when no key is configured;
# chat requests then surface a clear error instead of crashing at import time.
client = OpenAI(base_url=_base_url, api_key=_api_key, default_headers=_default_headers)

_models_env = os.getenv("LLM_MODELS", "")
AVAILABLE_MODELS = [m.strip() for m in _models_env.split(",") if m.strip()] or list(_fallback_models)
if _default_model not in AVAILABLE_MODELS:
    AVAILABLE_MODELS.insert(0, _default_model)
DEFAULT_MODEL = _default_model

LIVE_MODELS = (
    LLM_PROVIDER == "openrouter"
    and not _models_env
    and _flag("OPENROUTER_LIVE_MODELS", "true")
)
_CATALOG_URL = (os.getenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1").rstrip("/") + "/models")
_CATALOG_TTL = _int_env("MODEL_CATALOG_TTL", 3600)
_catalog_cache = {"ts": 0.0, "models": []}

logger.info(f"🧠 LLM provider: {LLM_PROVIDER} | default model: {DEFAULT_MODEL} | live catalog: {LIVE_MODELS}")
if not LIVE_MODELS:
    logger.info(f"🧠 Selectable models: {', '.join(AVAILABLE_MODELS)}")


def fetch_live_models():
    """Return the OpenRouter catalog as a list of {id, name, context_length,
    prompt_price, completion_price}, cached for _CATALOG_TTL seconds."""
    now = time.time()
    if _catalog_cache["models"] and (now - _catalog_cache["ts"] < _CATALOG_TTL):
        return _catalog_cache["models"]
    try:
        resp = requests.get(_CATALOG_URL, timeout=10, headers={"Accept": "application/json"})
        resp.raise_for_status()
        data = resp.json().get("data", [])
        models = []
        for m in data:
            mid = m.get("id")
            if not mid:
                continue
            pricing = m.get("pricing") or {}
            models.append({
                "id": mid,
                "name": m.get("name") or mid,
                "context_length": m.get("context_length"),
                "prompt_price": pricing.get("prompt"),
                "completion_price": pricing.get("completion"),
            })
        models.sort(key=lambda x: x["id"])
        if models:
            _catalog_cache["models"] = models
            _catalog_cache["ts"] = now
            logger.info(f"🧠 Fetched {len(models)} models from OpenRouter catalog")
    except Exception as e:
        logger.warning(f"⚠️  Could not fetch OpenRouter catalog: {e}")
    return _catalog_cache["models"]


def resolve_model(requested):
    """Return a valid model id: the requested one if allowed, else the default."""
    requested = (requested or "").strip()
    if not requested:
        return DEFAULT_MODEL
    if requested in AVAILABLE_MODELS:
        return requested
    if LIVE_MODELS:
        catalog_ids = {m["id"] for m in fetch_live_models()}
        if not catalog_ids or requested in catalog_ids:
            return requested
    return DEFAULT_MODEL


def _estimate_cost(model, prompt_tokens, completion_tokens):
    """USD cost from the OpenRouter catalog (per-token prices) when the provider
    is OpenRouter and the model is catalogued; otherwise None."""
    if LLM_PROVIDER != "openrouter":
        return None
    catalog = _catalog_cache["models"] or (fetch_live_models() if LIVE_MODELS else [])
    for m in catalog:
        if m.get("id") == model:
            try:
                pp = float(m.get("prompt_price") or 0)
                cp = float(m.get("completion_price") or 0)
            except (TypeError, ValueError):
                return None
            return round((prompt_tokens or 0) * pp + (completion_tokens or 0) * cp, 6)
    return None


# ── Model availability semaphore (OpenRouter live uptime + observed outcomes) ─
_OPENROUTER_BASE = os.getenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1").rstrip("/")
_MODEL_HEALTH_TTL = _int_env("MODEL_HEALTH_TTL", 120)
_health_cache = {}  # id -> {state, uptime, latency, reason, ts, observed}


def _classify_uptime(up):
    if up >= 99:
        return "ok"
    if up >= 90:
        return "degraded"
    return "down"


def _fetch_model_health(model_id):
    """Query OpenRouter's per-model endpoints API and derive a single health
    state. Never raises — failures return an 'unknown' state."""
    base = model_id.split(":", 1)[0]  # strip variant suffix (e.g. ":free")
    url = f"{_OPENROUTER_BASE}/models/{base}/endpoints"
    headers = {"Accept": "application/json"}
    if _api_key and _api_key != "MISSING_API_KEY":
        headers["Authorization"] = f"Bearer {_api_key}"
    try:
        resp = requests.get(url, timeout=8, headers=headers)
        resp.raise_for_status()
        payload = resp.json().get("data") or {}
        endpoints = payload.get("endpoints") or []
        if not endpoints:
            return {"state": "unknown", "uptime": None, "latency": None, "reason": "no endpoint data"}
        healthy = [e for e in endpoints if (e.get("status") or 0) >= 0]
        if not healthy:
            return {"state": "down", "uptime": None, "latency": None, "reason": "all providers degraded"}

        def _up(e):
            v = e.get("uptime_last_5m")
            if v is None:
                v = e.get("uptime_last_30m")
            return v if isinstance(v, (int, float)) else 0.0

        best = max(healthy, key=_up)
        up = round(_up(best), 1)
        return {"state": _classify_uptime(up), "uptime": up,
                "latency": best.get("latency_last_30m"), "reason": f"uptime {up}%"}
    except Exception as e:
        logger.debug(f"model health fetch failed for {model_id}: {e}")
        return {"state": "unknown", "uptime": None, "latency": None, "reason": "fetch error"}


def _record_observed_health(model_id, state, reason):
    _health_cache[model_id] = {"state": state, "uptime": None, "latency": None,
                               "reason": reason, "ts": time.time(), "observed": True}


def get_model_health(ids):
    """Return {id: {state, uptime, latency, reason}} for the given ids."""
    from concurrent.futures import ThreadPoolExecutor
    now = time.time()
    out, to_fetch = {}, []
    for mid in ids:
        c = _health_cache.get(mid)
        if c and (now - c["ts"] < _MODEL_HEALTH_TTL):
            out[mid] = {k: c.get(k) for k in ("state", "uptime", "latency", "reason")}
        else:
            to_fetch.append(mid)
    if to_fetch:
        with ThreadPoolExecutor(max_workers=8) as ex:
            results = list(ex.map(_fetch_model_health, to_fetch))
        for mid, res in zip(to_fetch, results):
            res["ts"] = now
            res["observed"] = False
            _health_cache[mid] = res
            out[mid] = {k: res.get(k) for k in ("state", "uptime", "latency", "reason")}
    return out


# Initialize the persistent chat store (SQLite) and the tool-server client.
chat_store.init_db()


def _start_pending_action_housekeeping(interval_s=3600):
    """Drop long-expired pending actions in the background. Their arguments hold
    the data of a write the user never confirmed (proposed people's names, e-mail
    addresses), so they must not sit in the database forever."""
    def loop():
        while True:
            try:
                n = chat_store.purge_expired_pending_actions()
                if n:
                    logger.info(f"🧹 Purged {n} expired pending action(s)")
            except Exception as e:  # never kill the thread on a transient DB error
                logger.warning(f"⚠️  Pending-action purge failed: {e}")
            time.sleep(interval_s)

    threading.Thread(target=loop, name="pending-action-purge", daemon=True).start()


_start_pending_action_housekeeping()

MCP_SERVER_URL = os.getenv("MCP_SERVER_URL", "http://localhost:8083")
mcp_client = MCPClient(MCP_SERVER_URL, shared_token=MCP_SHARED_TOKEN,
                       tools_cache_ttl=TOOLS_CACHE_TTL)

logger.info("🔍 Checking MCP Server health...")
if mcp_client.health_check():
    logger.info(f"✅ MCP Server is healthy at {MCP_SERVER_URL}")
else:
    logger.warning(f"⚠️  MCP Server is not responding at {MCP_SERVER_URL} "
                   "(run: cd mcp-server && go run . serve)")
if not MCP_SHARED_TOKEN:
    logger.warning("⚠️  MCP_SHARED_TOKEN not set: /execute_tool calls are unauthenticated")
if DISABLE_WRITE_TOOLS:
    logger.info("🔒 DISABLE_WRITE_TOOLS=true: mutating tools are hidden from the model")


@app.route("/")
def index():
    return send_from_directory("static", "index.html")


@app.route("/health", methods=["GET"])
def health():
    mcp_healthy = mcp_client.health_check()
    return jsonify({
        "status": "healthy" if mcp_healthy else "degraded",
        "mcp_server": MCP_SERVER_URL,
        "mcp_healthy": mcp_healthy,
        "session_id": mcp_client.session_id,
    }), (200 if mcp_healthy else 503)


@app.route("/<path:filename>")
def serve_static(filename):
    return send_from_directory("static", filename)


# ── LLM call helpers (usage, retry, cost) ────────────────────────────────────
class _TurnAborted(Exception):
    """Raised inside the turn when the client went away (abort flag set)."""


_STREAM_USAGE_OK = True  # flipped to False once a provider rejects stream_options


def _usage_to_dict(u):
    if not u:
        return None
    get = (lambda k: u.get(k)) if isinstance(u, dict) else (lambda k: getattr(u, k, None))
    p, c, t = get("prompt_tokens"), get("completion_tokens"), get("total_tokens")
    if p is None and c is None:
        return None
    p = int(p or 0)
    c = int(c or 0)
    t = int(t) if t is not None else p + c
    return {"prompt_tokens": p, "completion_tokens": c, "total_tokens": t}


def _is_retryable(err):
    status = getattr(err, "status_code", None)
    if status in (429, 502, 503):
        return True
    s = str(err)
    return any(f"Error code: {c}" in s for c in (429, 502, 503))


def _rejects_stream_options(err):
    status = getattr(err, "status_code", None)
    return "stream_options" in str(err).lower() or status in (400, 422)


def _llm_kwargs(model, messages, tools=None, tool_choice="auto"):
    kw = {"model": model, "messages": messages}
    if LLM_TEMPERATURE is not None:
        kw["temperature"] = LLM_TEMPERATURE
    if LLM_MAX_TOKENS:
        kw["max_tokens"] = LLM_MAX_TOKENS
    if tools:
        kw["tools"] = tools
        kw["tool_choice"] = tool_choice
    return kw


def _llm_call(model, messages, purpose="phrase", tools=None):
    """One non-streaming completion with a single retry on 429/502/503.
    ``tools`` (with tool_choice "none") is passed when the history carries tool
    calls: several providers reject tool messages without tool definitions.
    Returns (text, usage_dict|None). Raises the provider error otherwise."""
    attempts = 0
    while True:
        t0 = time.time()
        try:
            resp = client.chat.completions.create(
                timeout=OPENAI_REQUEST_TIMEOUT,
                **_llm_kwargs(model, messages, tools, tool_choice="none"))
            usage = _usage_to_dict(getattr(resp, "usage", None))
            text = (resp.choices[0].message.content or "") if resp.choices else ""
            log_event("llm_call", purpose=purpose, model=model, stream=False,
                      duration_ms=int((time.time() - t0) * 1000), **(usage or {}))
            return text, usage
        except Exception as e:
            if attempts < 1 and _is_retryable(e):
                attempts += 1
                log_event("llm_retry", level=logging.WARNING, purpose=purpose, model=model,
                          reason=type(e).__name__, backoff_s=RETRY_BACKOFF_S)
                time.sleep(RETRY_BACKOFF_S)
                continue
            raise


def _llm_stream_call(ctx, kwargs, live=None):
    """Generator: streams one completion, yielding ('delta', {text}) as content
    arrives, and RETURNS {content: [..], tool_acc: {idx: {id,name,args}},
    usage, duration_ms}. Retries once (before anything was emitted) on
    429/502/503, and once without stream_options if the provider rejects it."""
    global _STREAM_USAGE_OK
    attempts = 0
    use_usage = _STREAM_USAGE_OK
    usage_rejected = False
    while True:
        out = {"content": [], "tool_acc": {}, "usage": None, "duration_ms": 0}
        emitted = False
        t0 = time.time()
        kw = dict(kwargs)
        kw["stream"] = True
        if use_usage:
            kw["stream_options"] = {"include_usage": True}
        try:
            stream = client.chat.completions.create(timeout=OPENAI_REQUEST_TIMEOUT, **kw)
            try:
                for chunk in stream:
                    if ctx["abort"].is_set():
                        raise _TurnAborted()
                    u = _usage_to_dict(getattr(chunk, "usage", None))
                    if u:
                        out["usage"] = u
                    if not getattr(chunk, "choices", None):
                        continue
                    delta = chunk.choices[0].delta
                    if delta is None:
                        continue
                    text = getattr(delta, "content", None)
                    if text:
                        emitted = True
                        out["content"].append(text)
                        if live is not None:
                            live.append(text)  # visible to the abort handler
                        yield ("delta", {"text": text})
                    for tc in (getattr(delta, "tool_calls", None) or []):
                        emitted = True
                        idx = getattr(tc, "index", None)
                        idx = idx if idx is not None else len(out["tool_acc"])
                        slot = out["tool_acc"].setdefault(idx, {"id": "", "name": "", "args": ""})
                        if getattr(tc, "id", None):
                            slot["id"] = tc.id
                        fn = getattr(tc, "function", None)
                        if fn is not None and getattr(fn, "name", None):
                            slot["name"] = fn.name
                        if fn is not None and getattr(fn, "arguments", None):
                            slot["args"] += fn.arguments
            finally:
                close = getattr(stream, "close", None)
                if callable(close):
                    try:
                        close()
                    except Exception:
                        pass
            out["duration_ms"] = int((time.time() - t0) * 1000)
            if usage_rejected:
                _STREAM_USAGE_OK = False
                logger.info("ℹ️  Provider rejects stream_options; usage will come from non-streaming calls only")
            return out
        except _TurnAborted:
            raise
        except Exception as e:
            if emitted:
                raise  # can't retry transparently once text reached the client
            if use_usage and _rejects_stream_options(e):
                use_usage = False
                usage_rejected = True
                log_event("llm_retry", level=logging.WARNING, reason="stream_options_rejected",
                          model=kwargs.get("model"))
                continue
            if attempts < 1 and _is_retryable(e):
                attempts += 1
                log_event("llm_retry", level=logging.WARNING, model=kwargs.get("model"),
                          reason=type(e).__name__, backoff_s=RETRY_BACKOFF_S)
                time.sleep(RETRY_BACKOFF_S)
                continue
            raise


# ── Tool result helpers ──────────────────────────────────────────────────────
_LIST_KEYS = ("results", "items", "data", "consultants", "engagements", "courses",
              "staffing_requests", "proposals", "recommendations", "matches", "gaps",
              "missing_skills", "skills")


def _count_items(result):
    """Number of items when the result is/contains a list, else None."""
    if isinstance(result, list):
        return len(result)
    if isinstance(result, dict):
        for k in _LIST_KEYS:
            v = result.get(k)
            if isinstance(v, list):
                return len(v)
        for v in result.values():
            if isinstance(v, list):
                return len(v)
    return None


def _clip(text, n=200):
    text = " ".join(str(text or "").split())
    return text if len(text) <= n else text[: n - 1] + "…"


def _tool_result_summary(result, count, error=None):
    """<= 200 chars describing a tool outcome for the trace/UI."""
    if error:
        return _clip(error)
    parts = []
    if count is not None:
        parts.append(f"{count} item" if count == 1 else f"{count} items")
    if isinstance(result, dict):
        msg = result.get("message") or result.get("status")
        if isinstance(msg, str) and msg:
            parts.append(msg)
    if not parts:
        parts.append(json.dumps(result, ensure_ascii=False, default=str))
    return _clip(" · ".join(parts))


def _serialize_tool_result(result, lang):
    """JSON text for the model, truncated to TOOL_RESULT_MAX_CHARS with a note
    (and the total item count) when it is too big."""
    text = json.dumps(result, ensure_ascii=False, default=str)
    if len(text) <= TOOL_RESULT_MAX_CHARS:
        return text, False
    count = _count_items(result)
    note = MESSAGES[lang]["tool_result_truncated"].format(
        count=count if count is not None else "?")
    return text[:TOOL_RESULT_MAX_CHARS] + f"\n… [{note}]", True


def _fence(tool_name, content, lang, nonce):
    """Fence tool output as untrusted data (guardrails); tolerate the older
    2-argument signature."""
    try:
        return guardrails.wrap_tool_output(tool_name, content, lang=lang, nonce=nonce)
    except TypeError:
        return guardrails.wrap_tool_output(tool_name, content)


def _new_nonce():
    """Per-turn fence id (guardrails.new_nonce, with a local fallback)."""
    try:
        return guardrails.new_nonce()
    except AttributeError:
        return uuid.uuid4().hex[:12]


def _guard_answer(answer, system_prompt, lang):
    """Output-side guardrail: replace an answer that reproduces a long verbatim
    chunk of the system prompt with the localized refusal. Returns
    (text, leaked)."""
    try:
        leaked = bool(answer) and guardrails.output_leaks_system_prompt(answer, system_prompt)
    except Exception as e:  # a guardrail bug must never break the turn
        logger.warning(f"⚠️  Leak check failed: {type(e).__name__}: {e}")
        leaked = False
    if leaked:
        log_event("guardrail", level=logging.WARNING, check="system_prompt_leak", lang=lang)
        return guardrails.refusal_message(lang), True
    return answer, False


# MCPError codes whose message comes from our own Go server and is meant to be
# read (validation hints, not-found ids). Client-side codes (unavailable,
# bad_response) carry exception text/URLs and are replaced by a generic text.
_SAFE_TOOL_ERROR_CODES = {"validation_error", "not_found", "upstream_error", "unknown_tool",
                          "unauthorized"}


def _tool_error_text(err):
    """Client/model-safe description of a tool failure (never raw exception text)."""
    if isinstance(err, MCPError):
        if err.code in _SAFE_TOOL_ERROR_CODES:
            return f"{err.code}: {_clip(err.message, 300)}"
        if err.code == "unavailable":
            return "unavailable: tool server unreachable"
        return f"{err.code}: tool execution failed"
    return "internal: tool execution failed"


def _parse_tool_args(raw):
    """Model-produced JSON arguments -> dict (never raises, never a non-dict)."""
    if not raw:
        return {}
    try:
        v = json.loads(raw)
    except (TypeError, ValueError):
        logger.warning("⚠️  Tool arguments were not valid JSON; using {}")
        return {}
    return v if isinstance(v, dict) else {}


# ── Persistence & compaction helpers ─────────────────────────────────────────
def _make_title(text, limit=60):
    t = " ".join((text or "").split())
    return (t[:limit] + "…") if len(t) > limit else (t or "—")


def _persist_user_message(conversation_id, conv, user_message, turn_id):
    first = chat_store.get_message_count(conversation_id) == 0
    chat_store.append_message(conversation_id, "user", user_message, turn_id=turn_id)
    if first and not (conv or {}).get("title"):
        chat_store.rename_conversation(conversation_id, _make_title(user_message))


def _render_for_summary(m, lang):
    role = m.get("role")
    if role == "tool":
        return f"Tool {m.get('name') or '?'}: {_clip(m.get('content'), 400)}"
    who = ("Utente" if lang == "it" else "User") if role == "user" \
        else ("Assistente" if lang == "it" else "Assistant")
    text = m.get("content") or ""
    if role == "assistant" and m.get("tool_calls"):
        names = ", ".join(
            (tc.get("function") or {}).get("name", "?") for tc in m["tool_calls"] if isinstance(tc, dict))
        text = (text + " " if text else "") + f"[chiama tool: {names}]" if lang == "it" \
            else (text + " " if text else "") + f"[calls tools: {names}]"
    return f"{who}: {text}"


def _summarize(prev_summary, folded_msgs, model, lang):
    """Ask the LLM for an updated running summary. Returns the text or None."""
    parts = []
    if prev_summary:
        parts.append(f"[{MESSAGES[lang]['summary_heading']}]\n{prev_summary}\n")
    parts.extend(_render_for_summary(m, lang) for m in folded_msgs)
    convo = "\n".join(parts)
    sys = (
        "Sei un compressore di conversazioni. Produci un riassunto conciso ma completo "
        "della conversazione tra uno staffing manager e un assistente AI. Conserva i fatti "
        "chiave: nomi dei consulenti, ingaggi e richieste di staffing citati, progetti definiti, decisioni, "
        "azioni eseguite dai tool e numeri. Scrivi in italiano. Niente preamboli: "
        "restituisci solo il riassunto."
        if lang == "it" else
        "You compress conversations. Produce a concise but complete summary of the "
        "conversation between a staffing manager and an AI assistant. Preserve key facts: "
        "consultant names, engagements and staffing requests mentioned, defined projects, decisions, actions taken "
        "by tools and numbers. Write in English. No preamble: return only the summary."
    )
    try:
        text, _ = _llm_call(model, [{"role": "system", "content": sys},
                                    {"role": "user", "content": convo}], purpose="compact")
        return text.strip() or None
    except Exception as e:
        logger.warning(f"⚠️  Compaction summarization failed: {type(e).__name__}")
        return None


def compact_conversation(conversation_id, model, lang, conv=None, force=False):
    """Fold older messages into the running summary. Returns how many were folded."""
    conv = conv or chat_store.get_conversation(conversation_id)
    if not conv:
        return 0
    after = conv.get("summary_upto") or 0
    keep = min(MAX_HISTORY_MESSAGES, 4) if force else MAX_HISTORY_MESSAGES
    folded, new_upto = chat_store.get_messages_for_compaction(conversation_id, keep, after_id=after)
    if not folded:
        return 0
    summary = _summarize(conv.get("summary") or "", folded, model, lang)
    if not summary:
        return 0
    chat_store.set_summary(conversation_id, summary, new_upto)
    logger.info(f"🗜️  Compacted {len(folded)} messages in {conversation_id} (summary_upto={new_upto})")
    return len(folded)


def maybe_autocompact(conversation_id, model, lang):
    if COMPACT_THRESHOLD <= 0:
        return
    conv = chat_store.get_conversation(conversation_id)
    if not conv:
        return
    after = conv.get("summary_upto") or 0
    if chat_store.get_message_count(conversation_id, after_id=after) > COMPACT_THRESHOLD:
        try:
            compact_conversation(conversation_id, model, lang, conv=conv)
        except Exception as e:
            logger.warning(f"⚠️  Auto-compaction failed: {type(e).__name__}: {e}")


def _fetch_context_info(mcp_session_id):
    """Condensed tool-server context (projects / engagements / consultants) appended
    to the system prompt. Returns a string (possibly empty)."""
    context_parts = []
    try:
        context = mcp_client.get_session_context_by_id(mcp_session_id)
        if context and context.get("projects"):
            projects = context.get("projects", {})
            if projects:
                project_list = [f"- {name}: {proj.get('description', 'N/A')}"
                                for name, proj in projects.items()]
                context_parts.append(
                    "\n\n📋 IMPORTANT - Projects already defined in this session:\n" + "\n".join(project_list))
                context_parts.append(
                    "\n\nIf the user refers to 'this project' or 'the project', use the skills from these saved projects.")
        if context and context.get("last_queried_engagements"):
            engagements_list = context.get("last_queried_engagements", [])
            if engagements_list:
                context_parts.append(f"\n\n🎯 ENGAGEMENT REFERENCE INDEX ({len(engagements_list)} total):\n")
                for idx, engagement in enumerate(engagements_list[:10], 1):
                    context_parts.append(f"[ENGAGEMENT {idx}] = {engagement.get('engagement_id', 'N/A')}\n")
                context_parts.append("\n⚠️ ORDINAL REFERENCE INSTRUCTIONS:\n")
                context_parts.append("- User says 'the third engagement' → use engagement_id from [ENGAGEMENT 3]\n")
                context_parts.append("- ALWAYS use ID field for tool calls, NEVER index numbers\n")
                context_parts.append("- Full engagement details are in conversation history (don't duplicate)\n")
        if context and context.get("last_search_results"):
            search_results = context.get("last_search_results", [])
            if search_results:
                context_parts.append(f"\n\n👥 CONSULTANT REFERENCE INDEX ({len(search_results)} total):\n")
                for idx, con in enumerate(search_results[:10], 1):
                    context_parts.append(
                        f"[CON {idx}] {con.get('first_name', '')} {con.get('last_name', '')} - {con.get('role', 'N/A')}\n")
                context_parts.append("\n⚠️ INSTRUCTIONS:\n")
                context_parts.append("- User asks 'details of the first one' → refer to [CON 1] from conversation history\n")
                context_parts.append("- Full consultant details already shown in previous messages\n")
                context_parts.append("- Use search_consultants tool ONLY for NEW search criteria\n")
    except Exception as e:
        logger.warning(f"⚠️  Could not retrieve context: {e}")
    return "".join(context_parts)


def _build_system_prompt(lang, conv, mcp_session_id):
    base = load_system_prompt(lang)
    date_context = f"\n\n📅 CURRENT DATE: Today is {date.today().strftime('%d/%m/%Y')}."
    context_info = _fetch_context_info(mcp_session_id)
    summary_info = (f"\n\n## {MESSAGES[lang]['summary_heading']}\n{conv['summary']}"
                    if conv.get("summary") else "")
    # Kept last: small models follow the end of a long prompt more closely.
    language = f"\n\n{MESSAGES[lang]['reply_language']}"
    return f"{base}{date_context}{context_info}{summary_info}{language}"


def _history_messages(conversation_id, conv, lang, nonce):
    """Recent window from the store, with tool results re-fenced as data."""
    summary_upto = conv.get("summary_upto") or 0
    out = []
    for m in chat_store.get_recent_messages(conversation_id, MAX_HISTORY_MESSAGES, after_id=summary_upto):
        if m.get("role") == "tool":
            m = dict(m)
            m["content"] = _fence(m.get("name") or "tool", m.get("content") or "", lang, nonce)
        out.append(m)
    return out


def _classify_provider_error(err, model_to_use, lang, msg, request_id):
    """Map a provider exception to a contract error payload + HTTP status. Raw
    exception text never reaches the client (details go to the log)."""
    error_str = str(err)
    error_type = type(err).__name__
    low = error_str.lower()
    status = getattr(err, "status_code", None)

    def _payload(code, text):
        return {"error": text, "code": code, "model": model_to_use, "request_id": request_id}

    if "ConnectError" in error_type or "getaddrinfo failed" in error_str or "connection error" in low:
        logger.error(f"🌐 LLM provider connection error: {error_type}: {error_str}")
        return _payload("connection_error", msg["connection_error"].format(request_id=request_id)), 503
    if ("invalid_api_key" in error_str or "Incorrect API key" in error_str
            or "AuthenticationError" in error_type or status == 401 or "Error code: 401" in error_str):
        logger.error("🔑 LLM provider authentication error")
        prefix = "OPENROUTER" if LLM_PROVIDER == "openrouter" else "OPENAI"
        return _payload("auth_error", msg["auth_error"].format(
            key_var=f"{prefix}_API_KEY", url_var=f"{prefix}_BASE_URL")), 401
    if "timeout" in low or "timed out" in low:
        logger.warning("⏱️  LLM provider timeout")
        _record_observed_health(model_to_use, "down", "timeout")
        return _payload("timeout", msg["timeout_error"]), 504
    if ("rate limit" in low or "rate_limit" in low or "ratelimit" in low or "overloaded" in low
            or "temporarily" in low or "RateLimitError" in error_type or status in (429, 502, 503)
            or any(f"Error code: {c}" in error_str for c in (429, 502, 503))):
        logger.warning("🚦 LLM provider overloaded/rate-limited for model %s: %s", model_to_use, error_str[:200])
        _record_observed_health(model_to_use, "down", "recent error")
        return _payload("model_overloaded", msg["model_overloaded"]), 503
    if "content_filter" in error_str or "ResponsibleAIPolicyViolation" in error_str:
        logger.warning("⚠️  Content filter triggered")
        return _payload("content_filter", msg["content_filter"]), 200
    logger.error(f"❌ Unclassified LLM error [{request_id}]: {error_type}: {error_str}")
    logger.debug(traceback.format_exc())
    return _payload("llm_error", msg["internal_error"].format(request_id=request_id)), 500


# ── The agent loop ───────────────────────────────────────────────────────────
def _prepare_turn(data):
    """Shared setup for a chat turn. Returns ("respond", (payload, status)) for
    immediate replies (validation, /compact) or ("turn", ctx) with everything
    _run_turn needs. Must run in the request thread (reads g)."""
    user_message = data.get("message", "")
    if not isinstance(user_message, str):
        user_message = str(user_message or "")
    lang = resolve_lang(data.get("lang"))
    msg = MESSAGES[lang]
    if not user_message.strip():
        return ("respond", ({"error": msg["message_required"], "code": "validation_error"}, 400))

    model_to_use = resolve_model(data.get("model"))
    conv = _owned_conversation(data.get("conversation_id"))
    if conv is None:
        conversation_id = chat_store.create_conversation(g.client_id, model=model_to_use, lang=lang)
        conv = chat_store.get_conversation(conversation_id)
    else:
        conversation_id = conv["id"]
    mcp_session_id = conversation_id

    if user_message.strip().lower() == "/compact":
        try:
            n = compact_conversation(conversation_id, model_to_use, lang, conv=conv, force=True)
        except Exception as e:
            logger.warning(f"⚠️  Manual compaction failed: {type(e).__name__}: {e}")
            n = -1
        text = (msg["compact_done"].format(count=n) if n > 0
                else msg["compact_nothing"] if n == 0 else msg["compact_error"])
        return ("respond", ({"response": text, "function_calls": [], "mcp_enabled": True,
                             "conversation_id": conversation_id, "compacted": max(n, 0)}, 200))

    sanitized_message = user_message
    lowered = user_message.lower()
    if any(p in lowered for p in ("show all", "show me all", "list all consultants")):
        sanitized_message = re.sub(r"show me all", "list the available consultants", sanitized_message, flags=re.IGNORECASE)
        sanitized_message = re.sub(r"show all", "list the available consultants", sanitized_message, flags=re.IGNORECASE)

    try:
        mcp_tools = mcp_client.discover_tools()
        mutating_tools = mcp_client.mutating_tool_names(mcp_tools)
        if DISABLE_WRITE_TOOLS:
            mcp_tools = [t for t in mcp_tools if not t.get("mutating")]
        tools = mcp_client.convert_to_openai_tools(mcp_tools, strict=STRICT_TOOL_SCHEMAS)
    except MCPError as e:
        logger.warning(f"⚠️  Failed to discover tools [{e.code}]: {e}")
        tools, mutating_tools = [], set()
    except Exception as e:
        logger.warning(f"⚠️  Failed to discover tools: {type(e).__name__}: {e}")
        tools, mutating_tools = [], set()

    turn_id = str(uuid.uuid4())
    nonce = _new_nonce()  # one fence id per turn, shared by every tool result
    messages = [{"role": "system", "content": _build_system_prompt(lang, conv, mcp_session_id)}]
    messages.extend(_history_messages(conversation_id, conv, lang, nonce))
    messages.append({"role": "user", "content": sanitized_message})

    # Guardrail: if the user message looks like a prompt-injection attempt (regex
    # hit or an obfuscated blob), append a defensive reminder. The HITL gate on
    # writes remains the real backstop.
    if guardrails.is_suspicious(sanitized_message):
        inj = guardrails.detect_injection(sanitized_message)
        log_event("guardrail", level=logging.WARNING, check="user_injection",
                  patterns=inj or ["obfuscated"])
        messages.append({"role": "system", "content": guardrails.injection_system_note(lang)})

    return ("turn", {
        "conv": conv, "conversation_id": conversation_id, "mcp_session_id": mcp_session_id,
        "messages": messages, "tools": tools, "mutating_tools": mutating_tools,
        "model_to_use": model_to_use, "lang": lang, "msg": msg,
        "sanitized_message": sanitized_message,
        "client_id": g.client_id, "request_id": g.request_id, "turn_id": turn_id,
        "nonce": nonce, "abort": threading.Event(),
    })


class _TurnState:
    def __init__(self):
        self.t0 = time.time()
        self.user_persisted = False
        self.partial = []            # assistant text of completed LLM rounds
        self.live = []               # text of the LLM call currently streaming
        self.function_calls_made = []
        self.usage = {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0}
        self.usage_seen = False
        self.llm_calls = 0
        self.tool_calls_used = 0
        # Set once a terminal event (done/confirmation/error) was produced: a later
        # GeneratorExit (consumer stopped iterating) is then NOT a client abort.
        self.finished = False


def _trace(ctx, kind, payload, duration_ms=None):
    try:
        chat_store.record_turn_event(ctx["conversation_id"], ctx["turn_id"], kind, payload, duration_ms)
    except Exception as e:
        logger.warning(f"⚠️  Could not record turn event {kind}: {e}")


def _ensure_user_persisted(ctx, state):
    if not state.user_persisted:
        _persist_user_message(ctx["conversation_id"], ctx["conv"], ctx["sanitized_message"], ctx["turn_id"])
        state.user_persisted = True


def _add_usage(state, usage):
    if not usage:
        return
    state.usage_seen = True
    for k in ("prompt_tokens", "completion_tokens", "total_tokens"):
        state.usage[k] += int(usage.get(k) or 0)


def _usage_payload(ctx, state):
    model = ctx["model_to_use"]
    u = state.usage if state.usage_seen else {"prompt_tokens": None, "completion_tokens": None, "total_tokens": None}
    cost = (_estimate_cost(model, state.usage["prompt_tokens"], state.usage["completion_tokens"])
            if state.usage_seen else None)
    return {"prompt_tokens": u["prompt_tokens"], "completion_tokens": u["completion_tokens"],
            "total_tokens": u["total_tokens"], "cost_usd": cost,
            "duration_ms": int((time.time() - state.t0) * 1000), "model": model,
            "llm_calls": state.llm_calls}


def _over_time_budget(state):
    return TURN_TIME_BUDGET_S > 0 and (time.time() - state.t0) > TURN_TIME_BUDGET_S


def _check_abort(ctx):
    if ctx["abort"].is_set():
        raise _TurnAborted()


def _handle_abort(ctx, state):
    """Client went away: persist what we have with a marker, no further calls."""
    try:
        _ensure_user_persisted(ctx, state)
        text = "".join(state.partial) + "".join(state.live) + ctx["msg"]["interrupted_marker"]
        chat_store.append_message(ctx["conversation_id"], "assistant", text, turn_id=ctx["turn_id"],
                                  model=ctx["model_to_use"],
                                  usage_prompt_tokens=state.usage["prompt_tokens"] if state.usage_seen else None,
                                  usage_completion_tokens=state.usage["completion_tokens"] if state.usage_seen else None)
        _trace(ctx, "error", {"code": "aborted", "error": "client disconnected"})
        log_event("turn_aborted", level=logging.WARNING, turn_id=ctx["turn_id"],
                  llm_calls=state.llm_calls, tool_calls=state.tool_calls_used)
    except Exception as e:
        logger.warning(f"⚠️  Could not persist aborted turn: {e}")


def _run_turn(ctx):
    """Generator for one chat turn, yielding (kind, payload):
      meta | delta | tools | status | tool_call | tool_result | confirmation |
      usage | done | error   (error payload is (body, http_status)).
    Safe to run in a worker thread: it never touches Flask's request context."""
    _log_ctx.request_id = ctx["request_id"]
    state = _TurnState()
    try:
        for ev in _turn_body(ctx, state):
            if ev[0] in ("done", "confirmation", "error"):
                state.finished = True
            yield ev
    except GeneratorExit:
        if not state.finished:
            ctx["abort"].set()
            _handle_abort(ctx, state)
        raise
    except _TurnAborted:
        _handle_abort(ctx, state)
        return
    except Exception as e:
        logger.error(f"❌ Unhandled error in turn {ctx['turn_id']}: {type(e).__name__}: {e}")
        logger.debug(traceback.format_exc())
        payload = {"error": ctx["msg"]["internal_error"].format(request_id=ctx["request_id"]),
                   "code": "internal", "model": ctx["model_to_use"], "request_id": ctx["request_id"]}
        _trace(ctx, "error", payload)
        state.finished = True
        yield ("error", (payload, 500))


def _turn_body(ctx, state):
    messages = ctx["messages"]
    tools = ctx["tools"]
    mutating_tools = ctx["mutating_tools"]
    model_to_use = ctx["model_to_use"]
    lang, msg = ctx["lang"], ctx["msg"]
    conversation_id = ctx["conversation_id"]
    mcp_session_id = ctx["mcp_session_id"]
    turn_id, request_id, nonce = ctx["turn_id"], ctx["request_id"], ctx["nonce"]

    yield ("meta", {"request_id": request_id, "turn_id": turn_id, "conversation_id": conversation_id,
                    "model": model_to_use, "provider": LLM_PROVIDER})
    log_event("turn_start", turn_id=turn_id, conversation_id=conversation_id, model=model_to_use,
              lang=lang, tools=len(tools), history=len(messages) - 2)

    iteration = 0
    assistant_message = ""
    while True:
        _check_abort(ctx)
        if _over_time_budget(state):
            log_event("time_budget_exceeded", level=logging.WARNING, turn_id=turn_id)
            assistant_message = msg["time_budget"]
            break

        tool_choice = "auto" if state.tool_calls_used < MAX_TOOL_CALLS_PER_TURN else "none"
        kwargs = _llm_kwargs(model_to_use, messages, tools, tool_choice)
        try:
            state.live = []
            out = yield from _llm_stream_call(ctx, kwargs, live=state.live)
        except _TurnAborted:
            raise
        except Exception as e:
            payload, status = _classify_provider_error(e, model_to_use, lang, msg, request_id)
            _trace(ctx, "error", payload)
            yield ("error", (payload, status))
            return

        state.llm_calls += 1
        state.live = []
        _add_usage(state, out["usage"])
        content = "".join(out["content"])
        if content:
            state.partial.append(content)
        log_event("llm_call", model=model_to_use, stream=True, iteration=iteration,
                  duration_ms=out["duration_ms"], tool_calls=len(out["tool_acc"]),
                  **(out["usage"] or {}))

        if not out["tool_acc"]:
            assistant_message = content or msg["max_iterations"]
            break

        # Tool-call round.
        tool_calls = [out["tool_acc"][i] for i in sorted(out["tool_acc"].keys())]
        for i, tc in enumerate(tool_calls):
            if not tc["id"]:
                tc["id"] = f"call_{turn_id[:8]}_{iteration}_{i}"
        assistant_tc_msg = {
            "role": "assistant", "content": content or None,
            "tool_calls": [{"id": tc["id"], "type": "function",
                            "function": {"name": tc["name"], "arguments": tc["args"] or "{}"}}
                           for tc in tool_calls],
        }
        messages.append(assistant_tc_msg)
        _ensure_user_persisted(ctx, state)
        chat_store.append_message(conversation_id, "assistant", content or "",
                                  tool_calls=assistant_tc_msg["tool_calls"], turn_id=turn_id, model=model_to_use)
        yield ("tools", {"tools": [tc["name"] for tc in tool_calls]})

        halted = False
        for tc in tool_calls:
            name, call_id = tc["name"], tc["id"]
            args = _parse_tool_args(tc["args"])
            args.pop("session_id", None)       # never trust a model-supplied session
            args.pop("idempotency_key", None)  # set server-side from the pending token

            def _tool_msg(content_text, call_id=call_id, name=name):
                messages.append({"role": "tool", "tool_call_id": call_id, "name": name,
                                 "content": _fence(name, content_text, lang, nonce)})
                chat_store.append_message(conversation_id, "tool", content_text,
                                          tool_call_id=call_id, name=name, turn_id=turn_id)

            if halted:
                _tool_msg(json.dumps({"error": TOOL_SKIPPED_NOTE}))
                continue

            # Read-only mode: the model never saw write tools, but a hallucinated
            # call to one is refused here instead of reaching the HITL gate.
            if DISABLE_WRITE_TOOLS and name in mutating_tools:
                log_event("tool_refused", level=logging.WARNING, tool=name, reason="write_tools_disabled")
                _tool_msg(json.dumps({"error": WRITE_DISABLED_NOTE}))
                state.function_calls_made.append({"function": name, "arguments": args,
                                                  "error": "write_tools_disabled"})
                continue

            # HITL gate: a mutating tool halts the turn; the pending action lives
            # server-side and only its token reaches the browser.
            if name in mutating_tools:
                summary = _summarize_action(name, args, lang)
                token, expires_at = chat_store.create_pending_action(
                    conversation_id, ctx["client_id"], name, args, summary, PENDING_ACTION_TTL_S,
                    tool_call_id=call_id, turn_id=turn_id, lang=lang, model=model_to_use)
                pending = {"token": token, "tool": name, "arguments": args,
                           "summary": summary, "expires_at": expires_at}
                log_event("hitl", stage="pending", tool=name, token=token, turn_id=turn_id)
                _trace(ctx, "confirmation", pending)
                # The turn pauses here: record its usage now (the confirm call
                # records its own), so cost is never lost on the HITL path.
                usage = _usage_payload(ctx, state)
                _trace(ctx, "usage", usage, usage["duration_ms"])
                log_event("usage", turn_id=turn_id, **usage)
                yield ("confirmation", {
                    "response": msg["confirm_prompt"].format(summary=summary),
                    "requires_confirmation": True,
                    "pending_action": pending,
                    "conversation_id": conversation_id,
                    "model": model_to_use,
                    "function_calls": state.function_calls_made,
                    "mcp_enabled": True,
                    "turn_id": turn_id,
                    "usage": usage,
                })
                halted = True
                continue

            # Budgets: extra calls are answered with an error the model can act on.
            if state.tool_calls_used >= MAX_TOOL_CALLS_PER_TURN or _over_time_budget(state):
                note = (TOOL_BUDGET_NOTE.format(n=MAX_TOOL_CALLS_PER_TURN)
                        if state.tool_calls_used >= MAX_TOOL_CALLS_PER_TURN else TIME_BUDGET_NOTE)
                log_event("tool_budget_exceeded", level=logging.WARNING, tool=name, turn_id=turn_id)
                _trace(ctx, "tool_call", {"id": call_id, "name": name, "args": args})
                yield ("tool_call", {"id": call_id, "name": name, "args": args})
                _tool_msg(json.dumps({"error": note}))
                state.function_calls_made.append({"function": name, "arguments": args, "error": note})
                res_ev = {"id": call_id, "name": name, "ok": False, "duration_ms": 0,
                          "summary": _clip(note), "count": None, "error": "budget_exceeded"}
                _trace(ctx, "tool_result", res_ev, 0)
                yield ("tool_result", res_ev)
                continue

            _check_abort(ctx)
            _trace(ctx, "tool_call", {"id": call_id, "name": name, "args": args})
            log_event("tool_call", tool=name, call_id=call_id, args=redact_args(args))
            yield ("tool_call", {"id": call_id, "name": name, "args": args})
            yield ("status", {"tool": name})

            t_tool = time.time()
            ok, error, result = True, None, None
            try:
                result = mcp_client.execute_tool(name, {**args, "session_id": mcp_session_id})
            except MCPError as e:
                ok, error = False, _tool_error_text(e)
                logger.error(f"❌ Tool {name} failed [{e.code}]: {e.message}")
            except Exception as e:
                ok, error = False, _tool_error_text(e)
                logger.error(f"❌ Tool {name} raised {type(e).__name__}: {e}")
            duration_ms = int((time.time() - t_tool) * 1000)
            state.tool_calls_used += 1

            payload_for_model = result if ok else {"error": error}
            text, truncated = _serialize_tool_result(payload_for_model, lang)
            _tool_msg(text)
            if ok:
                state.function_calls_made.append({"function": name, "arguments": args, "result": result})
            else:
                state.function_calls_made.append({"function": name, "arguments": args, "error": error})
            count = _count_items(result) if ok else None
            res_ev = {"id": call_id, "name": name, "ok": ok, "duration_ms": duration_ms,
                      "summary": _tool_result_summary(result, count, error), "count": count}
            if not ok:
                res_ev["error"] = error
            if truncated:
                res_ev["truncated"] = True
            _trace(ctx, "tool_result", res_ev, duration_ms)
            log_event("tool_result", tool=name, ok=ok, duration_ms=duration_ms, count=count,
                      truncated=truncated)
            yield ("tool_result", res_ev)

        if halted:
            return  # the turn resumes in /chat/confirm

        iteration += 1
        if iteration >= MAX_TOOL_CALL_ITERATIONS:
            logger.warning(f"⚠️  Reached max iterations ({MAX_TOOL_CALL_ITERATIONS})")
            assistant_message = content or msg["max_iterations"]
            break

    # ── Finish: persist, usage, done ─────────────────────────────────────────
    _check_abort(ctx)  # client left while the last step ran: persist with marker
    if LLM_PROVIDER == "openrouter":
        _record_observed_health(model_to_use, "ok", "recent answer OK")
    # Output guardrail: never persist/return a reply that dumps the system prompt.
    # (Deltas already streamed are superseded by done.response in the UI.)
    assistant_message, leaked = _guard_answer(assistant_message, messages[0]["content"], lang)
    _ensure_user_persisted(ctx, state)
    chat_store.append_message(conversation_id, "assistant", assistant_message, turn_id=turn_id,
                              model=model_to_use,
                              usage_prompt_tokens=state.usage["prompt_tokens"] if state.usage_seen else None,
                              usage_completion_tokens=state.usage["completion_tokens"] if state.usage_seen else None)
    chat_store.set_conversation_meta(conversation_id, model=model_to_use, lang=lang)
    maybe_autocompact(conversation_id, model_to_use, lang)

    usage = _usage_payload(ctx, state)
    _trace(ctx, "usage", usage, usage["duration_ms"])
    log_event("usage", turn_id=turn_id, **usage)
    yield ("usage", usage)
    done = {
        "response": assistant_message,
        "function_calls": state.function_calls_made,
        "mcp_enabled": True,
        "session_id": mcp_session_id,
        "conversation_id": conversation_id,
        "model": model_to_use,
        "provider": LLM_PROVIDER,
        "turn_id": turn_id,
        "usage": usage,
    }
    if leaked:
        done["redacted"] = True  # UI: replace the streamed text with done.response
    yield ("done", done)


def _with_heartbeat(ctx, gen):
    """Run the turn generator in a worker thread and relay its events; emit a
    heartbeat when nothing arrived for HEARTBEAT_INTERVAL_S. On GeneratorExit
    (client aborted) set the abort flag so the worker stops at its next
    checkpoint without further LLM/tool calls."""
    q = queue.Queue()
    sentinel = object()

    def worker():
        _log_ctx.request_id = ctx["request_id"]
        try:
            for ev in gen:
                q.put(ev)
        except Exception as e:  # _run_turn handles its own errors; belt and braces
            logger.error(f"❌ Turn worker crashed: {type(e).__name__}: {e}")
            q.put(("error", ({"error": ctx["msg"]["internal_error"].format(request_id=ctx["request_id"]),
                              "code": "internal", "request_id": ctx["request_id"]}, 500)))
        finally:
            q.put(sentinel)

    threading.Thread(target=worker, daemon=True, name=f"turn-{ctx['turn_id'][:8]}").start()
    try:
        while True:
            try:
                ev = q.get(timeout=max(1, HEARTBEAT_INTERVAL_S))
            except queue.Empty:
                yield ("heartbeat", {})
                continue
            if ev is sentinel:
                return
            yield ev
    except GeneratorExit:
        ctx["abort"].set()
        raise


def _sse(events):
    """Serialize (kind, payload) turn events as Server-Sent Events."""
    try:
        for kind, data in events:
            body = data[0] if kind == "error" else data
            yield f"event: {kind}\ndata: {json.dumps(body, ensure_ascii=False, default=str)}\n\n"
    finally:
        close = getattr(events, "close", None)
        if callable(close):
            close()


@app.route("/chat/stream", methods=["POST"])
def chat_stream():
    """Streaming chat: Server-Sent Events per the Crewline contract (meta, delta,
    tools, tool_call, status, tool_result, usage, heartbeat, confirmation, error,
    done). Validation errors and /compact answer with plain JSON."""
    data = request.get_json(silent=True) or {}
    limited = _rate_limited_response(resolve_lang(data.get("lang")))
    if limited:
        return limited
    kind, value = _prepare_turn(data)
    if kind == "respond":
        payload, status = value
        return jsonify(payload), status
    ctx = value
    return Response(
        _sse(_with_heartbeat(ctx, _run_turn(ctx))),
        mimetype="text/event-stream",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )


@app.route("/chat", methods=["POST"])
def chat():
    """Non-streaming chat: consumes the same turn generator and returns the
    done (or confirmation / error) JSON."""
    data = request.get_json(silent=True) or {}
    limited = _rate_limited_response(resolve_lang(data.get("lang")))
    if limited:
        return limited
    kind, value = _prepare_turn(data)
    if kind == "respond":
        payload, status = value
        return jsonify(payload), status
    ctx = value
    parts = []
    terminal = None
    # Consume the generator to the end (not just to the terminal event): after a
    # confirmation it still persists the skipped tool results of the batch, and
    # an early close would look like a client abort.
    for ev, payload in _run_turn(ctx):
        if ev == "delta":
            parts.append(payload.get("text", ""))
        elif ev in ("confirmation", "error", "done") and terminal is None:
            terminal = (ev, payload)
    if terminal is None:
        return jsonify({"error": ctx["msg"]["internal_error"].format(request_id=ctx["request_id"]),
                        "code": "internal", "request_id": ctx["request_id"]}), 500
    ev, payload = terminal
    if ev == "error":
        body, status = payload
        return jsonify(body), status
    if ev == "done" and not payload.get("response"):
        payload["response"] = "".join(parts)
    return jsonify(payload), 200


@app.route("/chat/confirm", methods=["POST"])
def chat_confirm():
    """Decide a pending write action: body {token, confirmed, lang?, model?}.
    Arguments are never accepted from the client — they come from the stored
    pending action. 404 unknown/expired, 409 already decided, 403 not owner."""
    data = request.get_json(silent=True) or {}
    token = str(data.get("token") or "").strip()
    confirmed = bool(data.get("confirmed", False))
    action = chat_store.get_pending_action(token)
    lang = resolve_lang(data.get("lang") or (action or {}).get("lang"))
    msg = MESSAGES[lang]
    limited = _rate_limited_response(lang)
    if limited:
        return limited
    if not action:
        return jsonify({"error": msg["confirm_invalid"], "code": "not_found"}), 404
    if action.get("client_id") != g.client_id:
        return jsonify({"error": msg["confirm_forbidden"], "code": "forbidden"}), 403
    if action.get("used_at"):
        return jsonify({"error": msg["confirm_used"], "code": "already_used"}), 409
    if chat_store.is_pending_action_expired(action):
        return jsonify({"error": msg["confirm_expired"], "code": "expired"}), 404
    if DISABLE_WRITE_TOOLS and confirmed:
        # Read-only mode must also refuse an action that was created before the
        # flag was set, otherwise a stale token still performs the write.
        logger.warning("🔒 DISABLE_WRITE_TOOLS=true: refusing confirmed action %s",
                       action.get("tool"))
        return jsonify({"error": msg["confirm_invalid"], "code": "write_tools_disabled"}), 403
    conv = _owned_conversation(action.get("conversation_id"))
    if conv is None:
        return jsonify({"error": msg["conv_not_found"], "code": "not_found"}), 404
    conversation_id = conv["id"]
    model_to_use = resolve_model(data.get("model") or action.get("model"))
    decision = "confirmed" if confirmed else "cancelled"
    if not chat_store.claim_pending_action(token, decision):  # atomic: double submit -> 409
        return jsonify({"error": msg["confirm_used"], "code": "already_used"}), 409

    tool = action["tool"]
    arguments = action.get("arguments") or {}
    summary = action.get("summary") or _summarize_action(tool, arguments, lang)
    turn_id = action.get("turn_id") or str(uuid.uuid4())
    call_id = action.get("tool_call_id") or f"call_{token[:8]}"
    nonce = _new_nonce()

    def _done(response_text, function_calls, usage, audit_id, extra):
        body = {"response": response_text, "function_calls": function_calls, "mcp_enabled": True,
                "session_id": conversation_id, "conversation_id": conversation_id,
                "model": model_to_use, "provider": LLM_PROVIDER, "turn_id": turn_id,
                "usage": usage, "audit_id": audit_id}
        body.update(extra)
        return jsonify(body), 200

    if not confirmed:
        chat_store.append_message(conversation_id, "tool",
                                  json.dumps({"status": "cancelled", "message": "action cancelled by the user"}),
                                  tool_call_id=call_id, name=tool, turn_id=turn_id)
        text = msg["action_cancelled"]
        chat_store.append_message(conversation_id, "assistant", text, turn_id=turn_id, model=model_to_use)
        audit_id = chat_store.add_audit_entry(g.client_id, conversation_id, tool, arguments, summary,
                                              "cancelled", "cancelled")
        chat_store.record_turn_event(conversation_id, turn_id, "confirm_result",
                                     {"token": token, "tool": tool, "decision": "cancelled",
                                      "ok": False, "audit_id": audit_id})
        log_event("hitl", stage="decided", decision="cancelled", tool=tool, token=token, audit_id=audit_id)
        return _done(text, [], None, audit_id, {"confirmed": False, "cancelled": True})

    # Confirmed: execute with the stored arguments; the token doubles as the
    # idempotency key so a replayed request never performs a second write.
    t_tool = time.time()
    ok, error, result = True, None, None
    try:
        result = mcp_client.execute_tool(tool, {**arguments, "session_id": conversation_id},
                                         idempotency_key=token)
    except MCPError as e:
        ok, error = False, _tool_error_text(e)
        logger.error(f"❌ Confirmed action {tool} failed [{e.code}]: {e.message}")
    except Exception as e:
        ok, error = False, _tool_error_text(e)
        logger.error(f"❌ Confirmed action {tool} raised {type(e).__name__}: {e}")
    duration_ms = int((time.time() - t_tool) * 1000)
    payload_for_model = result if ok else {"error": error}
    text, _ = _serialize_tool_result(payload_for_model, lang)
    chat_store.append_message(conversation_id, "tool", text, tool_call_id=call_id, name=tool, turn_id=turn_id)
    audit_id = chat_store.add_audit_entry(g.client_id, conversation_id, tool, arguments, summary,
                                          "confirmed", "ok" if ok else "error", error)
    count = _count_items(result) if ok else None
    chat_store.record_turn_event(conversation_id, turn_id, "confirm_result",
                                 {"token": token, "tool": tool, "decision": "confirmed", "ok": ok,
                                  "duration_ms": duration_ms, "audit_id": audit_id,
                                  "summary": _tool_result_summary(result, count, error),
                                  **({"error": error} if error else {})}, duration_ms)
    log_event("hitl", stage="decided", decision="confirmed", tool=tool, token=token, ok=ok,
              duration_ms=duration_ms, audit_id=audit_id)

    # One LLM call to phrase the outcome, resuming from the REAL persisted history
    # (user message, assistant tool_calls, tool results of this turn included).
    assistant_message, usage = "", None
    t0 = time.time()
    llm_calls = 0
    try:
        system_prompt = _build_system_prompt(lang, conv, conversation_id)
        messages = [{"role": "system", "content": system_prompt}]
        messages.extend(_history_messages(conversation_id, conv, lang, nonce))
        try:
            phrase_tools = mcp_client.convert_to_openai_tools(
                mcp_client.discover_tools(), strict=STRICT_TOOL_SCHEMAS)
        except Exception:
            phrase_tools = None
        llm_calls = 1
        assistant_message, usage = _llm_call(model_to_use, messages, purpose="confirm",
                                             tools=phrase_tools or None)
        assistant_message = (assistant_message or "").strip()
        assistant_message, _ = _guard_answer(assistant_message, system_prompt, lang)
    except Exception as e:
        logger.warning(f"⚠️  Confirm phrasing call failed: {type(e).__name__}: {e}")
    if not assistant_message:
        if not ok:
            assistant_message = msg["action_failed"].format(error=error)
        else:
            detail = result.get("message") if isinstance(result, dict) else None
            assistant_message = f"{msg['action_done']} {detail or ''}".strip()
    chat_store.append_message(conversation_id, "assistant", assistant_message, turn_id=turn_id,
                              model=model_to_use,
                              usage_prompt_tokens=(usage or {}).get("prompt_tokens"),
                              usage_completion_tokens=(usage or {}).get("completion_tokens"))
    chat_store.set_conversation_meta(conversation_id, model=model_to_use, lang=lang)
    maybe_autocompact(conversation_id, model_to_use, lang)

    usage_payload = {
        "prompt_tokens": (usage or {}).get("prompt_tokens"),
        "completion_tokens": (usage or {}).get("completion_tokens"),
        "total_tokens": (usage or {}).get("total_tokens"),
        "cost_usd": (_estimate_cost(model_to_use, usage["prompt_tokens"], usage["completion_tokens"]) if usage else None),
        "duration_ms": int((time.time() - t0) * 1000), "model": model_to_use, "llm_calls": llm_calls,
    }
    chat_store.record_turn_event(conversation_id, turn_id, "usage", usage_payload, usage_payload["duration_ms"])
    fc = {"function": tool, "arguments": arguments}
    fc["result" if ok else "error"] = result if ok else error
    return _done(assistant_message, [fc], usage_payload, audit_id, {"confirmed": True})


@app.route("/conversations/<conv_id>/trace", methods=["GET"])
def conversations_trace(conv_id):
    """Per-turn trace (tool_call | tool_result | usage | confirmation |
    confirm_result | error) of one of the caller's conversations."""
    if not _owned_conversation(conv_id):
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"], "code": "not_found"}), 404
    return jsonify({"events": chat_store.get_turn_events(conv_id)})


@app.route("/audit", methods=["GET"])
def audit_list():
    """Confirmed/cancelled write actions of the caller (own client_id only)."""
    try:
        limit = int(request.args.get("limit", 50))
    except ValueError:
        limit = 50
    return jsonify({"entries": chat_store.list_audit(g.client_id, limit)})


@app.route("/models", methods=["GET"])
def list_models():
    if LIVE_MODELS:
        catalog = fetch_live_models()
        models = catalog or [{"id": m, "name": m} for m in AVAILABLE_MODELS]
    else:
        models = [{"id": m, "name": m} for m in AVAILABLE_MODELS]
    return jsonify({"provider": LLM_PROVIDER, "default": DEFAULT_MODEL, "live": LIVE_MODELS,
                    "count": len(models), "models": models})


@app.route("/model_health", methods=["POST"])
def model_health():
    ids = (request.get_json(silent=True) or {}).get("ids", []) or []
    ids = [str(i) for i in ids if i][:60]  # cap to avoid abuse
    if LLM_PROVIDER != "openrouter":
        return jsonify({mid: {"state": "unknown", "reason": "provider is not OpenRouter"} for mid in ids})
    return jsonify(get_model_health(ids))


@app.route("/mcp/status", methods=["GET"])
def mcp_status():
    is_healthy = mcp_client.health_check()
    tools = []
    if is_healthy:
        try:
            tools = [{"name": t.get("name"), "description": t.get("description"),
                      "mutating": bool(t.get("mutating"))}
                     for t in mcp_client.discover_tools()]
        except Exception:
            tools = []
    return jsonify({"mcp_server": MCP_SERVER_URL, "healthy": is_healthy,
                    "session_id": mcp_client.session_id, "tools": tools, "tools_count": len(tools),
                    "write_tools_disabled": DISABLE_WRITE_TOOLS})


@app.route("/mcp/context", methods=["GET"])
def mcp_context():
    """Tool-server context for one of the caller's conversations
    (?conversation_id=...; the conversation id doubles as the session id)."""
    conv = _owned_conversation(request.args.get("conversation_id"))
    if not conv:
        return jsonify({"error": "No such conversation", "conversation_id": None}), 200
    return jsonify(mcp_client.get_session_context_by_id(conv["id"]))


# ── Persistent multi-conversation history ────────────────────────────────────
@app.route("/conversations", methods=["GET"])
def conversations_list():
    return jsonify({"conversations": chat_store.list_conversations(g.client_id)})


@app.route("/conversations", methods=["POST"])
def conversations_create():
    data = request.get_json(silent=True) or {}
    lang = resolve_lang(data.get("lang"))
    model = resolve_model(data.get("model"))
    conv_id = chat_store.create_conversation(g.client_id, model=model, lang=lang)
    logger.info(f"🆕 Created conversation {conv_id} for client {g.client_id[:8]}…")
    return jsonify({"id": conv_id, "title": None, "message_count": 0}), 201


@app.route("/conversations/<conv_id>/messages", methods=["GET"])
def conversations_messages(conv_id):
    conv = _owned_conversation(conv_id)
    if not conv:
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    return jsonify({"id": conv_id, "title": conv.get("title"), "model": conv.get("model"),
                    "lang": conv.get("lang"), "messages": chat_store.get_messages(conv_id)})


@app.route("/conversations/<conv_id>", methods=["PATCH"])
def conversations_rename(conv_id):
    if not _owned_conversation(conv_id):
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    title = ((request.get_json(silent=True) or {}).get("title") or "").strip()
    if not title:
        return jsonify({"error": "title required"}), 400
    chat_store.rename_conversation(conv_id, title[:120])
    return jsonify({"success": True, "id": conv_id, "title": title[:120]})


@app.route("/conversations/<conv_id>", methods=["DELETE"])
def conversations_delete(conv_id):
    """Delete a conversation and its messages/trace. The tool server's in-memory
    context for this id self-evicts on its idle TTL."""
    if not _owned_conversation(conv_id):
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    chat_store.delete_conversation(conv_id)
    logger.info(f"🗑️  Deleted conversation {conv_id}")
    return jsonify({"success": True, "id": conv_id})


@app.route("/conversations/<conv_id>/compact", methods=["POST"])
def conversations_compact(conv_id):
    conv = _owned_conversation(conv_id)
    if not conv:
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    data = request.get_json(silent=True) or {}
    lang = resolve_lang(data.get("lang") or conv.get("lang"))
    model = resolve_model(data.get("model") or conv.get("model"))
    n = compact_conversation(conv_id, model, lang, conv=conv, force=True)
    return jsonify({"success": n > 0, "compacted": n})


if __name__ == "__main__":
    if _api_key == "MISSING_API_KEY":
        logger.warning("⚠️  WARNING: no LLM API key set (OPENAI_API_KEY / OPENROUTER_API_KEY)!")
        logger.warning("Please create a .env file with your API key")
    # Bind to localhost by default; only expose on all interfaces (0.0.0.0) when
    # explicitly opted in via FLASK_HOST.
    host = os.getenv("FLASK_HOST", "127.0.0.1")
    port = int(os.getenv("FLASK_PORT", "5000"))
    logger.info("🚀 Starting Crewline Flask agent...")
    logger.info(f"📍 Open http://{'localhost' if host == '127.0.0.1' else host}:{port} in your browser")
    app.run(debug=False, host=host, port=port, threaded=True)
