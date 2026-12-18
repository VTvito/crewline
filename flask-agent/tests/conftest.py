"""
pytest fixtures for the Crewline Flask agent (offline: no network, no API key).

The environment is set at import time, BEFORE ``app`` is imported, because
app.py and chat_store.py read it at module level: a temporary CHAT_DB_PATH, the
plain OpenAI provider with a fake key (so the live OpenRouter catalog is never
fetched), and an MCP_SERVER_URL where nothing listens (the import-time health
check fails fast). ``dotenv.load_dotenv`` is disabled so a developer's
flask-agent/.env (which may hold a real key) is never read.

Fixtures:
  fake_llm  - FakeOpenAI installed as ``app.client`` (script + recorded calls)
  fake_mcp  - FakeMCP installed as ``app.mcp_client``
  client    - a Flask test client (one browser = one crewline_client_id cookie)
  new_client- factory for extra browsers (ownership / isolation tests)
"""
import os
import sys
import tempfile

import pytest

_TMP = tempfile.mkdtemp(prefix="crewline-pytest-")
os.environ.update({
    "CHAT_DB_PATH": os.path.join(_TMP, "chat.db"),
    "LLM_PROVIDER": "openai",
    "OPENAI_API_KEY": "sk-fake-for-tests",
    "OPENAI_BASE_URL": "http://127.0.0.1:9/v1",  # never reached: app.client is replaced
    "LLM_MODEL": "gpt-4o-mini",
    "LLM_MODELS": "gpt-4o-mini,gpt-4o",
    "MCP_SERVER_URL": "http://127.0.0.1:9",
    "MCP_SHARED_TOKEN": "test-token",
    "HEARTBEAT_INTERVAL_S": "1",
    "RATE_LIMIT_PER_MIN": "1000",
    "DISABLE_WRITE_TOOLS": "false",
    "APP_DEFAULT_LANG": "it",
    "LOG_LEVEL": os.environ.get("LOG_LEVEL", "CRITICAL"),
})
for _k in ("OPENROUTER_API_KEY", "OPENAI_MODEL", "LLM_MAX_TOKENS", "STRICT_TOOL_SCHEMAS",
           "MAX_TOOL_CALL_ITERATIONS", "MAX_TOOL_CALLS_PER_TURN", "TOOL_RESULT_MAX_CHARS",
           "MAX_HISTORY_MESSAGES", "COMPACT_THRESHOLD", "TURN_TIME_BUDGET_S"):
    os.environ.pop(_k, None)

_FLASK_AGENT_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _FLASK_AGENT_DIR not in sys.path:
    sys.path.insert(0, _FLASK_AGENT_DIR)

import dotenv  # noqa: E402

dotenv.load_dotenv = lambda *a, **k: False  # app.py does `from dotenv import load_dotenv`

import app as app_module  # noqa: E402
import chat_store  # noqa: E402

from .fakes import FakeMCP, FakeOpenAI  # noqa: E402


@pytest.fixture
def app_mod():
    return app_module


@pytest.fixture
def store():
    return chat_store


@pytest.fixture
def fake_llm(monkeypatch):
    fake = FakeOpenAI()
    monkeypatch.setattr(app_module, "client", fake)
    yield fake
    # A test that queued more responses than the code consumed is suspicious;
    # tests that expect leftovers clear the script themselves.
    assert fake.chat.completions.script == [], "fake LLM: unused scripted responses"


@pytest.fixture
def fake_mcp(monkeypatch):
    fake = FakeMCP()
    monkeypatch.setattr(app_module, "mcp_client", fake)
    return fake


@pytest.fixture
def script(fake_llm):
    """The fake LLM's response queue (list: assign with ``script[:] = [...]``)."""
    return fake_llm.chat.completions.script


@pytest.fixture
def llm_calls(fake_llm):
    """kwargs of every LLM create() call, in order."""
    return fake_llm.chat.completions.calls


@pytest.fixture
def new_client(fake_llm, fake_mcp):
    """Factory: every call returns a fresh browser (new crewline_client_id cookie)."""
    return lambda: app_module.app.test_client()


@pytest.fixture
def client(new_client):
    return new_client()
