"""Unit tests for chat_store.normalize_window.

The window sent to the provider must always be a valid chat transcript: a
``tool`` message is only legal right after an assistant message whose
``tool_calls`` contains its id. These tests pin the three ways a raw slice of
history can violate that (window cut, interrupted turn, partial results).
"""
import chat_store


def _assistant(calls, content=None):
    return {
        "role": "assistant",
        "content": content,
        "tool_calls": [{"id": c, "type": "function",
                        "function": {"name": "search_consultants", "arguments": "{}"}}
                       for c in calls],
    }


def _tool(call_id):
    return {"role": "tool", "tool_call_id": call_id, "name": "search_consultants", "content": "{}"}


def _ids(msgs):
    return [(m["role"], m.get("tool_call_id") or (len(m.get("tool_calls") or []) or None)) for m in msgs]


def test_orphan_tool_at_window_start_is_dropped():
    """The slice starts mid-turn: its assistant tool_calls message is gone."""
    out = chat_store.normalize_window([_tool("a"), {"role": "assistant", "content": "ok"}])
    assert out == [{"role": "assistant", "content": "ok"}]


def test_complete_tool_turn_is_kept():
    msgs = [{"role": "user", "content": "hi"}, _assistant(["a"]), _tool("a"),
            {"role": "assistant", "content": "done"}]
    assert chat_store.normalize_window(msgs) == msgs


def test_partial_results_drop_the_turn_and_its_orphaned_results():
    """Two calls, one result: stripping the assistant turn must also drop the
    result that did arrive, otherwise the window starts a tool message with no
    matching tool_calls and the provider rejects the request."""
    msgs = [{"role": "user", "content": "hi"}, _assistant(["a", "b"]), _tool("a"),
            {"role": "assistant", "content": "interrupted"}]
    out = chat_store.normalize_window(msgs)
    assert not any(m["role"] == "tool" for m in out), _ids(out)
    assert not any(m.get("tool_calls") for m in out), _ids(out)
    assert out == [{"role": "user", "content": "hi"}, {"role": "assistant", "content": "interrupted"}]


def test_partial_results_keep_assistant_text_without_calls():
    msgs = [_assistant(["a", "b"], content="sto cercando"), _tool("b")]
    out = chat_store.normalize_window(msgs)
    assert out == [{"role": "assistant", "content": "sto cercando"}]


def test_unanswered_turn_without_text_is_dropped_entirely():
    msgs = [{"role": "user", "content": "hi"}, _assistant(["a"])]
    assert chat_store.normalize_window(msgs) == [{"role": "user", "content": "hi"}]


def test_two_turns_only_the_broken_one_is_stripped():
    msgs = [_assistant(["a"]), _tool("a"),
            _assistant(["b", "c"]), _tool("b"),
            {"role": "assistant", "content": "fine"}]
    out = chat_store.normalize_window(msgs)
    tool_ids = [m["tool_call_id"] for m in out if m["role"] == "tool"]
    assert tool_ids == ["a"], _ids(out)
    assert sum(1 for m in out if m.get("tool_calls")) == 1
