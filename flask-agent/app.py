import os
import re
import json
import time
import logging
import requests
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta, date
from flask import Flask, request, jsonify, send_from_directory, session, make_response, g, Response
from flask_cors import CORS
from openai import OpenAI
from dotenv import load_dotenv
from mcp_client import MCPClient
import chat_store
import guardrails
import uuid

# Configure logging
logging.basicConfig(
    level=logging.INFO, format="%(asctime)s - %(name)s - %(levelname)s - %(message)s"
)
logger = logging.getLogger(__name__)

# Load environment variables
load_dotenv()

app = Flask(__name__, static_folder="static")
# Session cookies are signed with this key. A hardcoded default would let anyone
# forge a valid session cookie, so require it to be configured explicitly and
# fall back to a per-process random key (sessions reset on restart) otherwise.
app.secret_key = os.getenv("FLASK_SECRET_KEY")
if not app.secret_key:
    logger.warning(
        "⚠️  FLASK_SECRET_KEY not set — using a random per-process key. "
        "Sessions will not persist across restarts; set FLASK_SECRET_KEY in production."
    )
    app.secret_key = os.urandom(32)

# Serve static assets without long-lived caching so UI changes (app.js, style.css,
# index.html) reach the browser on a normal reload instead of being served stale.
app.config["SEND_FILE_MAX_AGE_DEFAULT"] = 0

# Configure session for same-origin access (localhost)
# NOTE: SameSite='None' requires Secure=True (HTTPS), which doesn't work on localhost
# Using 'Lax' allows cookies on same-origin requests (which is our case)
app.config["SESSION_COOKIE_SAMESITE"] = "Lax"  # Works with HTTP on localhost
app.config["SESSION_COOKIE_HTTPONLY"] = True  # Security: prevent JavaScript access
app.config["SESSION_COOKIE_SECURE"] = False  # Must be False for HTTP (localhost)
app.config["SESSION_COOKIE_NAME"] = "hr_session"  # Custom cookie name for debugging
app.config["PERMANENT_SESSION_LIFETIME"] = timedelta(hours=1)  # 1 hour session lifetime

# Application constants
MAX_TOOL_CALL_ITERATIONS = 10  # Prevent infinite loops in multi-tool scenarios
OPENAI_REQUEST_TIMEOUT = 30  # Seconds - typical LLM response time
# Size of the recent-history window actually SENT to the LLM each turn. The full
# history is persisted in SQLite (chat_store); this only bounds the per-message
# token cost, so a long conversation never inflates the cost of the next reply.
MAX_HISTORY_MESSAGES = int(os.getenv("MAX_HISTORY_MESSAGES", "20"))
# When the number of not-yet-summarized messages exceeds this, a compaction pass
# folds the older ones into a running summary (keeping the last MAX_HISTORY_MESSAGES
# verbatim). Set to 0 to disable automatic compaction.
COMPACT_THRESHOLD = int(os.getenv("COMPACT_THRESHOLD", "30"))

# Durable per-browser identity. The app has no login, so conversations are scoped
# to this cookie. Unlike the signed session cookie (1h, reset on restart without
# FLASK_SECRET_KEY), this one is long-lived so past chats remain reachable.
# NOTE: with no auth, anyone who sets this cookie value can read those chats — fine
# for a localhost demo, but add real auth before any multi-user deployment.
CLIENT_ID_COOKIE = "hr_client_id"
CLIENT_ID_MAX_AGE = 60 * 60 * 24 * 365  # 1 year

# ── Language / localization ──────────────────────────────────────────────────
# The UI sends a `lang` field with each request; it drives both the assistant's
# reply language (which SYSTEM_PROMPT.<lang>.md is loaded) and the language of the
# server-side user-facing messages below. Italian is the default; APP_DEFAULT_LANG
# overrides the server fallback used when a request omits or sends an unknown lang.
SUPPORTED_LANGS = ("it", "en")
DEFAULT_LANG = os.getenv("APP_DEFAULT_LANG", "it").strip().lower()
if DEFAULT_LANG not in SUPPORTED_LANGS:
    DEFAULT_LANG = "it"

# User-facing strings returned by the API, per language. Prompt-engineering text
# injected into the system prompt (ordinal/employee reference hints) stays English
# on purpose — it steers the model, it is not shown to the user.
MESSAGES = {
    "it": {
        "message_required": "Il messaggio è obbligatorio",
        "connection_error": (
            "❌ **Errore di connessione al provider LLM**\n\n"
            "Possibili cause:\n"
            "1. **Nessuna connessione a internet** - Controlla la rete\n"
            "2. **Chiave API mancante o non valida** - Controlla la configurazione nel file .env\n"
            "3. **Firewall/Proxy che blocca il provider** - Controlla le impostazioni di rete\n\n"
            "💡 **Suggerimento**: verifica credenziali e connessione, poi riprova.\n\n"
            "Dettagli tecnici: {error_type}"
        ),
        "auth_error": (
            "❌ **Errore di autenticazione**\n\n"
            "Il provider LLM ha rifiutato la chiave API. Controlla `OPENAI_API_KEY` nel file "
            "`.env` (e `OPENAI_BASE_URL` se usi un endpoint personalizzato), poi riavvia l'app."
        ),
        "timeout_error": (
            "La richiesta ha impiegato troppo tempo. Il provider LLM potrebbe essere sovraccarico. "
            "Riprova tra qualche secondo o semplifica la domanda."
        ),
        "content_filter": (
            "Spiacente, la richiesta è stata bloccata dalla policy sui contenuti del provider. "
            "Prova a riformularla. Puoi anche usare comandi più specifici come 'trova dipendenti "
            "con competenze AWS' invece di 'mostra tutti i dipendenti'."
        ),
        "max_iterations": (
            "Non sono riuscito a completare la richiesta entro il numero di passaggi consentito. "
            "Puoi riformularla o restringerla?"
        ),
        "model_overloaded": (
            "Il modello selezionato è momentaneamente sovraccarico o non disponibile. "
            "Prova di nuovo tra poco oppure scegli un altro modello (cerca un pallino verde 🟢 nel selettore)."
        ),
        "clear_success": "Conversazione azzerata. Inizia una nuova chat!",
        "summary_heading": "Riassunto della conversazione precedente",
        "compact_done": "🗜️ Conversazione compattata: {count} messaggi più vecchi riassunti. La memoria è preservata ma i token inviati restano contenuti.",
        "compact_nothing": "Non c'è ancora abbastanza cronologia da compattare.",
        "compact_error": "Non è stato possibile compattare la conversazione in questo momento.",
        "conv_default_title": "Nuova conversazione",
        "conv_not_found": "Conversazione non trovata",
        "confirm_prompt": "⚠️ Sto per **{summary}**. Confermi l'operazione?",
        "action_cancelled": "Operazione annullata. Non è stata apportata alcuna modifica.",
        "confirm_invalid": "Operazione non valida o non più disponibile.",
        "action_done": "✅ Operazione completata.",
    },
    "en": {
        "message_required": "Message is required",
        "connection_error": (
            "❌ **Connection error to the LLM provider**\n\n"
            "Possible causes:\n"
            "1. **No internet connection** - Check your network\n"
            "2. **Invalid or missing API key** - Check your .env configuration\n"
            "3. **Firewall/Proxy blocking the provider** - Check your network settings\n\n"
            "💡 **Tip**: Verify your credentials and connection, then try again.\n\n"
            "Technical details: {error_type}"
        ),
        "auth_error": (
            "❌ **Authentication error**\n\n"
            "The LLM provider rejected the API key. Check `OPENAI_API_KEY` in your "
            "`.env` (and `OPENAI_BASE_URL` if you use a custom endpoint), then "
            "restart the app."
        ),
        "timeout_error": (
            "The request took too long. The LLM provider may be overloaded. "
            "Try again in a few seconds or simplify your question."
        ),
        "content_filter": (
            "Sorry, the request was blocked by the provider's content policy. Try rephrasing it. "
            "You can also use more specific commands like 'find employees with AWS skills' instead "
            "of 'show all employees'."
        ),
        "max_iterations": (
            "I wasn't able to complete that request within the allowed number "
            "of steps. Could you rephrase or narrow it down?"
        ),
        "model_overloaded": (
            "The selected model is momentarily overloaded or unavailable. "
            "Try again shortly or pick another model (look for a green dot 🟢 in the picker)."
        ),
        "clear_success": "Conversation reset. Start a new one!",
        "summary_heading": "Summary of the earlier conversation",
        "compact_done": "🗜️ Conversation compacted: {count} older messages summarized. Memory is preserved while the tokens sent stay small.",
        "compact_nothing": "There isn't enough history to compact yet.",
        "compact_error": "Couldn't compact the conversation right now.",
        "conv_default_title": "New conversation",
        "conv_not_found": "Conversation not found",
        "confirm_prompt": "⚠️ I'm about to **{summary}**. Do you confirm this action?",
        "action_cancelled": "Action cancelled. No changes were made.",
        "confirm_invalid": "Invalid or no longer available action.",
        "action_done": "✅ Action completed.",
    },
}

# Minimal inline prompt used only if no SYSTEM_PROMPT.<lang>.md file is found.
SYSTEM_PROMPT_FALLBACK = {
    "it": "Sei un assistente HR AI. Rispondi in modo conciso e utile in italiano.",
    "en": "You are an HR AI assistant. Answer concisely and helpfully in English.",
}


def resolve_lang(requested):
    """Return a supported language code, falling back to DEFAULT_LANG."""
    requested = (requested or "").strip().lower()
    return requested if requested in SUPPORTED_LANGS else DEFAULT_LANG


def load_system_prompt(lang):
    """Load SYSTEM_PROMPT.<lang>.md, falling back to English then a minimal inline
    prompt, so a missing/renamed file never breaks /chat."""
    here = os.path.dirname(__file__)
    for fname in (f"SYSTEM_PROMPT.{lang}.md", "SYSTEM_PROMPT.en.md"):
        path = os.path.join(here, fname)
        try:
            with open(path, "r", encoding="utf-8") as f:
                logger.debug(f"📄 Loaded system prompt from {path}")
                return f.read()
        except FileNotFoundError:
            continue
        except Exception as e:
            logger.error(f"⚠️  ERROR loading system prompt {path}: {e}")
            break
    logger.warning("⚠️  WARNING: no SYSTEM_PROMPT.<lang>.md found, using inline fallback")
    return SYSTEM_PROMPT_FALLBACK.get(lang, SYSTEM_PROMPT_FALLBACK[DEFAULT_LANG])


def _summarize_action(tool_name, args, lang):
    """Human-readable one-line summary of a mutating action, for the HITL prompt."""
    it = lang == "it"
    if tool_name == "create_job_position":
        ruolo = args.get("ruolo", "?")
        return (
            f"creare una posizione aperta per il ruolo '{ruolo}'" if it
            else f"create a job position for role '{ruolo}'"
        )
    if tool_name == "enroll_employees_in_course":
        corso = args.get("id_corso", "?")
        deps = args.get("dipendenti") or []
        n = len(deps) if isinstance(deps, list) else 0
        return (
            f"iscrivere {n} dipendente/i al corso {corso}" if it
            else f"enroll {n} employee(s) in course {corso}"
        )
    if tool_name == "update_employee_availability":
        emp = args.get("id_dipendente", "?")
        disp = args.get("disponibile")
        stato = (
            ("disponibile" if disp else "non disponibile") if it
            else ("available" if disp else "unavailable")
        )
        return (
            f"aggiornare la disponibilità del dipendente {emp} a '{stato}'" if it
            else f"update employee {emp} availability to '{stato}'"
        )
    if tool_name == "create_tender":
        name = args.get("tender_name", "?")
        return f"creare la gara '{name}'" if it else f"create tender '{name}'"
    if tool_name == "submit_candidature":
        jp = args.get("id_job_position", "?")
        nome = args.get("nome_completo", "?")
        return (
            f"registrare la candidatura di {nome} per la posizione {jp}" if it
            else f"submit {nome}'s application for position {jp}"
        )
    return f"eseguire l'azione {tool_name}" if it else f"run action {tool_name}"

# CORS must specify origins explicitly when using credentials (can't use wildcard *)
CORS(
    app,
    supports_credentials=True,
    origins=["http://localhost:5000", "http://127.0.0.1:5000"],
    allow_headers=["Content-Type"],
    expose_headers=["Set-Cookie"],
)


# ── Durable client identity ──────────────────────────────────────────────────
# Resolve a stable client_id from a long-lived cookie on every request, minting
# one (set on the way out) when absent. Conversations in the chat store are scoped
# to this id, so past chats survive session-cookie expiry and server restarts.
@app.before_request
def _ensure_client_id():
    cid = request.cookies.get(CLIENT_ID_COOKIE)
    if not cid:
        cid = str(uuid.uuid4())
        g.set_client_cookie = cid  # signal after_request to persist it
    g.client_id = cid


@app.after_request
def _persist_client_id(response):
    cid = getattr(g, "set_client_cookie", None)
    if cid:
        response.set_cookie(
            CLIENT_ID_COOKIE,
            cid,
            max_age=CLIENT_ID_MAX_AGE,
            httponly=True,
            samesite="Lax",
            secure=False,  # localhost is HTTP; set True behind HTTPS in production
        )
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
        "X-Title": os.getenv("OPENROUTER_APP_NAME", "SkillMatch HR Assistant"),
    }
    _default_model = os.getenv("LLM_MODEL") or os.getenv("OPENAI_MODEL") or "openai/gpt-4o-mini"
    # OpenRouter model ids are namespaced "provider/model". This list is a
    # sensible starting point; override with LLM_MODELS for your own selection.
    _fallback_models = [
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

# Models offered in the UI picker. Override with LLM_MODELS (comma-separated) to
# expose exactly the models you want; otherwise the provider default list is used.
# The configured default model is always present and listed first.
_models_env = os.getenv("LLM_MODELS", "")
AVAILABLE_MODELS = [m.strip() for m in _models_env.split(",") if m.strip()] or list(_fallback_models)
if _default_model not in AVAILABLE_MODELS:
    AVAILABLE_MODELS.insert(0, _default_model)

DEFAULT_MODEL = _default_model
# Backwards-compatible alias still referenced in a few log lines.
deployment_name = DEFAULT_MODEL

# Live catalog: on OpenRouter we can fetch the full model list from the gateway
# and let the UI pick any of them. Enabled by default for OpenRouter unless the
# user pinned a static list via LLM_MODELS or set OPENROUTER_LIVE_MODELS=false.
def _flag(name, default):
    return os.getenv(name, default).strip().lower() in ("1", "true", "yes", "on")

LIVE_MODELS = (
    LLM_PROVIDER == "openrouter"
    and not _models_env
    and _flag("OPENROUTER_LIVE_MODELS", "true")
)
# Where to fetch the catalog from (OpenRouter; works without an API key).
_CATALOG_URL = (os.getenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1").rstrip("/") + "/models")
_CATALOG_TTL = int(os.getenv("MODEL_CATALOG_TTL", "3600"))  # seconds
_catalog_cache = {"ts": 0.0, "models": []}

logger.info(f"🧠 LLM provider: {LLM_PROVIDER} | default model: {DEFAULT_MODEL} | live catalog: {LIVE_MODELS}")
if not LIVE_MODELS:
    logger.info(f"🧠 Selectable models: {', '.join(AVAILABLE_MODELS)}")


def fetch_live_models():
    """Return the OpenRouter catalog as a list of {id, name, context_length,
    prompt_price, completion_price}, cached for _CATALOG_TTL seconds.

    Network/parse failures fall back to the last good cache, then to the static
    AVAILABLE_MODELS, so the picker is never empty.
    """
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
            models.append(
                {
                    "id": mid,
                    "name": m.get("name") or mid,
                    "context_length": m.get("context_length"),
                    "prompt_price": pricing.get("prompt"),
                    "completion_price": pricing.get("completion"),
                }
            )
        models.sort(key=lambda x: x["id"])
        if models:
            _catalog_cache["models"] = models
            _catalog_cache["ts"] = now
            logger.info(f"🧠 Fetched {len(models)} models from OpenRouter catalog")
    except Exception as e:
        logger.warning(f"⚠️  Could not fetch OpenRouter catalog: {e}")
    return _catalog_cache["models"]


def resolve_model(requested):
    """Return a valid model id: the requested one if allowed, else the default.

    - Static mode (OpenAI or pinned LLM_MODELS): only AVAILABLE_MODELS are allowed.
    - Live mode (OpenRouter catalog): any id present in the fetched catalog is
      allowed; if the catalog couldn't be loaded we accept the id optimistically
      (the provider rejects genuinely invalid ids, and that error is surfaced).

    Either way an empty/unknown request falls back to DEFAULT_MODEL, so a client
    can't bill an arbitrary expensive model that isn't on offer.
    """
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

# ── Model availability semaphore (OpenRouter live uptime + observed outcomes) ─
# Free OpenRouter models are frequently overloaded; the picker shows a green/
# amber/red dot for free models so users avoid unreachable ones. Two signals are
# combined, per model id, in a short-lived cache:
#   • live:     OpenRouter's per-model /endpoints API (status + uptime_last_5m)
#   • observed: the outcome of this app's own /chat calls (an overload/timeout
#               flips a model red instantly — the live uptime alone can read
#               "green" while the free pool is actually rate-limited).
_OPENROUTER_BASE = os.getenv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1").rstrip("/")
_MODEL_HEALTH_TTL = int(os.getenv("MODEL_HEALTH_TTL", "120"))  # seconds
_health_cache = {}  # id -> {state, uptime, latency, reason, ts, observed}


def _classify_uptime(up):
    if up >= 99:
        return "ok"
    if up >= 90:
        return "degraded"
    return "down"


def _fetch_model_health(model_id):
    """Query OpenRouter's per-model endpoints API and derive a single health
    state from the best non-deranked provider endpoint. Never raises — failures
    return an 'unknown' state so the picker degrades gracefully."""
    base = model_id.split(":", 1)[0]  # strip variant suffix (e.g. ":free")
    url = f"{_OPENROUTER_BASE}/models/{base}/endpoints"
    headers = {"Accept": "application/json"}
    if _api_key and _api_key != "MISSING_API_KEY":
        headers["Authorization"] = f"Bearer {_api_key}"  # raises rate limits
    try:
        resp = requests.get(url, timeout=8, headers=headers)
        resp.raise_for_status()
        payload = resp.json().get("data") or {}
        endpoints = payload.get("endpoints") or []
        if not endpoints:
            return {"state": "unknown", "uptime": None, "latency": None, "reason": "no endpoint data"}
        # status >= 0 means the provider endpoint is not deranked/disabled.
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
    """Record the outcome of a real /chat call; takes precedence over the live
    fetch until its TTL expires."""
    _health_cache[model_id] = {"state": state, "uptime": None, "latency": None,
                               "reason": reason, "ts": time.time(), "observed": True}


def get_model_health(ids):
    """Return {id: {state, uptime, latency, reason}} for the given ids, using the
    TTL cache and fetching only the stale/missing ones (in parallel)."""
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


# Initialize the persistent chat store (SQLite). Done at import time so it's ready
# under `python app.py` and any WSGI server alike.
chat_store.init_db()

# Initialize MCP Client
MCP_SERVER_URL = os.getenv("MCP_SERVER_URL", "http://localhost:8083")
mcp_client = MCPClient(MCP_SERVER_URL)

# Check MCP server health at startup
logger.info("🔍 Checking MCP Server health...")
if mcp_client.health_check():
    logger.info("✅ MCP Server is healthy")
    logger.info(f"📡 MCP Server URL: {MCP_SERVER_URL}")
    logger.info(f"🆔 Session ID: {mcp_client.session_id}")
else:
    logger.warning("⚠️  WARNING: MCP Server is not responding")
    logger.warning(f"   Make sure MCP server is running on {MCP_SERVER_URL}")
    logger.warning("   Run: cd mcp-server && go run . hrserver")


@app.route("/")
def index():
    """Serve the main HTML page"""
    return send_from_directory("static", "index.html")


@app.route("/health", methods=["GET"])
def health():
    """Health check endpoint for monitoring"""
    mcp_healthy = mcp_client.health_check()

    return jsonify(
        {
            "status": "healthy" if mcp_healthy else "degraded",
            "mcp_server": MCP_SERVER_URL,
            "mcp_healthy": mcp_healthy,
            "session_id": mcp_client.session_id,
        }
    ), (200 if mcp_healthy else 503)


@app.route("/<path:filename>")
def serve_static(filename):
    """Serve static files (CSS, JS, etc.)"""
    return send_from_directory("static", filename)


@app.route("/test-session", methods=["GET"])
def test_session():
    """Simple endpoint to test if sessions work at all"""
    session.permanent = True

    if "counter" not in session:
        session["counter"] = 1
        message = "New session created"
    else:
        session["counter"] += 1
        message = f"Existing session found! Visit count: {session['counter']}"

    session.modified = True

    return jsonify(
        {
            "message": message,
            "counter": session["counter"],
            "session_id": request.cookies.get("hr_session", "NO COOKIE"),
            "all_cookies": list(request.cookies.keys()),
        }
    )


# ── Persistence & compaction helpers ─────────────────────────────────────────
def _make_title(text, limit=60):
    """Derive a short conversation title from the first user message."""
    t = " ".join((text or "").split())
    return (t[:limit] + "…") if len(t) > limit else (t or "—")


def _persist_exchange(conversation_id, conv, user_message, assistant_message, model, lang):
    """Append the user+assistant turn to the durable store, set the title from the
    first user message, remember the model/lang used, and auto-compact if long."""
    first = chat_store.get_message_count(conversation_id) == 0
    chat_store.append_message(conversation_id, "user", user_message)
    chat_store.append_message(conversation_id, "assistant", assistant_message)
    if first and not (conv or {}).get("title"):
        chat_store.rename_conversation(conversation_id, _make_title(user_message))
    chat_store.set_conversation_meta(conversation_id, model=model, lang=lang)
    maybe_autocompact(conversation_id, model, lang)


def _summarize(prev_summary, folded_msgs, model, lang):
    """Ask the LLM for an updated running summary of the folded messages (plus the
    prior summary). Returns the summary text, or None on failure so the caller can
    leave the existing summary untouched."""
    parts = []
    if prev_summary:
        parts.append(f"[{MESSAGES[lang]['summary_heading']}]\n{prev_summary}\n")
    for m in folded_msgs:
        who = ("Utente" if lang == "it" else "User") if m["role"] == "user" \
            else ("Assistente" if lang == "it" else "Assistant")
        parts.append(f"{who}: {m['content']}")
    convo = "\n".join(parts)
    sys = (
        "Sei un compressore di conversazioni. Produci un riassunto conciso ma completo "
        "della conversazione tra un utente HR e un assistente AI. Conserva i fatti "
        "chiave: nomi dei dipendenti, gare/tender citati, progetti definiti, decisioni "
        "e numeri. Scrivi in italiano. Niente preamboli: restituisci solo il riassunto."
        if lang == "it" else
        "You compress conversations. Produce a concise but complete summary of the "
        "conversation between an HR user and an AI assistant. Preserve key facts: "
        "employee names, tenders mentioned, defined projects, decisions and numbers. "
        "Write in English. No preamble: return only the summary."
    )
    try:
        resp = client.chat.completions.create(
            model=model,
            messages=[
                {"role": "system", "content": sys},
                {"role": "user", "content": convo},
            ],
            timeout=OPENAI_REQUEST_TIMEOUT,
        )
        return (resp.choices[0].message.content or "").strip() or None
    except Exception as e:
        logger.warning(f"⚠️  Compaction summarization failed: {e}")
        return None


def compact_conversation(conversation_id, model, lang, conv=None, force=False):
    """Fold older messages into the conversation's running summary, keeping the most
    recent ones verbatim. Returns the number of messages folded (0 if none)."""
    conv = conv or chat_store.get_conversation(conversation_id)
    if not conv:
        return 0
    after = conv.get("summary_upto") or 0
    # Manual /compact keeps a shorter live tail so it visibly helps even on a short
    # chat; auto-compaction keeps the full recent window.
    keep = min(MAX_HISTORY_MESSAGES, 4) if force else MAX_HISTORY_MESSAGES
    folded, new_upto = chat_store.get_messages_for_compaction(
        conversation_id, keep, after_id=after
    )
    if not folded:
        return 0
    summary = _summarize(conv.get("summary") or "", folded, model, lang)
    if not summary:
        return 0
    chat_store.set_summary(conversation_id, summary, new_upto)
    logger.info(
        f"🗜️  Compacted {len(folded)} messages in {conversation_id} (summary_upto={new_upto})"
    )
    return len(folded)


def maybe_autocompact(conversation_id, model, lang):
    """Compact only when the count of not-yet-summarized messages exceeds
    COMPACT_THRESHOLD; otherwise a cheap no-op (no LLM call)."""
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
            logger.warning(f"⚠️  Auto-compaction failed: {e}")


def _fetch_context_info(mcp_session_id):
    """Build the condensed MCP context index (projects / tenders / employees) that is
    appended to the system prompt. Returns a string (possibly empty)."""
    context_parts = []
    try:
        context = mcp_client.get_session_context_by_id(mcp_session_id)

        if context and context.get("projects"):
            projects = context.get("projects", {})
            if projects:
                project_list = [
                    f"- {name}: {proj.get('description', 'N/A')}"
                    for name, proj in projects.items()
                ]
                context_parts.append(
                    "\n\n📋 IMPORTANT - Projects already defined in this session:\n"
                    + "\n".join(project_list)
                )
                context_parts.append(
                    "\n\nIf the user refers to 'this project' or 'the project', use the skills from these saved projects."
                )

        if context and context.get("last_queried_tenders"):
            tenders_list = context.get("last_queried_tenders", [])
            if tenders_list:
                context_parts.append(
                    f"\n\n🎯 TENDER REFERENCE INDEX ({len(tenders_list)} total):\n"
                )
                for idx, tender in enumerate(tenders_list[:10], 1):
                    context_parts.append(f"[TENDER {idx}] = {tender.get('tender_id', 'N/A')}\n")
                context_parts.append("\n⚠️ ORDINAL REFERENCE INSTRUCTIONS:\n")
                context_parts.append("- User says 'the third tender' → use tender_id from [TENDER 3]\n")
                context_parts.append("- ALWAYS use ID field for tool calls, NEVER index numbers\n")
                context_parts.append("- Full tender details are in conversation history (don't duplicate)\n")

        if context and context.get("last_search_results"):
            search_results = context.get("last_search_results", [])
            if search_results:
                context_parts.append(
                    f"\n\n👥 EMPLOYEE REFERENCE INDEX ({len(search_results)} total):\n"
                )
                for idx, emp in enumerate(search_results[:10], 1):
                    context_parts.append(
                        f"[EMP {idx}] {emp.get('nome', '')} {emp.get('cognome', '')} - {emp.get('ruolo', 'N/A')}\n"
                    )
                context_parts.append("\n⚠️ INSTRUCTIONS:\n")
                context_parts.append("- User asks 'details of the first one' → refer to [EMP 1] from conversation history\n")
                context_parts.append("- Full employee details already shown in previous messages\n")
                context_parts.append("- Use search_employees tool ONLY for NEW search criteria\n")
    except Exception as e:
        logger.warning(f"⚠️  Could not retrieve context: {e}")
    return "".join(context_parts)


def _classify_provider_error(openai_error, model_to_use, lang, msg):
    """Map a provider exception to (payload, status_code). Returns None for an
    unclassified error so the caller can surface a generic 500."""
    error_str = str(openai_error)
    error_type = type(openai_error).__name__

    if ("ConnectError" in error_type or "getaddrinfo failed" in error_str
            or "Connection error" in error_str):
        logger.error("🌐 LLM provider connection error")
        return ({"response": msg["connection_error"].format(error_type=error_type),
                 "function_calls": [], "mcp_enabled": True, "connection_error": True}, 503)

    if ("invalid_api_key" in error_str or "Incorrect API key" in error_str
            or "AuthenticationError" in error_type or "Error code: 401" in error_str):
        logger.error("🔑 LLM provider authentication error")
        return ({"response": msg["auth_error"], "function_calls": [],
                 "mcp_enabled": True, "auth_error": True}, 401)

    if "timeout" in error_str.lower() or "timed out" in error_str.lower():
        logger.warning("⏱️  LLM provider timeout")
        _record_observed_health(model_to_use, "down", "timeout")
        return ({"response": msg["timeout_error"], "function_calls": [],
                 "mcp_enabled": True, "timeout_error": True}, 504)

    _low = error_str.lower()
    if ("rate limit" in _low or "rate_limit" in _low or "ratelimit" in _low
            or "overloaded" in _low or "temporarily" in _low
            or "Error code: 429" in error_str or "Error code: 502" in error_str
            or "Error code: 503" in error_str or "RateLimitError" in error_type):
        logger.warning("🚦 LLM provider overloaded/rate-limited for model %s", model_to_use)
        _record_observed_health(model_to_use, "down", "errore recente")
        return ({"response": msg["model_overloaded"], "function_calls": [],
                 "mcp_enabled": True, "model_overloaded": True}, 503)

    if "content_filter" in error_str or "ResponsibleAIPolicyViolation" in error_str:
        logger.warning("⚠️  Content filter triggered")
        return ({"response": msg["content_filter"], "function_calls": [],
                 "mcp_enabled": True, "content_filter_warning": True}, 200)

    return None


def _prepare_turn(data):
    """Shared setup for a chat turn (used by the streaming /chat/stream route).
    Returns ("respond", (payload, status)) for immediate replies (validation,
    /compact) or ("turn", ctx) with everything _run_turn needs."""
    user_message = data.get("message", "")
    lang = resolve_lang(data.get("lang"))
    msg = MESSAGES[lang]
    if not user_message:
        return ("respond", ({"error": msg["message_required"]}, 400))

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
            logger.warning(f"⚠️  Manual compaction failed: {e}")
            n = -1
        text = (msg["compact_done"].format(count=n) if n > 0
                else msg["compact_nothing"] if n == 0 else msg["compact_error"])
        return ("respond", ({"response": text, "function_calls": [], "mcp_enabled": True,
                             "conversation_id": conversation_id, "compacted": max(n, 0)}, 200))

    sanitized_message = user_message
    lowered = user_message.lower()
    if any(p in lowered for p in ("show all", "show me all", "list all employees")):
        sanitized_message = re.sub(r"show me all", "list the available employees", sanitized_message, flags=re.IGNORECASE)
        sanitized_message = re.sub(r"show all", "list the available employees", sanitized_message, flags=re.IGNORECASE)

    try:
        mcp_tools = mcp_client.discover_tools()
        tools = mcp_client.convert_to_openai_tools(mcp_tools)
        mutating_tools = mcp_client.mutating_tool_names(mcp_tools)
    except Exception as e:
        logger.warning(f"⚠️  Failed to discover MCP tools: {e}")
        tools = []
        mutating_tools = set()

    context_info = _fetch_context_info(mcp_session_id)
    system_prompt_base = load_system_prompt(lang)
    date_context = f"\n\n📅 CURRENT DATE: Today is {date.today().strftime('%d/%m/%Y')}."
    summary_upto = conv.get("summary_upto") or 0
    summary_info = (f"\n\n## {msg['summary_heading']}\n{conv['summary']}" if conv.get("summary") else "")
    system_prompt = f"{system_prompt_base}{date_context}{context_info}{summary_info}"

    messages = [{"role": "system", "content": system_prompt}]
    messages.extend(chat_store.get_recent_messages(conversation_id, MAX_HISTORY_MESSAGES, after_id=summary_upto))
    messages.append({"role": "user", "content": sanitized_message})

    # Guardrail: if the user message looks like a prompt-injection attempt, append
    # a defensive reminder. The HITL gate on writes remains the real backstop.
    inj = guardrails.detect_injection(sanitized_message)
    if inj:
        logger.warning(f"🛡️  Possible prompt injection in user input: {inj}")
        messages.append({"role": "system", "content": guardrails.injection_system_note(lang)})

    return ("turn", {
        "conv": conv, "conversation_id": conversation_id, "mcp_session_id": mcp_session_id,
        "messages": messages, "tools": tools, "mutating_tools": mutating_tools,
        "model_to_use": model_to_use, "lang": lang, "msg": msg,
        "sanitized_message": sanitized_message,
    })


def _run_turn(ctx):
    """Streaming generator for one chat turn. Yields (kind, data):
      ('delta', text) | ('status', tool) | ('tools', [names]) |
      ('confirmation', payload) | ('error', (payload, status)) | ('done', payload).
    Persists the exchange (and auto-compacts) before the terminal 'done'."""
    messages = ctx["messages"]
    tools = ctx["tools"]
    mutating_tools = ctx["mutating_tools"]
    model_to_use = ctx["model_to_use"]
    lang, msg = ctx["lang"], ctx["msg"]
    conversation_id = ctx["conversation_id"]
    mcp_session_id = ctx["mcp_session_id"]
    sanitized_message = ctx["sanitized_message"]
    conv = ctx["conv"]

    function_calls_made = []
    iteration = 0
    assistant_message = ""

    while True:
        kwargs = {"model": model_to_use, "messages": messages, "stream": True}
        if tools:
            kwargs["tools"] = tools
            kwargs["tool_choice"] = "auto"

        content_buf = []
        tool_acc = {}  # index -> {"id","name","args"}
        try:
            stream = client.chat.completions.create(timeout=OPENAI_REQUEST_TIMEOUT, **kwargs)
            for chunk in stream:
                if not chunk.choices:
                    continue
                delta = chunk.choices[0].delta
                if getattr(delta, "content", None):
                    content_buf.append(delta.content)
                    yield ("delta", delta.content)
                for tc in (getattr(delta, "tool_calls", None) or []):
                    slot = tool_acc.setdefault(tc.index, {"id": "", "name": "", "args": ""})
                    if tc.id:
                        slot["id"] = tc.id
                    if tc.function and tc.function.name:
                        slot["name"] = tc.function.name
                    if tc.function and tc.function.arguments:
                        slot["args"] += tc.function.arguments
        except Exception as openai_error:
            classified = _classify_provider_error(openai_error, model_to_use, lang, msg)
            if classified is None:
                logger.error(f"❌ Unclassified LLM error: {openai_error}")
                yield ("error", ({"error": str(openai_error)}, 500))
                return
            yield ("error", classified)
            return

        if not tool_acc:
            # Final-answer turn: the content was already streamed as deltas.
            assistant_message = "".join(content_buf) or msg["max_iterations"]
            break

        # Tool-call turn.
        tool_calls = [tool_acc[i] for i in sorted(tool_acc.keys())]
        messages.append({
            "role": "assistant",
            "content": "".join(content_buf) or None,
            "tool_calls": [
                {"id": tc["id"] or f"call_{i}", "type": "function",
                 "function": {"name": tc["name"], "arguments": tc["args"] or "{}"}}
                for i, tc in enumerate(tool_calls)
            ],
        })
        yield ("tools", [tc["name"] for tc in tool_calls])

        for i, tc in enumerate(tool_calls):
            function_name = tc["name"]
            call_id = tc["id"] or f"call_{i}"
            try:
                function_args = json.loads(tc["args"] or "{}")
            except json.JSONDecodeError:
                function_args = {}
            function_args["session_id"] = mcp_session_id

            # HITL gate: mutating tools require explicit confirmation. Halt here.
            if function_name in mutating_tools:
                human_summary = _summarize_action(function_name, function_args, lang)
                logger.info(f"🛑 HITL: confirmation required for {function_name}")
                yield ("confirmation", {
                    "response": msg["confirm_prompt"].format(summary=human_summary),
                    "requires_confirmation": True,
                    "pending_action": {"tool": function_name, "arguments": function_args, "summary": human_summary},
                    "function_calls": function_calls_made,
                    "mcp_enabled": True,
                    "conversation_id": conversation_id,
                    "user_message": sanitized_message,
                    "model": model_to_use,
                })
                return

            yield ("status", function_name)
            try:
                function_response = mcp_client.execute_tool(function_name, function_args)
                function_calls_made.append({"function": function_name, "arguments": function_args, "result": function_response})
                messages.append({"tool_call_id": call_id, "role": "tool", "name": function_name,
                                 "content": guardrails.wrap_tool_output(function_name, json.dumps(function_response))})
            except Exception as e:
                logger.error(f"❌ Error executing tool {function_name}: {e}")
                function_calls_made.append({"function": function_name, "arguments": function_args, "error": str(e)})
                messages.append({"tool_call_id": call_id, "role": "tool", "name": function_name,
                                 "content": guardrails.wrap_tool_output(function_name, json.dumps({"error": str(e)}))})

        iteration += 1
        if iteration >= MAX_TOOL_CALL_ITERATIONS:
            logger.warning(f"⚠️  Reached max iterations ({MAX_TOOL_CALL_ITERATIONS})")
            assistant_message = "".join(content_buf) or msg["max_iterations"]
            break

    if LLM_PROVIDER == "openrouter":
        _record_observed_health(model_to_use, "ok", "risposta recente OK")

    _persist_exchange(conversation_id, conv, sanitized_message, assistant_message, model_to_use, lang)

    yield ("done", {
        "response": assistant_message,
        "function_calls": function_calls_made,
        "mcp_enabled": True,
        "session_id": mcp_session_id,
        "conversation_id": conversation_id,
        "model": model_to_use,
        "provider": LLM_PROVIDER,
    })


def _sse(events):
    """Serialize (kind, data) turn events as Server-Sent Events."""
    for kind, data in events:
        if kind == "error":
            body = data[0]
        elif kind == "delta":
            body = {"text": data}
        elif kind == "status":
            body = {"tool": data}
        elif kind == "tools":
            body = {"tools": data}
        else:
            body = data
        yield f"event: {kind}\ndata: {json.dumps(body, ensure_ascii=False)}\n\n"


@app.route("/chat/stream", methods=["POST"])
def chat_stream():
    """Streaming variant of /chat: emits Server-Sent Events (status/delta/tools/
    confirmation/done/error) so the UI can render the answer token-by-token.
    Falls back to a plain JSON reply for validation errors and /compact."""
    data = request.json or {}
    kind, value = _prepare_turn(data)
    if kind == "respond":
        payload, status = value
        return jsonify(payload), status
    ctx = value
    return Response(
        _sse(_run_turn(ctx)),
        mimetype="text/event-stream",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )


@app.route("/chat", methods=["POST"])
def chat():
    """Handle chat requests with MCP-based function calling"""
    try:
        logger.debug(f"🍪 Received cookies: {list(request.cookies.keys())}")

        data = request.json or {}
        user_message = data.get("message", "")

        # Resolve the UI language for this request (drives prompt + error strings).
        lang = resolve_lang(data.get("lang"))
        msg = MESSAGES[lang]

        if not user_message:
            return jsonify({"error": msg["message_required"]}), 400

        # Resolve which model to use for this request (UI picker -> allow-list).
        model_to_use = resolve_model(data.get("model"))

        # Resolve the conversation: reuse the one the client sent (if this client
        # owns it), otherwise start a fresh one. The conversation id doubles as the
        # MCP session id, so reopening a chat reuses its server-side tool context.
        conv = _owned_conversation(data.get("conversation_id"))
        if conv is None:
            conversation_id = chat_store.create_conversation(
                g.client_id, model=model_to_use, lang=lang
            )
            conv = chat_store.get_conversation(conversation_id)
            logger.debug(f"💬 Created new conversation {conversation_id}")
        else:
            conversation_id = conv["id"]
            logger.debug(f"🔄 Using conversation {conversation_id}")
        mcp_session_id = conversation_id

        logger.info(f"🧠 Using model: {model_to_use} (provider: {LLM_PROVIDER}, lang: {lang})")

        # Slash command: '/compact' folds older history into a running summary so a
        # long chat keeps its memory without growing the per-turn token cost.
        if user_message.strip().lower() == "/compact":
            try:
                n = compact_conversation(
                    conversation_id, model_to_use, lang, conv=conv, force=True
                )
            except Exception as e:
                logger.warning(f"⚠️  Manual compaction failed: {e}")
                n = -1
            text = (
                msg["compact_done"].format(count=n) if n > 0
                else msg["compact_nothing"] if n == 0
                else msg["compact_error"]
            )
            return jsonify(
                {
                    "response": text,
                    "function_calls": [],
                    "mcp_enabled": True,
                    "conversation_id": conversation_id,
                    "compacted": max(n, 0),
                }
            )

        # Sanitize broad "show everything" requests into more specific phrasing,
        # which some providers' safety filters handle more reliably. Matching and
        # replacement are case-insensitive so capitalized inputs ("Show All") are
        # rewritten too (a plain str.replace on the original casing would miss them).
        sanitized_message = user_message
        lowered = user_message.lower()
        if any(
            phrase in lowered
            for phrase in ("show all", "show me all", "list all employees")
        ):
            # Replace the longer phrase first so "show me all" is not left dangling.
            sanitized_message = re.sub(
                r"show me all", "list the available employees", sanitized_message, flags=re.IGNORECASE
            )
            sanitized_message = re.sub(
                r"show all", "list the available employees", sanitized_message, flags=re.IGNORECASE
            )
            logger.debug("📝 Sanitized user message to avoid overly broad queries")

        # DYNAMIC TOOL DISCOVERY from MCP Server
        try:
            mcp_tools = mcp_client.discover_tools()
            tools = mcp_client.convert_to_openai_tools(mcp_tools)
            mutating_tools = mcp_client.mutating_tool_names(mcp_tools)
            logger.info(
                f"📋 Using {len(tools)} tools from MCP server "
                f"({len(mutating_tools)} mutating)"
            )
        except Exception as e:
            logger.warning(f"⚠️  Failed to discover MCP tools: {e}")
            logger.warning("   Falling back to no tools")
            tools = []
            mutating_tools = set()

        # Get current context from MCP Server (using persistent session_id)
        context_parts = []  # Use list for O(n) join instead of O(n²) concatenation
        try:
            context = mcp_client.get_session_context_by_id(mcp_session_id)
            logger.debug(
                f"🔍 Context received from MCP: {json.dumps(context, indent=2) if context else 'None'}"
            )

            # Projects context
            if context and context.get("projects"):
                projects = context.get("projects", {})
                if projects:
                    project_list = [
                        f"- {name}: {proj.get('description', 'N/A')}"
                        for name, proj in projects.items()
                    ]
                    context_parts.append(
                        f"\n\n📋 IMPORTANT - Projects already defined in this session:\n"
                        + "\n".join(project_list)
                    )
                    context_parts.append(
                        "\n\nIf the user refers to 'this project' or 'the project', use the skills from these saved projects."
                    )

            # Tenders context (CONDENSED - avoid duplication with conversation history)
            if context and context.get("last_queried_tenders"):
                tenders_list = context.get("last_queried_tenders", [])
                logger.debug(f"🎯 Found {len(tenders_list)} tenders in context")
                if tenders_list:
                    # CONDENSED format: Only IDs and ordinal mapping (not full details)
                    context_parts.append(
                        f"\n\n🎯 TENDER REFERENCE INDEX ({len(tenders_list)} total):\n"
                    )
                    for idx, tender in enumerate(tenders_list[:10], 1):  # Max 10 for context
                        tender_id = tender.get("tender_id", "N/A")
                        context_parts.append(f"[TENDER {idx}] = {tender_id}\n")

                    context_parts.append("\n⚠️ ORDINAL REFERENCE INSTRUCTIONS:\n")
                    context_parts.append(
                        "- User says 'the third tender' → use tender_id from [TENDER 3]\n"
                    )
                    context_parts.append(
                        "- ALWAYS use ID field for tool calls, NEVER index numbers\n"
                    )
                    context_parts.append(
                        "- Full tender details are in conversation history (don't duplicate)\n"
                    )

            # Last search results context (CONDENSED - avoid duplication with conversation)
            if context and context.get("last_search_results"):
                search_results = context.get("last_search_results", [])
                logger.debug(f"👥 Found {len(search_results)} employees in context")
                if search_results:
                    # CONDENSED: Only names and roles (full details in conversation history)
                    context_parts.append(
                        f"\n\n👥 EMPLOYEE REFERENCE INDEX ({len(search_results)} total):\n"
                    )
                    for idx, emp in enumerate(
                        search_results[:10], 1
                    ):  # Max 10 for token efficiency
                        nome = emp.get("nome", "")
                        cognome = emp.get("cognome", "")
                        ruolo = emp.get("ruolo", "N/A")
                        context_parts.append(
                            f"[EMP {idx}] {nome} {cognome} - {ruolo}\n"
                        )

                    context_parts.append("\n⚠️ INSTRUCTIONS:\n")
                    context_parts.append(
                        "- User asks 'details of the first one' → refer to [EMP 1] from conversation history\n"
                    )
                    context_parts.append(
                        "- Full employee details already shown in previous messages\n"
                    )
                    context_parts.append(
                        "- Use search_employees tool ONLY for NEW search criteria\n"
                    )
            else:
                logger.debug("⚠️  No last_search_results in context")

        except Exception as e:
            import traceback

            logger.warning(f"⚠️  Could not retrieve context: {e}")
            logger.debug(f"   Traceback: {traceback.format_exc()}")

        context_info = "".join(
            context_parts
        )  # O(n) join instead of O(n²) concatenation

        # Load the language-specific system prompt (SYSTEM_PROMPT.<lang>.md).
        system_prompt_base = load_system_prompt(lang)

        # Build messages array with context-aware system prompt.
        # Inject today's date dynamically so the assistant has temporal awareness.
        # Use a locale-neutral numeric format so English month names don't leak
        # into a non-English prompt.
        today_str = date.today().strftime("%d/%m/%Y")
        date_context = f"\n\n📅 CURRENT DATE: Today is {today_str}."

        # If this conversation was compacted, fold the running summary into the
        # system prompt. This is the key cost lever: older turns are represented by
        # a short summary instead of being resent verbatim.
        summary_upto = conv.get("summary_upto") or 0
        summary_info = (
            f"\n\n## {msg['summary_heading']}\n{conv['summary']}"
            if conv.get("summary")
            else ""
        )
        system_prompt = f"{system_prompt_base}{date_context}{context_info}{summary_info}"

        # Build messages: system prompt, then ONLY the recent window loaded from the
        # persistent store. Everything older lives in SQLite (and, once compacted, in
        # the summary above), so the per-turn token cost stays bounded no matter how
        # long the full conversation grows.
        messages = [{"role": "system", "content": system_prompt}]
        recent = chat_store.get_recent_messages(
            conversation_id, MAX_HISTORY_MESSAGES, after_id=summary_upto
        )
        messages.extend(recent)

        # Add current user message
        messages.append({"role": "user", "content": sanitized_message})

        # Guardrail: flag/neutralize prompt-injection attempts in the user input.
        _inj = guardrails.detect_injection(sanitized_message)
        if _inj:
            logger.warning(f"🛡️  Possible prompt injection in user input: {_inj}")
            messages.append({"role": "system", "content": guardrails.injection_system_note(lang)})

        logger.info(
            f"📤 Sending {len(messages)} messages to LLM "
            f"(recent={len(recent)}, summary={'yes' if summary_info else 'no'})"
        )

        if not tools:
            # No tools available - just return AI response
            response = client.chat.completions.create(
                model=model_to_use,
                messages=messages,
            )
            assistant_message = response.choices[0].message.content or ""

            # Persist the exchange to the durable store (full history lives here).
            _persist_exchange(conversation_id, conv, sanitized_message, assistant_message, model_to_use, lang)

            return jsonify(
                {
                    "response": assistant_message,
                    "function_calls": [],
                    "mcp_enabled": False,
                    "conversation_id": conversation_id,
                }
            )

        # First API call: Ask the model to use the function
        try:
            logger.info(f"🤖 Calling LLM (first call - tool selection)...")
            response = client.chat.completions.create(
                model=model_to_use,
                messages=messages,
                tools=tools,
                tool_choice="auto",
                timeout=OPENAI_REQUEST_TIMEOUT,
            )
            logger.info(f"✅ LLM responded")
        except Exception as openai_error:
            import traceback

            # Handle provider errors (connection, timeout, content filter)
            error_str = str(openai_error)
            error_type = type(openai_error).__name__

            # Connection errors (DNS, network issues)
            if (
                "ConnectError" in error_type
                or "getaddrinfo failed" in error_str
                or "Connection error" in error_str
            ):
                logger.error("🌐 LLM provider connection error - check network/credentials")
                logger.debug(f"   Error details: {error_str}")
                return (
                    jsonify(
                        {
                            "response": msg["connection_error"].format(error_type=error_type),
                            "function_calls": [],
                            "mcp_enabled": True,
                            "connection_error": True,
                        }
                    ),
                    503,
                )

            # Authentication / invalid API key
            if (
                "invalid_api_key" in error_str
                or "Incorrect API key" in error_str
                or "AuthenticationError" in error_type
                or "Error code: 401" in error_str
            ):
                logger.error("🔑 LLM provider authentication error - check OPENAI_API_KEY")
                return (
                    jsonify(
                        {
                            "response": msg["auth_error"],
                            "function_calls": [],
                            "mcp_enabled": True,
                            "auth_error": True,
                        }
                    ),
                    401,
                )

            if "timeout" in error_str.lower() or "timed out" in error_str.lower():
                logger.warning("⏱️  LLM provider timeout - request took too long")
                # A timeout is a strong "this model is slow/overloaded" signal:
                # flag it red in the picker so the user can switch away.
                _record_observed_health(model_to_use, "down", "timeout")
                return (
                    jsonify(
                        {
                            "response": msg["timeout_error"],
                            "function_calls": [],
                            "mcp_enabled": True,
                            "timeout_error": True,
                        }
                    ),
                    504,
                )

            # Rate limit / overloaded / temporarily unavailable (common on free
            # OpenRouter models). Flag the model red in the picker and surface a
            # clear, localized message instead of a generic 500.
            _low = error_str.lower()
            if (
                "rate limit" in _low
                or "rate_limit" in _low
                or "ratelimit" in _low
                or "overloaded" in _low
                or "temporarily" in _low
                or "Error code: 429" in error_str
                or "Error code: 502" in error_str
                or "Error code: 503" in error_str
                or "RateLimitError" in error_type
            ):
                logger.warning("🚦 LLM provider overloaded/rate-limited for model %s", model_to_use)
                _record_observed_health(model_to_use, "down", "errore recente")
                return (
                    jsonify(
                        {
                            "response": msg["model_overloaded"],
                            "function_calls": [],
                            "mcp_enabled": True,
                            "model_overloaded": True,
                        }
                    ),
                    503,
                )

            if (
                "content_filter" in error_str
                or "ResponsibleAIPolicyViolation" in error_str
            ):
                logger.warning("⚠️  Content filter triggered (possible false positive)")
                return jsonify(
                    {
                        "response": msg["content_filter"],
                        "function_calls": [],
                        "mcp_enabled": True,
                        "content_filter_warning": True,
                    }
                )
            else:
                # Re-raise if it's a different error
                raise

        response_message = response.choices[0].message
        messages.append(response_message)

        # Handle function calls via MCP (with multi-round support)
        function_calls_made = []
        iteration = 0

        while response_message.tool_calls and iteration < MAX_TOOL_CALL_ITERATIONS:
            iteration += 1
            logger.info(
                f"🔄 Tool execution round {iteration}/{MAX_TOOL_CALL_ITERATIONS}"
            )

            for tool_call in response_message.tool_calls:
                function_name = tool_call.function.name
                function_args = json.loads(tool_call.function.arguments)

                # Inject session_id into tool arguments
                function_args["session_id"] = mcp_session_id

                logger.info(f"🔧 MCP Tool called: {function_name}")
                logger.debug(f"   Arguments: {function_args}")

                # HITL gate: a mutating tool must be explicitly confirmed by the
                # user before it runs. Halt the turn (executing nothing further,
                # persisting nothing yet) and return the captured pending action;
                # the frontend renders a confirm/cancel card wired to /chat/confirm,
                # which re-executes these exact arguments deterministically.
                if function_name in mutating_tools:
                    human_summary = _summarize_action(function_name, function_args, lang)
                    logger.info(f"🛑 HITL: confirmation required for {function_name}")
                    return jsonify(
                        {
                            "response": msg["confirm_prompt"].format(summary=human_summary),
                            "requires_confirmation": True,
                            "pending_action": {
                                "tool": function_name,
                                "arguments": function_args,
                                "summary": human_summary,
                            },
                            "function_calls": function_calls_made,
                            "mcp_enabled": True,
                            "conversation_id": conversation_id,
                            "user_message": sanitized_message,
                            "model": model_to_use,
                        }
                    )

                # Execute tool via MCP Server
                try:
                    function_response = mcp_client.execute_tool(
                        function_name, function_args
                    )
                    function_response_str = json.dumps(function_response)

                    function_calls_made.append(
                        {
                            "function": function_name,
                            "arguments": function_args,
                            "result": function_response,
                        }
                    )

                    messages.append(
                        {
                            "tool_call_id": tool_call.id,
                            "role": "tool",
                            "name": function_name,
                            "content": guardrails.wrap_tool_output(function_name, function_response_str),
                        }
                    )
                except Exception as e:
                    error_msg = f"Error executing tool {function_name}: {str(e)}"
                    logger.error(f"❌ {error_msg}")

                    function_calls_made.append(
                        {
                            "function": function_name,
                            "arguments": function_args,
                            "error": str(e),
                        }
                    )

                    messages.append(
                        {
                            "tool_call_id": tool_call.id,
                            "role": "tool",
                            "name": function_name,
                            "content": guardrails.wrap_tool_output(function_name, json.dumps({"error": str(e)})),
                        }
                    )

            # After executing all tool calls, check if AI wants to call more tools
            logger.info(
                f"🤖 Calling LLM (round {iteration + 1} - checking for more tool calls)..."
            )
            response = client.chat.completions.create(
                model=model_to_use,
                messages=messages,
                tools=tools,
                tool_choice="auto",
                timeout=OPENAI_REQUEST_TIMEOUT,
            )
            response_message = response.choices[0].message
            messages.append(response_message)

            if not response_message.tool_calls:
                logger.info(f"✅ No more tool calls needed - AI ready to respond")
                break

        if iteration >= MAX_TOOL_CALL_ITERATIONS:
            logger.warning(
                f"⚠️  Reached maximum iteration limit ({MAX_TOOL_CALL_ITERATIONS})"
            )

        # Final response: Extract the AI's answer from the last response
        logger.info(f"✅ LLM completed all tool calls")

        # The model answered successfully → reflect it as healthy in the picker.
        if LLM_PROVIDER == "openrouter":
            _record_observed_health(model_to_use, "ok", "risposta recente OK")

        # content is None when the model ends on a tool-call turn (e.g. the loop
        # hit MAX_TOOL_CALL_ITERATIONS); coerce to a string so len()/history and
        # the JSON response stay valid.
        assistant_message = response_message.content or ""
        if not assistant_message:
            assistant_message = msg["max_iterations"]
        logger.debug(f"📝 Assistant response length: {len(assistant_message)} chars")

        # Persist the full exchange to the durable store, then auto-compact if the
        # conversation has grown past the threshold (keeps token cost flat).
        _persist_exchange(conversation_id, conv, sanitized_message, assistant_message, model_to_use, lang)

        # Create response with make_response to ensure cookies are set
        response_data = {
            "response": assistant_message,
            "function_calls": function_calls_made,
            "mcp_enabled": True,
            "session_id": mcp_session_id,
            "conversation_id": conversation_id,
            "model": model_to_use,
            "provider": LLM_PROVIDER,
        }
        response = make_response(jsonify(response_data))

        return response

    except Exception as e:
        import traceback

        error_details = traceback.format_exc()
        logger.error(f"❌ Error in /chat endpoint:")
        logger.error(f"   Error: {str(e)}")
        logger.debug(f"   Traceback:\n{error_details}")
        return (
            jsonify(
                {
                    "error": str(e),
                    "details": "Check Flask terminal for full error trace",
                }
            ),
            500,
        )


@app.route("/chat/confirm", methods=["POST"])
def chat_confirm():
    """Execute (or cancel) a write action previously gated by the HITL flow.

    The frontend calls this when the user confirms or cancels a pending mutating
    action surfaced by /chat. On confirm we run the captured tool with its exact
    arguments, then make one LLM call to phrase the outcome; on cancel we record a
    no-op. Either way the exchange is persisted so chat history stays coherent.
    """
    try:
        data = request.json or {}
        lang = resolve_lang(data.get("lang"))
        msg = MESSAGES[lang]
        model_to_use = resolve_model(data.get("model"))

        conv = _owned_conversation(data.get("conversation_id"))
        if conv is None:
            return jsonify({"error": msg["conv_not_found"]}), 404
        conversation_id = conv["id"]

        action = data.get("action") or {}
        tool_name = action.get("tool")
        arguments = dict(action.get("arguments") or {})
        user_message = data.get("user_message", "") or ""
        confirmed = bool(data.get("confirmed", False))

        # Cancellation: record a no-op exchange and return.
        if not confirmed:
            text = msg["action_cancelled"]
            if user_message:
                _persist_exchange(
                    conversation_id, conv, user_message, text, model_to_use, lang
                )
            return jsonify(
                {
                    "response": text,
                    "function_calls": [],
                    "mcp_enabled": True,
                    "conversation_id": conversation_id,
                    "cancelled": True,
                }
            )

        # Defense in depth: only allow tools the server actually marks as mutating.
        try:
            mcp_tools = mcp_client.discover_tools()
            mutating = mcp_client.mutating_tool_names(mcp_tools)
        except Exception:
            mutating = set()
        if not tool_name or tool_name not in mutating:
            return jsonify({"error": msg["confirm_invalid"]}), 400

        # Execute the confirmed action with its exact captured arguments.
        arguments["session_id"] = conversation_id
        tool_error = None
        try:
            result = mcp_client.execute_tool(tool_name, arguments)
        except Exception as e:
            logger.error(f"❌ Confirmed action {tool_name} failed: {e}")
            result = {"error": str(e)}
            tool_error = str(e)

        # Phrase the outcome with one LLM call, reconstructing a minimal context
        # (system prompt + recent history + the executed tool exchange).
        system_prompt_base = load_system_prompt(lang)
        today_str = date.today().strftime("%d/%m/%Y")
        summary_upto = conv.get("summary_upto") or 0
        summary_info = (
            f"\n\n## {msg['summary_heading']}\n{conv['summary']}"
            if conv.get("summary")
            else ""
        )
        system_prompt = (
            f"{system_prompt_base}\n\n📅 CURRENT DATE: Today is {today_str}.{summary_info}"
        )

        messages = [{"role": "system", "content": system_prompt}]
        messages.extend(
            chat_store.get_recent_messages(
                conversation_id, MAX_HISTORY_MESSAGES, after_id=summary_upto
            )
        )
        if user_message:
            messages.append({"role": "user", "content": user_message})
        tool_call_id = "confirmed_action"
        messages.append(
            {
                "role": "assistant",
                "content": None,
                "tool_calls": [
                    {
                        "id": tool_call_id,
                        "type": "function",
                        "function": {
                            "name": tool_name,
                            "arguments": json.dumps(arguments),
                        },
                    }
                ],
            }
        )
        messages.append(
            {
                "role": "tool",
                "tool_call_id": tool_call_id,
                "name": tool_name,
                "content": guardrails.wrap_tool_output(tool_name, json.dumps(result)),
            }
        )

        assistant_message = ""
        try:
            resp = client.chat.completions.create(
                model=model_to_use, messages=messages, timeout=OPENAI_REQUEST_TIMEOUT
            )
            assistant_message = resp.choices[0].message.content or ""
        except Exception as e:
            logger.warning(f"⚠️  Confirm phrasing call failed: {e}")
        if not assistant_message:
            # Fall back to a templated outcome so the user always gets feedback.
            if tool_error:
                assistant_message = f"❌ {tool_error}"
            else:
                detail = result.get("message") if isinstance(result, dict) else None
                assistant_message = f"{msg['action_done']} {detail or ''}".strip()

        # Persist the real exchange (user intent -> outcome).
        if user_message:
            _persist_exchange(
                conversation_id, conv, user_message, assistant_message, model_to_use, lang
            )

        return jsonify(
            {
                "response": assistant_message,
                "function_calls": [
                    {"function": tool_name, "arguments": arguments, "result": result}
                ],
                "mcp_enabled": True,
                "conversation_id": conversation_id,
                "model": model_to_use,
                "provider": LLM_PROVIDER,
                "confirmed": True,
            }
        )
    except Exception as e:
        import traceback

        logger.error(f"❌ Error in /chat/confirm: {e}")
        logger.debug(traceback.format_exc())
        return jsonify({"error": str(e)}), 500


@app.route("/models", methods=["GET"])
def list_models():
    """Expose the configured LLM provider, default model, and selectable models.

    In live mode (OpenRouter) the full gateway catalog is returned (cached);
    otherwise the static AVAILABLE_MODELS list is returned. Models are always a
    list of objects so the frontend can render names/pricing uniformly.
    """
    if LIVE_MODELS:
        catalog = fetch_live_models()
        models = catalog or [{"id": m, "name": m} for m in AVAILABLE_MODELS]
    else:
        models = [{"id": m, "name": m} for m in AVAILABLE_MODELS]

    return jsonify(
        {
            "provider": LLM_PROVIDER,
            "default": DEFAULT_MODEL,
            "live": LIVE_MODELS,
            "count": len(models),
            "models": models,
        }
    )


@app.route("/model_health", methods=["POST"])
def model_health():
    """Return availability {id: {state, uptime, latency, reason}} for the given
    model ids. The picker calls this lazily for the *free* models it shows.

    State source is OpenRouter-specific (live uptime + observed /chat outcomes),
    so for any other provider every id is reported as 'unknown'.
    """
    ids = (request.get_json(silent=True) or {}).get("ids", []) or []
    ids = [str(i) for i in ids if i][:60]  # cap to avoid abuse
    if LLM_PROVIDER != "openrouter":
        return jsonify({mid: {"state": "unknown", "reason": "provider non OpenRouter"} for mid in ids})
    return jsonify(get_model_health(ids))


@app.route("/mcp/status", methods=["GET"])
def mcp_status():
    """Get MCP server status and available tools"""
    is_healthy = mcp_client.health_check()

    tools = []
    if is_healthy:
        try:
            mcp_tools = mcp_client.discover_tools()
            tools = [
                {"name": t.get("name"), "description": t.get("description")}
                for t in mcp_tools
            ]
        except Exception:
            tools = []

    return jsonify(
        {
            "mcp_server": MCP_SERVER_URL,
            "healthy": is_healthy,
            "session_id": mcp_client.session_id,
            "tools": tools,
            "tools_count": len(tools),
        }
    )


@app.route("/mcp/context", methods=["GET"])
def mcp_context():
    """Get the MCP tool-context for a conversation.

    Tool calls write context keyed by the conversation id (which doubles as the MCP
    session id), so pass ?conversation_id=...; only the current client's own
    conversations are accepted.
    """
    conv = _owned_conversation(request.args.get("conversation_id"))
    if not conv:
        return jsonify({"error": "No such conversation", "conversation_id": None}), 200
    context = mcp_client.get_session_context_by_id(conv["id"])
    return jsonify(context)


# ── Persistent multi-conversation history ────────────────────────────────────
@app.route("/conversations", methods=["GET"])
def conversations_list():
    """List the current client's conversations, most recently updated first."""
    return jsonify({"conversations": chat_store.list_conversations(g.client_id)})


@app.route("/conversations", methods=["POST"])
def conversations_create():
    """Create a new empty conversation owned by the current client."""
    data = request.get_json(silent=True) or {}
    lang = resolve_lang(data.get("lang"))
    model = resolve_model(data.get("model"))
    conv_id = chat_store.create_conversation(g.client_id, model=model, lang=lang)
    logger.info(f"🆕 Created conversation {conv_id} for client {g.client_id[:8]}…")
    return jsonify({"id": conv_id, "title": None, "message_count": 0}), 201


@app.route("/conversations/<conv_id>/messages", methods=["GET"])
def conversations_messages(conv_id):
    """Return all messages of a conversation, to repopulate the chat UI."""
    conv = _owned_conversation(conv_id)
    if not conv:
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    return jsonify(
        {
            "id": conv_id,
            "title": conv.get("title"),
            "model": conv.get("model"),
            "lang": conv.get("lang"),
            "messages": chat_store.get_messages(conv_id),
        }
    )


@app.route("/conversations/<conv_id>", methods=["PATCH"])
def conversations_rename(conv_id):
    """Rename a conversation."""
    if not _owned_conversation(conv_id):
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    title = ((request.get_json(silent=True) or {}).get("title") or "").strip()
    if not title:
        return jsonify({"error": "title required"}), 400
    chat_store.rename_conversation(conv_id, title[:120])
    return jsonify({"success": True, "id": conv_id, "title": title[:120]})


@app.route("/conversations/<conv_id>", methods=["DELETE"])
def conversations_delete(conv_id):
    """Delete a conversation and its messages. The MCP server's in-memory
    tool-context for this id is left to self-evict (it has no delete endpoint and
    expires on its own idle TTL)."""
    if not _owned_conversation(conv_id):
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    chat_store.delete_conversation(conv_id)
    logger.info(f"🗑️  Deleted conversation {conv_id}")
    return jsonify({"success": True, "id": conv_id})


@app.route("/conversations/<conv_id>/compact", methods=["POST"])
def conversations_compact(conv_id):
    """Manually fold a conversation's older turns into its running summary."""
    conv = _owned_conversation(conv_id)
    if not conv:
        return jsonify({"error": MESSAGES[DEFAULT_LANG]["conv_not_found"]}), 404
    data = request.get_json(silent=True) or {}
    lang = resolve_lang(data.get("lang") or conv.get("lang"))
    model = resolve_model(data.get("model") or conv.get("model"))
    n = compact_conversation(conv_id, model, lang, conv=conv, force=True)
    return jsonify({"success": n > 0, "compacted": n})


@app.route("/clear", methods=["POST"])
def clear_conversation():
    """Deprecated: history is now persistent and per-conversation. The UI starts a
    fresh chat via POST /conversations instead. Kept as a harmless no-op so older
    clients/tests don't break."""
    lang = resolve_lang((request.get_json(silent=True) or {}).get("lang"))
    return jsonify(
        {"success": True, "message": MESSAGES[lang]["clear_success"], "cleared_messages": 0}
    )


if __name__ == "__main__":
    # Check if API key is set
    if not os.getenv("OPENAI_API_KEY"):
        logger.warning("⚠️  WARNING: OPENAI_API_KEY not set!")
        logger.warning("Please create a .env file with your API key")

    # Bind to localhost by default; only expose on all interfaces (0.0.0.0) when
    # explicitly opted in via FLASK_HOST, since the signed session cookie would
    # otherwise be reachable network-wide.
    host = os.getenv("FLASK_HOST", "127.0.0.1")
    port = int(os.getenv("FLASK_PORT", "5000"))
    logger.info("🚀 Starting Flask server...")
    logger.info(f"📍 Open http://{'localhost' if host == '127.0.0.1' else host}:{port} in your browser")
    app.run(debug=False, host=host, port=port)
