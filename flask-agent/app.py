import os
import json
import logging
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
app.secret_key = os.getenv(
    "FLASK_SECRET_KEY", "dev-secret-key-change-in-production"
)  # For session management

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

# Initialize the LLM client (provider-agnostic, OpenAI-compatible).
# Leave OPENAI_BASE_URL unset to use the default OpenAI endpoint, or point it to
# any OpenAI-compatible gateway (Azure OpenAI, a local server, etc.).
client = OpenAI(
    base_url=os.getenv("OPENAI_BASE_URL") or None,
    # Fall back to a placeholder so the app can still boot and serve the UI/health
    # endpoints when no key is configured; chat requests then surface a clear error
    # instead of crashing the whole server at import time.
    api_key=os.getenv("OPENAI_API_KEY") or "MISSING_API_KEY",
)

deployment_name = os.getenv("OPENAI_MODEL", "gpt-4o-mini")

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

        # Sanitize broad "show everything" requests into more specific phrasing,
        # which some providers' safety filters handle more reliably.
        sanitized_message = user_message
        if any(
            phrase in user_message.lower()
            for phrase in [
                "show all",
                "show me all",
                "list all employees",
            ]
        ):
            sanitized_message = user_message.replace(
                "show all", "list the available employees"
            )
            sanitized_message = sanitized_message.replace(
                "show me all", "list the available employees"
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
                model=deployment_name,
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
                model=deployment_name,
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
                model=deployment_name,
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

        assistant_message = response_message.content
        logger.debug(f"📝 Assistant response length: {len(assistant_message)} chars")

        # Save conversation to history
        conversation_history.append({"role": "user", "content": sanitized_message})
        conversation_history.append({"role": "assistant", "content": assistant_message})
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
    """Get current MCP session context"""
    context = mcp_client.get_session_context()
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

    logger.info("🚀 Starting Flask server...")
    logger.info("📍 Open http://localhost:5000 in your browser")
    app.run(debug=False, host="0.0.0.0", port=5000)
