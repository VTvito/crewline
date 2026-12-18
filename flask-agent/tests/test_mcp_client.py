"""mcp_client: schema conversion, X-Agent-Token, error codes, discovery cache.
No network: the requests session is replaced by a recorder."""
import pytest
import requests

from mcp_client import MCPClient, MCPError


class _Resp:
    def __init__(self, status=200, body=None, text=None):
        self.status_code = status
        self._body = body
        self.text = text if text is not None else ""

    def json(self):
        if self._body is None:
            raise ValueError("not json")
        return self._body

    def raise_for_status(self):
        if self.status_code >= 400:
            raise requests.exceptions.HTTPError(f"HTTP {self.status_code}")


class _Session:
    """Records calls; ``responses`` is a queue of _Resp or exceptions."""

    def __init__(self, *responses):
        self.responses = list(responses)
        self.calls = []

    def _next(self, method, url, **kw):
        self.calls.append((method, url, kw))
        item = self.responses.pop(0)
        if isinstance(item, Exception):
            raise item
        return item

    def get(self, url, **kw):
        return self._next("GET", url, **kw)

    def post(self, url, **kw):
        return self._next("POST", url, **kw)


def _client(*responses, token="s3cret", ttl=60):
    c = MCPClient("http://127.0.0.1:8083/", shared_token=token, tools_cache_ttl=ttl)
    c.session = _Session(*responses)
    return c


# ── execute_tool ─────────────────────────────────────────────────────────────
def test_execute_sends_token_and_idempotency_key():
    c = _client(_Resp(200, {"success": True, "result": {"id": "SR-2026-016"}}))
    params = {"role": "QA", "session_id": "conv-1"}
    assert c.execute_tool("create_staffing_request", params, idempotency_key="tok-1") == {"id": "SR-2026-016"}
    method, url, kw = c.session.calls[0]
    assert method == "POST" and url == "http://127.0.0.1:8083/execute_tool"
    assert kw["headers"]["X-Agent-Token"] == "s3cret"
    assert kw["allow_redirects"] is False
    assert kw["json"] == {"tool": "create_staffing_request",
                          "params": {"role": "QA", "session_id": "conv-1", "idempotency_key": "tok-1"}}
    assert params == {"role": "QA", "session_id": "conv-1"}  # caller's dict not mutated


def test_execute_without_token_or_session():
    c = _client(_Resp(200, {"success": True, "result": []}), token="  ")
    c.execute_tool("list_staffing_requests", {})
    _, _, kw = c.session.calls[0]
    assert "X-Agent-Token" not in kw["headers"]
    assert kw["json"]["params"] == {"session_id": c.session_id}


@pytest.mark.parametrize("resp,code", [
    (_Resp(400, {"success": False, "error": "bad status", "code": "validation_error"}), "validation_error"),
    (_Resp(401, {"success": False, "error": "missing token"}), "unauthorized"),
    (_Resp(404, {"success": False, "error": "nope"}), "not_found"),
    (_Resp(502, {"success": False, "error": "staffing-api down"}), "upstream_error"),
    (_Resp(500, None, text="<html>"), "bad_response"),
    (requests.exceptions.ConnectionError("refused"), "unavailable"),
])
def test_execute_error_codes(resp, code):
    c = _client(resp)
    with pytest.raises(MCPError) as ei:
        c.execute_tool("list_staffing_requests", {})
    assert ei.value.code == code


# ── discovery ────────────────────────────────────────────────────────────────
TOOLS = [{"name": "list_staffing_requests", "parameters": []}]


def test_discover_tools_cached_and_stale_fallback():
    c = _client(_Resp(200, {"tools": TOOLS}), requests.exceptions.ConnectionError("down"))
    assert c.discover_tools() == TOOLS
    assert c.discover_tools() == TOOLS          # served from cache
    assert len(c.session.calls) == 1
    assert c.discover_tools(force=True) == TOOLS  # refresh fails: stale copy
    assert len(c.session.calls) == 2


def test_discover_tools_unavailable_without_cache():
    c = _client(requests.exceptions.ConnectionError("down"))
    with pytest.raises(MCPError) as ei:
        c.discover_tools()
    assert ei.value.code == "unavailable"


def test_context_unknown_session():
    c = _client(_Resp(404, {"error": "x"}), requests.exceptions.ConnectionError("down"))
    assert c.get_session_context_by_id("nope") == {"error": "Session not found"}
    assert c.get_session_context_by_id("nope") == {}


# ── schema conversion ────────────────────────────────────────────────────────
MCP_TOOLS = [
    {"name": "create_staffing_request", "description": "Opens a staffing request.", "mutating": True,
     "parameters": [
         {"name": "role", "type": "string", "required": True, "description": "Role",
          "example": "Data Engineer"},
         {"name": "urgency", "type": "string", "enum": ["low", "medium", "high"]},
         {"name": "start_date", "type": "string", "format": "date"},
         {"name": "skills", "type": "array"},
         {"name": "roles", "type": "array",
          "items": {"type": "object", "properties": {"role": {"type": "string"}}}},
         {"name": "headcount", "type": "integer"},
         {"name": "remote", "type": "boolean"},
         {"name": "session_id", "type": "string", "required": True},
     ]},
    {"name": "list_staffing_requests", "parameters": None},
]


def test_convert_to_openai_tools():
    tools = MCPClient("http://x").convert_to_openai_tools(MCP_TOOLS)
    assert [t["type"] for t in tools] == ["function", "function"]
    fn = tools[0]["function"]
    assert fn["name"] == "create_staffing_request" and "strict" not in fn
    params = fn["parameters"]
    assert params["type"] == "object" and params["additionalProperties"] is False
    props = params["properties"]
    assert "session_id" not in props and params["required"] == ["role"]
    assert props["role"] == {"type": "string", "description": "Role", "example": "Data Engineer"}
    assert props["urgency"]["enum"] == ["low", "medium", "high"]
    assert props["start_date"]["format"] == "date"
    assert props["skills"]["items"] == {"type": "string"}  # default array item
    assert props["roles"]["items"]["type"] == "object"     # structured Items forwarded
    assert props["headcount"]["type"] == "integer" and props["remote"]["type"] == "boolean"
    assert all(p["description"] for p in props.values())
    empty = tools[1]["function"]
    assert empty["description"] == "" and empty["parameters"]["properties"] == {}


def test_convert_strict_mode():
    fn = MCPClient("http://x").convert_to_openai_tools(MCP_TOOLS, strict=True)[0]["function"]
    assert fn["strict"] is True
    props = fn["parameters"]["properties"]
    assert set(fn["parameters"]["required"]) == set(props)
    assert props["role"]["type"] == "string"           # required: not nullable
    assert props["urgency"]["type"] == ["string", "null"]


def test_mutating_tool_names():
    assert MCPClient.mutating_tool_names(MCP_TOOLS) == {"create_staffing_request"}
