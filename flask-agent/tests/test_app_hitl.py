"""Human-in-the-loop write path, trace, audit and ownership isolation.
Offline (FakeOpenAI + FakeMCP, see conftest.py)."""
from contextlib import closing

from mcp_client import MCPError

from .fakes import parse_sse, response_text, stream_text, stream_tool_call, stream_tool_calls


def start_write(client, script, conv_id=None, role="Data Engineer", extra=None):
    """Run a turn whose tool call is mutating; return the confirmation JSON."""
    args = {"role": role, **(extra or {})}
    script[:] = [stream_tool_call("call_w", "create_staffing_request", args)]
    body = {"message": f"apri una richiesta di staffing per {role}", "lang": "it"}
    if conv_id:
        body["conversation_id"] = conv_id
    r = client.post("/chat", json=body)
    assert r.status_code == 200
    conf = r.get_json()
    assert conf["requires_confirmation"] is True
    return conf


def test_confirmation_event_over_sse(client, script, fake_mcp):
    script[:] = [stream_tool_call("call_w", "create_staffing_request",
                                  {"role": "QA", "session_id": "evil", "idempotency_key": "x"})]
    r = client.post("/chat/stream", json={"message": "apri QA"})
    evs = [(k, d) for k, d in parse_sse(r.get_data(as_text=True)) if k != "heartbeat"]
    kinds = [k for k, _ in evs]
    assert kinds[0] == "meta" and kinds[-1] == "confirmation"
    assert "done" not in kinds and "tool_call" not in kinds  # the write never started
    conf = evs[-1][1]
    pa = conf["pending_action"]
    assert set(pa) >= {"token", "tool", "arguments", "summary", "expires_at"}
    assert pa["tool"] == "create_staffing_request" and pa["arguments"] == {"role": "QA"}
    assert conf["conversation_id"] == evs[0][1]["conversation_id"]
    assert conf["response"] and "usage" in conf
    assert fake_mcp.executed == []


def test_confirm_executes_stored_arguments(client, script, llm_calls, fake_mcp, store):
    conf = start_write(client, script, extra={"session_id": "evil", "idempotency_key": "x"})
    pa, conv_id = conf["pending_action"], conf["conversation_id"]
    assert "session_id" not in pa["arguments"] and "idempotency_key" not in pa["arguments"]
    assert fake_mcp.executed == []

    script[:] = [response_text("Ho aperto la richiesta di staffing SR-2026-099.")]
    r = client.post("/chat/confirm", json={"token": pa["token"], "confirmed": True, "lang": "it",
                                          "arguments": {"role": "HACKED"}, "tool": "delete_all"})
    body = r.get_json()
    assert r.status_code == 200 and body["confirmed"] is True and body["audit_id"]
    assert body["response"] == "Ho aperto la richiesta di staffing SR-2026-099."
    assert set(body) >= {"response", "function_calls", "mcp_enabled", "session_id", "conversation_id",
                         "model", "provider", "turn_id", "usage", "audit_id"}

    tool, params, key = fake_mcp.executed[-1]
    assert tool == "create_staffing_request" and params["role"] == "Data Engineer"  # tampering ignored
    assert key == pa["token"] and params["session_id"] == conv_id
    assert llm_calls[-1]["tool_choice"] == "none" and not llm_calls[-1].get("stream")
    # The phrasing call resumes from the persisted history of the turn.
    roles = [m["role"] for m in llm_calls[-1]["messages"]]
    assert roles[-3:] == ["user", "assistant", "tool"]

    assert [m["role"] for m in store.get_messages(conv_id)] == ["user", "assistant", "tool", "assistant"]


def test_double_confirm_409(client, script):
    token = start_write(client, script)["pending_action"]["token"]
    script[:] = [response_text("Fatto.")]
    assert client.post("/chat/confirm", json={"token": token, "confirmed": True}).status_code == 200
    r = client.post("/chat/confirm", json={"token": token, "confirmed": True})
    assert r.status_code == 409 and r.get_json()["code"] == "already_used"
    r = client.post("/chat/confirm", json={"token": token, "confirmed": False})
    assert r.status_code == 409


def test_unknown_and_expired_token_404(client, script, fake_mcp, store):
    r = client.post("/chat/confirm", json={"token": "nope", "confirmed": True})
    assert r.status_code == 404
    assert client.post("/chat/confirm", json={"confirmed": True}).status_code == 404

    token = start_write(client, script)["pending_action"]["token"]
    with closing(store._connect()) as conn, conn:
        conn.execute("UPDATE pending_actions SET expires_at = ? WHERE token = ?",
                     ("2000-01-01T00:00:00+00:00", token))
    r = client.post("/chat/confirm", json={"token": token, "confirmed": True})
    assert r.status_code == 404 and r.get_json()["code"] == "expired"
    assert fake_mcp.executed == []


def test_other_client_403(client, new_client, script, fake_mcp):
    token = start_write(client, script)["pending_action"]["token"]
    r = new_client().post("/chat/confirm", json={"token": token, "confirmed": True})
    assert r.status_code == 403 and fake_mcp.executed == []
    # The owner can still decide afterwards.
    assert client.post("/chat/confirm", json={"token": token, "confirmed": False}).status_code == 200


def test_cancel_writes_audit_cancelled(client, script, fake_mcp, store):
    conf = start_write(client, script, role="QA")
    r = client.post("/chat/confirm", json={"token": conf["pending_action"]["token"], "confirmed": False})
    body = r.get_json()
    assert r.status_code == 200 and body["cancelled"] is True and body["audit_id"]
    assert body["confirmed"] is False  # same key as the confirmed path, so clients branch on one field
    assert fake_mcp.executed == []
    entry = client.get("/audit").get_json()["entries"][0]
    assert entry["decision"] == "cancelled" and entry["result_status"] == "cancelled"
    assert entry["arguments"] == {"role": "QA"} and entry["conversation_id"] == conf["conversation_id"]
    msgs = store.get_messages(conf["conversation_id"])
    assert msgs[-2]["role"] == "tool" and msgs[-1]["role"] == "assistant"


def test_confirm_failure_audited_and_templated(client, script, fake_mcp, app_mod):
    token = start_write(client, script)["pending_action"]["token"]
    fake_mcp.fail_next = MCPError("validation_error", "role: too long")
    script[:] = [RuntimeError("phrasing failed")]  # falls back to the template
    body = client.post("/chat/confirm", json={"token": token, "confirmed": True, "lang": "it"}).get_json()
    assert body["response"] == app_mod.MESSAGES["it"]["action_failed"].format(
        error="validation_error: role: too long")
    assert body["function_calls"][0]["error"].startswith("validation_error")
    entry = client.get("/audit").get_json()["entries"][0]
    assert entry["decision"] == "confirmed" and entry["result_status"] == "error" and entry["error"]


def test_batch_with_write_skips_other_calls(client, script, llm_calls, fake_mcp, store):
    script[:] = [stream_tool_calls([("w1", "create_staffing_request", {"role": "PM"}),
                                    ("r1", "list_staffing_requests", {})])]
    conf = client.post("/chat", json={"message": "apri PM e elenca le richieste di staffing"}).get_json()
    assert conf["requires_confirmation"] is True and fake_mcp.executed == []
    tool_rows = [m for m in store.get_messages(conf["conversation_id"]) if m["role"] == "tool"]
    assert [m["tool_call_id"] for m in tool_rows] == ["r1"]  # skipped call answered

    script[:] = [response_text("Richiesta di staffing aperta.")]
    client.post("/chat/confirm", json={"token": conf["pending_action"]["token"], "confirmed": True})
    hist = llm_calls[-1]["messages"]
    assistant_tc = next(m for m in hist if m.get("tool_calls"))
    assert {tc["id"] for tc in assistant_tc["tool_calls"]} == {"w1", "r1"}
    assert {m["tool_call_id"] for m in hist if m["role"] == "tool"} == {"w1", "r1"}


def test_disable_write_tools(client, script, llm_calls, fake_mcp, app_mod, monkeypatch):
    monkeypatch.setattr(app_mod, "DISABLE_WRITE_TOOLS", True)
    script[:] = [stream_tool_call("w3", "create_staffing_request", {"role": "X"}), stream_text("Non posso.")]
    body = client.post("/chat", json={"message": "apri X"}).get_json()
    names = [t["function"]["name"] for t in llm_calls[0]["tools"]]
    assert "create_staffing_request" not in names and len(names) == 2
    assert body.get("requires_confirmation") is None and body["response"] == "Non posso."
    assert fake_mcp.executed == []
    refused = next(m for m in llm_calls[1]["messages"] if m["role"] == "tool")
    assert "read-only" in refused["content"]


# ── Trace & audit ────────────────────────────────────────────────────────────
def test_trace_content(client, new_client, script):
    script[:] = [stream_tool_call("t1", "search_consultants", {"skills": ["AWS"]}), stream_text("Ok.")]
    conv_id = client.post("/chat", json={"message": "AWS"}).get_json()["conversation_id"]
    token = start_write(client, script, conv_id=conv_id)["pending_action"]["token"]
    script[:] = [response_text("Fatto.")]
    client.post("/chat/confirm", json={"token": token, "confirmed": True})

    events = client.get(f"/conversations/{conv_id}/trace").get_json()["events"]
    assert all(set(e) == {"turn_id", "seq", "kind", "payload", "duration_ms", "created_at"} for e in events)
    kinds = [e["kind"] for e in events]
    assert kinds[:3] == ["tool_call", "tool_result", "usage"]
    assert {"confirmation", "confirm_result"} <= set(kinds)
    turns = {}
    for e in events:
        turns.setdefault(e["turn_id"], []).append(e["seq"])
    assert len(turns) == 2 and all(seqs == list(range(1, len(seqs) + 1)) for seqs in turns.values())
    conf = next(e for e in events if e["kind"] == "confirmation")["payload"]
    assert conf["token"] == token and conf["tool"] == "create_staffing_request"
    result = next(e for e in events if e["kind"] == "confirm_result")["payload"]
    assert result["decision"] == "confirmed" and result["ok"] is True and result["audit_id"]
    assert new_client().get(f"/conversations/{conv_id}/trace").status_code == 404


def test_audit_scoped_and_limited(client, new_client, script):
    for role in ("A", "B", "C"):
        token = start_write(client, script, role=role)["pending_action"]["token"]
        client.post("/chat/confirm", json={"token": token, "confirmed": False})
    entries = client.get("/audit?limit=2").get_json()["entries"]
    assert [e["arguments"]["role"] for e in entries] == ["C", "B"]  # newest first
    assert set(entries[0]) >= {"id", "ts", "conversation_id", "tool", "arguments", "summary",
                               "decision", "result_status"}
    assert client.get("/audit?limit=abc").status_code == 200
    assert new_client().get("/audit").get_json()["entries"] == []


# ── Ownership isolation ──────────────────────────────────────────────────────
def test_conversation_ownership_isolation(client, new_client, script, llm_calls, store):
    script[:] = [stream_text("Segreto di A.")]
    conv_id = client.post("/chat", json={"message": "dato riservato"}).get_json()["conversation_id"]
    other = new_client()

    assert other.get(f"/conversations/{conv_id}/messages").status_code == 404
    assert other.patch(f"/conversations/{conv_id}", json={"title": "x"}).status_code == 404
    assert other.delete(f"/conversations/{conv_id}").status_code == 404
    assert other.post(f"/conversations/{conv_id}/compact", json={}).status_code == 404
    assert "error" in other.get(f"/mcp/context?conversation_id={conv_id}").get_json()
    assert all(c["id"] != conv_id for c in other.get("/conversations").get_json()["conversations"])

    # Posting to someone else's conversation id starts a fresh one instead.
    script[:] = [stream_text("Nuova.")]
    body = other.post("/chat", json={"message": "leggi", "conversation_id": conv_id}).get_json()
    assert body["conversation_id"] != conv_id
    assert not any("dato riservato" in (m.get("content") or "") for m in llm_calls[-1]["messages"])
    assert len(store.get_messages(conv_id)) == 2

    # The owner keeps full access.
    assert client.get(f"/conversations/{conv_id}/messages").status_code == 200
    assert client.patch(f"/conversations/{conv_id}", json={"title": "Mia"}).get_json()["title"] == "Mia"
    assert client.delete(f"/conversations/{conv_id}").status_code == 200
    assert client.get(f"/conversations/{conv_id}/messages").status_code == 404
