"""Model/language resolution, rate limiting and compaction.
Offline (FakeOpenAI + FakeMCP, see conftest.py)."""
import pytest

from .fakes import response_text, stream_text


# ── resolve_lang / resolve_model ─────────────────────────────────────────────
@pytest.mark.parametrize("requested,expected", [
    ("it", "it"), ("en", "en"), ("EN", "en"), (" en ", "en"),
    ("fr", "it"), ("", "it"), (None, "it"),
])
def test_resolve_lang(app_mod, requested, expected):
    assert app_mod.DEFAULT_LANG == "it"
    assert app_mod.resolve_lang(requested) == expected


@pytest.mark.parametrize("lang", ["en", "it"])
def test_system_prompt_ends_with_the_reply_language_rule(client, script, llm_calls, app_mod, lang):
    script[:] = [stream_text("Ok.")]
    client.post("/chat", json={"message": "ciao", "lang": lang})
    system = llm_calls[0]["messages"][0]
    assert system["role"] == "system"
    assert system["content"].endswith(app_mod.MESSAGES[lang]["reply_language"])


def test_resolve_model_static(app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "LIVE_MODELS", False)
    assert app_mod.resolve_model("gpt-4o") == "gpt-4o"
    assert app_mod.resolve_model(" gpt-4o ") == "gpt-4o"
    assert app_mod.resolve_model("") == app_mod.DEFAULT_MODEL
    assert app_mod.resolve_model(None) == app_mod.DEFAULT_MODEL
    # Not on offer: fall back, so a client cannot bill an arbitrary model.
    assert app_mod.resolve_model("anthropic/very-expensive") == app_mod.DEFAULT_MODEL


def test_resolve_model_live_catalog(app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "LIVE_MODELS", True)
    monkeypatch.setattr(app_mod, "fetch_live_models",
                        lambda: [{"id": "vendor/model-a:free"}, {"id": "vendor/model-b"}])
    assert app_mod.resolve_model("vendor/model-a:free") == "vendor/model-a:free"
    assert app_mod.resolve_model("vendor/not-listed") == app_mod.DEFAULT_MODEL
    assert app_mod.resolve_model("gpt-4o") == "gpt-4o"  # pinned list still wins


def test_chat_uses_resolved_model(client, script, llm_calls, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "LIVE_MODELS", False)
    script[:] = [stream_text("Ciao.")]
    r = client.post("/chat", json={"message": "ciao", "model": "evil/unknown"})
    assert r.status_code == 200
    assert llm_calls[-1]["model"] == app_mod.DEFAULT_MODEL
    assert r.get_json()["model"] == app_mod.DEFAULT_MODEL


def test_english_reply_uses_english_prompt(client, script, llm_calls):
    script[:] = [stream_text("Hello.")]
    client.post("/chat", json={"message": "hi", "lang": "en"})
    system = llm_calls[-1]["messages"][0]
    assert system["role"] == "system" and "Crewline" in system["content"]
    script[:] = [stream_text("Ciao.")]
    client.post("/chat", json={"message": "ciao", "lang": "it"})
    assert llm_calls[-1]["messages"][0]["content"] != system["content"]


# ── Rate limit ───────────────────────────────────────────────────────────────
@pytest.fixture
def tight_rate_limit(app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "RATE_LIMIT_PER_MIN", 2)
    app_mod._rate_hits.clear()
    yield
    app_mod._rate_hits.clear()


@pytest.mark.usefixtures("tight_rate_limit")
def test_rate_limit_429(client, new_client, llm_calls):
    # An empty message is rejected before any LLM call but still counts as a hit.
    for _ in range(2):
        assert client.post("/chat", json={"message": ""}).status_code == 400
    r = client.post("/chat/stream", json={"message": "", "lang": "en"})
    assert r.status_code == 429
    body = r.get_json()
    assert body["code"] == "rate_limited" and body["retry_after"] >= 1
    assert int(r.headers["Retry-After"]) == body["retry_after"]
    assert "Too many requests" in body["error"]
    assert llm_calls == []
    # The window is per browser (crewline_client_id), not global.
    assert new_client().post("/chat", json={"message": ""}).status_code == 400


def test_rate_limit_disabled(client, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "RATE_LIMIT_PER_MIN", 0)
    for _ in range(5):
        assert client.post("/chat", json={"message": ""}).status_code == 400


# ── Compaction ───────────────────────────────────────────────────────────────
def _conversation_with_history(client, script, store, turns=6):
    """Create a conversation through /chat, then pad it with plain turns."""
    script[:] = [stream_text("Prima risposta.")]
    conv_id = client.post("/chat", json={"message": "primo"}).get_json()["conversation_id"]
    for i in range(turns):
        store.append_message(conv_id, "user", f"domanda {i}")
        store.append_message(conv_id, "assistant", f"risposta {i}")
    return conv_id


def test_manual_compact_route(client, script, llm_calls, store, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "MAX_HISTORY_MESSAGES", 6)
    conv_id = _conversation_with_history(client, script, store)
    total = len(store.get_messages(conv_id))

    script[:] = [response_text("RIASSUNTO: domande 0-4 su Kubernetes.")]
    r = client.post(f"/conversations/{conv_id}/compact", json={"lang": "it"})
    body = r.get_json()
    assert r.status_code == 200 and body["success"] is True
    assert body["compacted"] == total - 4  # force keeps min(MAX_HISTORY_MESSAGES, 4)
    assert llm_calls[-1]["messages"][0]["role"] == "system"
    assert "domanda 0" in llm_calls[-1]["messages"][1]["content"]

    conv = store.get_conversation(conv_id)
    assert conv["summary"].startswith("RIASSUNTO") and conv["summary_upto"] > 0

    # Next turn: summary in the system prompt, folded messages not resent.
    script[:] = [stream_text("Ok.")]
    client.post("/chat", json={"message": "e poi?", "conversation_id": conv_id})
    sent = llm_calls[-1]["messages"]
    assert "RIASSUNTO" in sent[0]["content"]
    history = " ".join(m.get("content") or "" for m in sent[1:])
    assert "domanda 0" not in history and "risposta 5" in history


def test_compact_other_client_404(client, new_client, script, store):
    conv_id = _conversation_with_history(client, script, store, turns=1)
    assert new_client().post(f"/conversations/{conv_id}/compact", json={}).status_code == 404


def test_compact_slash_command(client, script, llm_calls, store, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "MAX_HISTORY_MESSAGES", 6)
    conv_id = _conversation_with_history(client, script, store)
    before = len(store.get_messages(conv_id))
    script[:] = [response_text("Sintesi.")]
    r = client.post("/chat/stream", json={"message": "/compact", "conversation_id": conv_id})
    body = r.get_json()  # /compact answers with plain JSON, not SSE
    assert r.status_code == 200 and body["compacted"] > 0
    assert len(store.get_messages(conv_id)) == before  # the command is not stored as a turn


def test_compact_nothing_to_fold(client, script, llm_calls, store):
    script[:] = [stream_text("Ciao.")]
    conv_id = client.post("/chat", json={"message": "ciao"}).get_json()["conversation_id"]
    n_calls = len(llm_calls)
    r = client.post(f"/conversations/{conv_id}/compact", json={})
    assert r.get_json() == {"success": False, "compacted": 0}
    assert len(llm_calls) == n_calls  # no summarization call


def test_autocompact_past_threshold(client, script, llm_calls, store, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "MAX_HISTORY_MESSAGES", 4)
    monkeypatch.setattr(app_mod, "COMPACT_THRESHOLD", 6)
    conv_id = _conversation_with_history(client, script, store, turns=3)  # 8 messages
    # The turn's reply, then the auto-compaction summary call.
    script[:] = [stream_text("Risposta."), response_text("Sintesi automatica.")]
    r = client.post("/chat", json={"message": "altro", "conversation_id": conv_id})
    assert r.status_code == 200
    conv = store.get_conversation(conv_id)
    assert conv["summary"] == "Sintesi automatica."
    assert store.get_message_count(conv_id, after_id=conv["summary_upto"]) >= 4


def test_compaction_failure_keeps_history(client, script, store, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "MAX_HISTORY_MESSAGES", 6)
    conv_id = _conversation_with_history(client, script, store)
    script[:] = [RuntimeError("provider down")]
    r = client.post(f"/conversations/{conv_id}/compact", json={})
    assert r.get_json()["compacted"] == 0
    assert not store.get_conversation(conv_id).get("summary")
