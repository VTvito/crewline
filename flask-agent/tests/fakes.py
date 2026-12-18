"""
Offline fakes for the Crewline Flask agent tests (no network, no API key).

- ``FakeOpenAI``: an OpenAI-compatible stub. Queue responses in
  ``fake.chat.completions.script``; every ``create()`` call pops one item and
  records its kwargs in ``fake.chat.completions.calls``. Script items:
    * a list of chunks (see ``stream_text`` / ``stream_tool_call`` /
      ``stream_tool_calls``) for ``stream=True`` calls,
    * ``(chunks, delay_s)`` for a slow stream (used by the abort test),
    * a response object (``response_text``) for non-streaming calls,
    * an ``Exception`` instance, raised by ``create()``.
- ``FakeMCP``: an in-memory tool server (3 tools, one mutating) that records
  every ``execute_tool`` call.
- ``parse_sse``: splits an SSE body into ``(event, data)`` tuples.

Shared by ``conftest.py`` (pytest) and ``_smoke_fake_llm.py`` (standalone run).
This module never imports ``app``: callers must set the environment first.
"""
import json
import time
from types import SimpleNamespace as NS

from mcp_client import MCPClient, MCPError


# ── Fake LLM ──────────────────────────────────────────────────────────────────
def _chunk(content=None, tool_calls=None, usage=None):
    choices = [] if (content is None and tool_calls is None) else [
        NS(delta=NS(content=content, tool_calls=tool_calls), finish_reason=None)]
    return NS(choices=choices, usage=usage)


def _tc(index, call_id=None, name=None, arguments=None):
    return NS(index=index, id=call_id, function=NS(name=name, arguments=arguments))


def _usage(p, c):
    return NS(prompt_tokens=p, completion_tokens=c, total_tokens=p + c)


def stream_tool_call(call_id, name, args, usage=(100, 10)):
    """A streamed completion requesting one tool, args split across chunks."""
    return stream_tool_calls([(call_id, name, args)], usage=usage)


def stream_tool_calls(calls, usage=(100, 10)):
    """A streamed completion requesting several tools in one batch.
    ``calls`` is a list of (call_id, name, args_dict)."""
    chunks = []
    for i, (call_id, name, args) in enumerate(calls):
        raw = json.dumps(args)
        half = len(raw) // 2
        chunks.append(_chunk(tool_calls=[_tc(i, call_id, name, raw[:half])]))
        chunks.append(_chunk(tool_calls=[_tc(i, None, None, raw[half:])]))
    chunks.append(_chunk(usage=_usage(*usage)))
    return chunks


def stream_text(text, usage=(120, 20), delay=0.0):
    words = text.split(" ")
    chunks = [_chunk(content=w + (" " if i < len(words) - 1 else "")) for i, w in enumerate(words)]
    chunks.append(_chunk(usage=_usage(*usage)))
    return (chunks, delay) if delay else chunks


def response_text(text, usage=(80, 15)):
    return NS(choices=[NS(message=NS(content=text, tool_calls=None))], usage=_usage(*usage))


class _Stream:
    def __init__(self, chunks, delay=0.0):
        self.chunks, self.delay, self.closed = chunks, delay, False

    def __iter__(self):
        for i, c in enumerate(self.chunks):
            if self.delay and i:
                time.sleep(self.delay)
            yield c

    def close(self):
        self.closed = True


class FakeCompletions:
    def __init__(self):
        self.script = []   # queued responses (list of chunks, (chunks, delay), NS or Exception)
        self.calls = []    # kwargs of every create()

    def create(self, timeout=None, **kw):
        self.calls.append(kw)
        if not self.script:
            raise AssertionError("fake LLM: unexpected extra call")
        item = self.script.pop(0)
        if isinstance(item, Exception):
            raise item
        if kw.get("stream"):
            if isinstance(item, tuple):
                return _Stream(*item)
            assert isinstance(item, list), "fake LLM: streaming call got a non-stream script item"
            return _Stream(item)
        assert isinstance(item, NS), "fake LLM: non-streaming call got a stream script item"
        return item


class FakeOpenAI:
    def __init__(self):
        self.chat = NS(completions=FakeCompletions())


# ── Fake tool server ─────────────────────────────────────────────────────────
FAKE_TOOLS = [
    {"name": "search_consultants", "description": "Search consultants by skills.", "mutating": False,
     "parameters": [
         {"name": "skills", "type": "array", "required": True, "description": "Skills"},
         {"name": "session_id", "type": "string", "required": False}]},
    {"name": "list_staffing_requests", "description": "List staffing requests.", "mutating": False,
     "parameters": [{"name": "status", "type": "string", "required": False,
                     "enum": ["open", "closed", "on_hold"]}]},
    {"name": "create_staffing_request", "description": "Open a staffing request.", "mutating": True,
     "parameters": [
         {"name": "role", "type": "string", "required": True, "description": "Role"},
         {"name": "session_id", "type": "string", "required": True}]},
]


class FakeMCP(MCPClient):
    """In-memory tool server. ``results`` overrides the canned result per tool;
    ``fail_next`` (an exception) is raised by the next ``execute_tool``."""

    def __init__(self):
        super().__init__("http://fake-mcp", shared_token="test-token", tools_cache_ttl=0)
        self.executed = []   # (tool, params, idempotency_key)
        self.fail_next = None
        self.results = {}

    def health_check(self):
        return True

    def discover_tools(self, force=False):
        return [dict(t) for t in FAKE_TOOLS]

    def get_session_context_by_id(self, session_id):
        return {}

    def execute_tool(self, tool_name, parameters, idempotency_key=None):
        self.executed.append((tool_name, dict(parameters), idempotency_key))
        if self.fail_next:
            err, self.fail_next = self.fail_next, None
            raise err
        if tool_name in self.results:
            return self.results[tool_name]
        if tool_name == "search_consultants":
            return {"results": [{"id": "CON-10001", "first_name": "Amara"},
                                {"id": "CON-10002", "first_name": "Lukas"}]}
        if tool_name == "list_staffing_requests":
            return [{"staffing_request_id": "SR-2026-001"}]
        if tool_name == "create_staffing_request":
            return {"id": "SR-2026-099", "message": "created"}
        raise MCPError("unknown_tool", f"unknown tool {tool_name}")


# ── SSE parsing ──────────────────────────────────────────────────────────────
def parse_sse(text):
    """Split an SSE body into a list of (event, data) tuples."""
    events = []
    for frame in text.split("\n\n"):
        if not frame.strip():
            continue
        kind, data = None, None
        for line in frame.split("\n"):
            if line.startswith("event: "):
                kind = line[len("event: "):]
            elif line.startswith("data: "):
                data = json.loads(line[len("data: "):])
        events.append((kind, data))
    return events
