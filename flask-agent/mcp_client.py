"""
MCP Client — HTTP client for the Crewline Go tool server.

The Go server speaks a small HTTP-JSON protocol (not the raw MCP wire format):
- Tool discovery (GET /list_tools) — cached for ``tools_cache_ttl`` seconds.
- Tool execution (POST /execute_tool) — authenticated with ``X-Agent-Token``
  when MCP_SHARED_TOKEN is configured, so nothing can bypass the Flask HITL gate.
- Session context (GET /context?session_id=...).

Errors are raised as :class:`MCPError` carrying a ``code`` from the shared
contract (validation_error | not_found | upstream_error | unauthorized |
unknown_tool | internal) plus two client-side codes: ``unavailable`` (network)
and ``bad_response`` (unparsable body).
"""

import time
import json
import logging
import threading
from typing import Dict, List, Any, Optional
import uuid
from urllib.parse import urlparse

import requests

logger = logging.getLogger(__name__)

SERVER_ERROR_CODES = {
    "validation_error", "not_found", "upstream_error", "unauthorized",
    "unknown_tool", "internal",
}


class MCPError(Exception):
    """A tool-server failure with a machine-readable ``code``."""

    def __init__(self, code: str, message: str, status: Optional[int] = None):
        super().__init__(message)
        self.code = code or "internal"
        self.message = message
        self.status = status

    def __str__(self):
        return self.message


class MCPClient:
    """Client for communicating with the Go tool server."""

    def __init__(self, mcp_url: str = "http://localhost:8083", timeout: int = 10,
                 shared_token: Optional[str] = None, tools_cache_ttl: int = 60):
        self.mcp_url = mcp_url.rstrip("/")
        self.timeout = timeout
        self.shared_token = (shared_token or "").strip() or None
        self.tools_cache_ttl = max(0, int(tools_cache_ttl))
        # Process-wide id reported by /health and /mcp/status. Tool calls key
        # their context on the conversation id instead (see app.py).
        self.session_id = str(uuid.uuid4())
        self.session = requests.Session()
        self._tools_cache: Dict[str, Any] = {"ts": 0.0, "tools": None}
        self._tools_lock = threading.Lock()

        # Avoid corporate proxy loops when talking to a localhost server.
        parsed_url = urlparse(self.mcp_url)
        hostname = parsed_url.hostname or ""
        if hostname in ("localhost", "::1") or hostname.startswith("127."):
            self.session.trust_env = False  # Ignore HTTP(S)_PROXY env vars
            self.session.proxies = {}

    def _auth_headers(self) -> Dict[str, str]:
        """Shared-secret header for the endpoints the tool server protects
        (``/execute_tool`` and ``/context``). Empty when no token is configured."""
        return {"X-Agent-Token": self.shared_token} if self.shared_token else {}

    # ── Health ───────────────────────────────────────────────────────────────
    def health_check(self) -> bool:
        """True if the tool server answers GET /health with 200."""
        try:
            response = self.session.get(
                f"{self.mcp_url}/health", timeout=self.timeout, allow_redirects=False,
            )
            return response.status_code == 200
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ MCP Server health check failed: {e}")
            return False

    # ── Discovery ────────────────────────────────────────────────────────────
    def discover_tools(self, force: bool = False) -> List[Dict[str, Any]]:
        """Return the tool definitions from GET /list_tools, cached for
        ``tools_cache_ttl`` seconds (``force=True`` bypasses the cache).

        Raises:
            MCPError(code='unavailable' | 'bad_response') if discovery fails and
            there is no cached copy to fall back on.
        """
        now = time.time()
        with self._tools_lock:
            cached = self._tools_cache["tools"]
            if (not force and cached is not None
                    and now - self._tools_cache["ts"] < self.tools_cache_ttl):
                return cached
        try:
            response = self.session.get(
                f"{self.mcp_url}/list_tools", timeout=self.timeout, allow_redirects=False,
            )
            response.raise_for_status()
            tools = response.json().get("tools", []) or []
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ Tool discovery failed: {e}")
            if cached is not None:
                return cached  # stale but usable
            raise MCPError("unavailable", f"tool server unreachable: {e}") from e
        except ValueError as e:
            if cached is not None:
                return cached
            raise MCPError("bad_response", "tool server returned a non-JSON tool list") from e
        with self._tools_lock:
            self._tools_cache = {"ts": now, "tools": tools}
        logger.info(f"✅ Discovered {len(tools)} tools from MCP server")
        return tools

    def invalidate_tools_cache(self):
        with self._tools_lock:
            self._tools_cache = {"ts": 0.0, "tools": None}

    # ── Execution ────────────────────────────────────────────────────────────
    def execute_tool(self, tool_name: str, parameters: Dict[str, Any],
                     idempotency_key: Optional[str] = None) -> Any:
        """Execute a tool on the server and return its ``result``.

        ``parameters`` is not mutated. ``session_id`` defaults to the client's
        process-wide id when the caller didn't set one (app.py always does).
        ``idempotency_key`` (mutating tools) is sent as ``params.idempotency_key``;
        the Go server forwards it to staffing-api as the ``Idempotency-Key`` header.

        Raises:
            MCPError with the server's ``code`` (or 'unavailable'/'bad_response').
        """
        params = dict(parameters or {})
        params.setdefault("session_id", self.session_id)
        if idempotency_key:
            params["idempotency_key"] = idempotency_key
        payload = {"tool": tool_name, "params": params}
        headers = {"Content-Type": "application/json", **self._auth_headers()}

        try:
            response = self.session.post(
                f"{self.mcp_url}/execute_tool", json=payload, headers=headers,
                timeout=self.timeout, allow_redirects=False,
            )
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ Tool execution request failed: {e}")
            raise MCPError("unavailable", f"tool server unreachable: {e}") from e

        try:
            result = response.json()
        except ValueError as json_err:
            logger.error("❌ Failed to parse JSON response from MCP Server "
                         f"(status {response.status_code}): {response.text[:200]!r}")
            raise MCPError("bad_response",
                           f"tool server returned HTTP {response.status_code} with a non-JSON body",
                           status=response.status_code) from json_err

        if not isinstance(result, dict) or not result.get("success"):
            error_msg = (result.get("error") if isinstance(result, dict) else None) or "unknown error"
            code = (result.get("code") if isinstance(result, dict) else None) or self._code_from_status(response.status_code)
            logger.error(f"❌ Tool {tool_name} failed [{code}]: {error_msg}")
            raise MCPError(code, str(error_msg), status=response.status_code)

        logger.info(f"✅ Tool {tool_name} executed successfully")
        return result.get("result", {})

    @staticmethod
    def _code_from_status(status: int) -> str:
        if status == 401:
            return "unauthorized"
        if status == 404:
            return "not_found"
        if status in (400, 422):
            return "validation_error"
        if status >= 500:
            return "upstream_error"
        return "internal"

    # ── Context ──────────────────────────────────────────────────────────────
    def get_session_context_by_id(self, session_id: str) -> Dict[str, Any]:
        """Return the server-side context for a session (empty dict on failure,
        {"error": ...} when the session is unknown)."""
        try:
            response = self.session.get(
                f"{self.mcp_url}/context", params={"session_id": session_id},
                headers=self._auth_headers(), timeout=self.timeout, allow_redirects=False,
            )
            if response.status_code == 404:
                return {"error": "Session not found"}
            response.raise_for_status()
            return response.json()
        except (requests.exceptions.RequestException, ValueError) as e:
            logger.error(f"❌ Failed to get context for session {session_id}: {e}")
            return {}

    # ── Schema conversion ────────────────────────────────────────────────────
    @staticmethod
    def _param_schema(param: Dict[str, Any]) -> Dict[str, Any]:
        """JSON-schema for one tool parameter, forwarding what the server
        declares (description, enum, format, example, items)."""
        name = param.get("name")
        ptype = param.get("type", "string")
        if ptype == "array":
            schema = {"type": "array", "items": param.get("items") or {"type": "string"}}
            default_desc = f"Array of {name}"
        elif ptype == "boolean":
            schema = {"type": "boolean"}
            default_desc = f"Boolean flag for {name}"
        elif ptype in ("number", "integer"):
            schema = {"type": ptype}
            default_desc = f"Numeric value for {name}"
        elif ptype == "object":
            schema = {"type": "object"}
            default_desc = f"Object {name}"
        else:
            schema = {"type": "string"}
            default_desc = f"Parameter {name}"
        schema["description"] = param.get("description") or default_desc
        if param.get("enum"):
            schema["enum"] = list(param["enum"])
        if param.get("format"):
            schema["format"] = param["format"]
        if param.get("example") not in (None, ""):
            # Not a JSON-schema validation keyword; models read it as a hint.
            schema["example"] = param["example"]
        return schema

    def convert_to_openai_tools(self, mcp_tools: List[Dict[str, Any]],
                                strict: bool = False) -> List[Dict[str, Any]]:
        """Convert tool definitions to the OpenAI function-calling format.

        ``session_id`` is dropped (injected server-side per conversation).
        ``additionalProperties`` is always false. With ``strict=True`` the schema
        follows OpenAI structured-outputs rules: every property is listed in
        ``required`` and optional ones become nullable. Keep it off for
        providers that reject ``strict`` (many OpenRouter backends).
        """
        openai_tools = []
        for tool in mcp_tools:
            properties: Dict[str, Any] = {}
            required: List[str] = []
            for param in tool.get("parameters", []) or []:
                pname = param.get("name")
                if not pname or pname == "session_id":
                    continue
                schema = self._param_schema(param)
                if param.get("required", False):
                    required.append(pname)
                elif strict:
                    t = schema.get("type")
                    schema["type"] = [t, "null"] if isinstance(t, str) else t
                    required.append(pname)
                properties[pname] = schema

            fn = {
                "name": tool.get("name"),
                "description": tool.get("description", "") or "",
                "parameters": {
                    "type": "object",
                    "properties": properties,
                    "required": required,
                    "additionalProperties": False,
                },
            }
            if strict:
                fn["strict"] = True
            openai_tools.append({"type": "function", "function": fn})
        logger.debug(f"✅ Converted {len(openai_tools)} MCP tools to OpenAI format")
        return openai_tools

    @staticmethod
    def mutating_tool_names(mcp_tools: List[Dict[str, Any]]) -> set:
        """Names of tools flagged as mutating (create/modify data); the chat
        loop requires human-in-the-loop confirmation before these run."""
        return {t.get("name") for t in mcp_tools if t.get("mutating")}
