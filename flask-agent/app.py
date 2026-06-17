import os
import re
import json
import time
import logging
import requests
from datetime import timedelta, date
from flask import Flask, request, jsonify, send_from_directory, session, make_response
from flask_cors import CORS
from openai import OpenAI
from dotenv import load_dotenv
from mcp_client import MCPClient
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
MAX_HISTORY_MESSAGES = (
    20  # Keep last N messages (10 user+assistant pairs) to stay under token limits
)

# CORS must specify origins explicitly when using credentials (can't use wildcard *)
CORS(
    app,
    supports_credentials=True,
    origins=["http://localhost:5000", "http://127.0.0.1:5000"],
    allow_headers=["Content-Type"],
    expose_headers=["Set-Cookie"],
)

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


@app.route("/chat", methods=["POST"])
def chat():
    """Handle chat requests with MCP-based function calling"""
    try:
        # Debug: Log incoming cookies
        cookies = request.cookies
        logger.debug(f"🍪 Received cookies: {list(cookies.keys())}")

        # Mark session as permanent (required for cookie persistence)
        session.permanent = True

        # Get or create persistent session_id for this user
        if "mcp_session_id" not in session:
            session["mcp_session_id"] = str(uuid.uuid4())
            logger.debug(f"🆔 Created new MCP session: {session['mcp_session_id']}")
            logger.debug(f"   Session object before save: {dict(session)}")
        else:
            logger.debug(f"🔄 Using existing MCP session: {session['mcp_session_id']}")
            logger.debug(f"   Session object: {dict(session)}")

        mcp_session_id = session["mcp_session_id"]

        # Initialize conversation history in Flask session
        if "conversation_history" not in session:
            session["conversation_history"] = []
            logger.debug(f"💬 Created new conversation history")

        conversation_history = session["conversation_history"]
        logger.debug(
            f"💬 Conversation has {len(conversation_history)} previous messages"
        )

        data = request.json
        user_message = data.get("message", "")

        if not user_message:
            return jsonify({"error": "Message is required"}), 400

        # Resolve which model to use for this request (UI picker -> allow-list).
        model_to_use = resolve_model(data.get("model"))
        logger.info(f"🧠 Using model: {model_to_use} (provider: {LLM_PROVIDER})")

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
            logger.info(f"📋 Using {len(tools)} tools from MCP server")
        except Exception as e:
            logger.warning(f"⚠️  Failed to discover MCP tools: {e}")
            logger.warning("   Falling back to no tools")
            tools = []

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

        # Load system prompt from file
        system_prompt_file = os.path.join(os.path.dirname(__file__), "SYSTEM_PROMPT.md")
        try:
            with open(system_prompt_file, "r", encoding="utf-8") as f:
                system_prompt_base = f.read()
            logger.debug(f"📄 Loaded system prompt from {system_prompt_file}")
        except FileNotFoundError:
            logger.warning(f"⚠️  WARNING: SYSTEM_PROMPT.md not found, using fallback")
            system_prompt_base = "You are an HR AI assistant. Answer concisely and helpfully in English."
        except Exception as e:
            logger.error(f"⚠️  ERROR loading system prompt: {e}")
            system_prompt_base = "You are an HR AI assistant. Answer concisely and helpfully in English."

        # Build messages array with context-aware system prompt.
        # Inject today's date dynamically so the assistant has temporal awareness.
        today_str = date.today().strftime("%B %d, %Y")
        date_context = f"\n\n📅 CURRENT DATE: Today is {today_str}."
        system_prompt = f"""{system_prompt_base}{date_context}{context_info}"""

        # Build messages with conversation history
        messages = [{"role": "system", "content": system_prompt}]

        # Add conversation history (last N messages to stay within token limits)
        # MCP context (last_queried_tenders, last_search_results) is SEPARATE and UNLIMITED
        for msg in conversation_history[-MAX_HISTORY_MESSAGES:]:
            messages.append(msg)

        # Add current user message
        messages.append({"role": "user", "content": sanitized_message})

        if not tools:
            # No tools available - just return AI response
            response = client.chat.completions.create(
                model=model_to_use,
                messages=messages,
            )
            assistant_message = response.choices[0].message.content

            # Save conversation to history
            conversation_history.append({"role": "user", "content": sanitized_message})
            conversation_history.append(
                {"role": "assistant", "content": assistant_message}
            )
            session["conversation_history"] = conversation_history
            logger.debug(
                f"💾 Saved exchange to history (no tools, now {len(conversation_history)} messages)"
            )

            return jsonify(
                {
                    "response": assistant_message,
                    "function_calls": [],
                    "mcp_enabled": False,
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
                            "response": "❌ **Connection error to the LLM provider**\n\n"
                            "Possible causes:\n"
                            "1. **No internet connection** - Check your network\n"
                            "2. **Invalid or missing API key** - Check your .env configuration\n"
                            "3. **Firewall/Proxy blocking the provider** - Check your network settings\n\n"
                            "💡 **Tip**: Verify your credentials and connection, then try again.\n\n"
                            f"Technical details: {error_type}",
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
                            "response": "❌ **Authentication error**\n\n"
                            "The LLM provider rejected the API key. Check `OPENAI_API_KEY` in your "
                            "`.env` (and `OPENAI_BASE_URL` if you use a custom endpoint), then "
                            "restart the app.",
                            "function_calls": [],
                            "mcp_enabled": True,
                            "auth_error": True,
                        }
                    ),
                    401,
                )

            if "timeout" in error_str.lower() or "timed out" in error_str.lower():
                logger.warning("⏱️  LLM provider timeout - request took too long")
                return (
                    jsonify(
                        {
                            "response": "The request took too long. The LLM provider may be overloaded. Try again in a few seconds or simplify your question.",
                            "function_calls": [],
                            "mcp_enabled": True,
                            "timeout_error": True,
                        }
                    ),
                    504,
                )

            if (
                "content_filter" in error_str
                or "ResponsibleAIPolicyViolation" in error_str
            ):
                logger.warning("⚠️  Content filter triggered (possible false positive)")
                return jsonify(
                    {
                        "response": "Sorry, the request was blocked by the provider's content policy. Try rephrasing it. You can also use more specific commands like 'find employees with AWS skills' instead of 'show all employees'.",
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
                            "content": function_response_str,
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
                            "content": json.dumps({"error": str(e)}),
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

        # content is None when the model ends on a tool-call turn (e.g. the loop
        # hit MAX_TOOL_CALL_ITERATIONS); coerce to a string so len()/history and
        # the JSON response stay valid.
        assistant_message = response_message.content or ""
        if not assistant_message:
            assistant_message = (
                "I wasn't able to complete that request within the allowed number "
                "of steps. Could you rephrase or narrow it down?"
            )
        logger.debug(f"📝 Assistant response length: {len(assistant_message)} chars")

        # Save conversation to history, keeping only the most recent messages so the
        # client-side session cookie does not grow unbounded (and silently break
        # once it exceeds the ~4KB browser limit).
        conversation_history.append({"role": "user", "content": sanitized_message})
        conversation_history.append({"role": "assistant", "content": assistant_message})
        conversation_history = conversation_history[-MAX_HISTORY_MESSAGES:]
        session["conversation_history"] = conversation_history
        logger.debug(
            f"💾 Saved exchange to history (now {len(conversation_history)} messages total)"
        )

        # Create response with make_response to ensure session cookie is set
        response_data = {
            "response": assistant_message,
            "function_calls": function_calls_made,
            "mcp_enabled": True,
            "session_id": mcp_session_id,
            "model": model_to_use,
            "provider": LLM_PROVIDER,
        }
        response = make_response(jsonify(response_data))

        # Debug: Verify session was saved
        logger.debug(
            f"🔒 Session state at response time: mcp_session_id={session.get('mcp_session_id')}, history_len={len(session.get('conversation_history', []))}"
        )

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
    """Get the MCP context for THIS user's session.

    Tool calls write context keyed by session['mcp_session_id'] (set per browser
    session), so we must query that id — not the MCPClient's own internal uuid,
    which no tool call ever uses.
    """
    user_session_id = session.get("mcp_session_id")
    if not user_session_id:
        return jsonify({"error": "No active session yet", "session_id": None}), 200
    context = mcp_client.get_session_context_by_id(user_session_id)
    return jsonify(context)


@app.route("/clear", methods=["POST"])
def clear_conversation():
    """Clear conversation history and start fresh session"""
    try:
        # Clear Flask session
        old_session_id = session.get("mcp_session_id", "none")
        old_history_len = len(session.get("conversation_history", []))

        session.pop("conversation_history", None)
        session.pop("mcp_session_id", None)

        logger.info(f"🗑️  Cleared session {old_session_id} ({old_history_len} messages)")

        return jsonify(
            {
                "success": True,
                "message": "Conversation reset. Start a new one!",
                "cleared_messages": old_history_len,
            }
        )
    except Exception as e:
        logger.error(f"❌ Error clearing session: {str(e)}")
        return jsonify({"success": False, "error": str(e)}), 500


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
