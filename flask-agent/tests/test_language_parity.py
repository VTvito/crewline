"""English and Italian must stay in sync: server messages, UI strings and the
two system prompts. Offline; i18n.js is read as text, so Node is not needed."""
import os
import re

import pytest

_FLASK_AGENT_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
_PLACEHOLDER = re.compile(r"\{\w+\}")


def _read(*parts):
    with open(os.path.join(_FLASK_AGENT_DIR, *parts), encoding="utf-8") as fh:
        return fh.read()


def _placeholders(text):
    return sorted(_PLACEHOLDER.findall(text))


def _ui_strings():
    """{lang: {key: source text of the value}} from the I18N object of i18n.js.
    Relies on the file's layout: languages at 4 spaces, keys at 8."""
    source = _read("static", "i18n.js")
    body = source[source.index("const I18N = {"):source.index("const SUPPORTED_LANGS")]
    out = {}
    for block in re.finditer(r"^    (\w+): \{\n(.*?)^    \},?$", body, re.M | re.S):
        parts = re.split(r"^        (\w+):", block.group(2), flags=re.M)
        out[block.group(1)] = dict(zip(parts[1::2], parts[2::2]))
    return out


def _assert_same(en, it):
    assert set(en) == set(it), f"keys in one language only: {sorted(set(en) ^ set(it))}"
    different = [k for k in en if _placeholders(en[k]) != _placeholders(it[k])]
    assert not different, f"placeholders differ: {different}"


def test_server_messages_match(app_mod):
    assert set(app_mod.MESSAGES) == set(app_mod.SUPPORTED_LANGS)
    _assert_same(app_mod.MESSAGES["en"], app_mod.MESSAGES["it"])


def test_ui_strings_match():
    strings = _ui_strings()
    assert set(strings) == {"en", "it"}
    # Guards the text parser itself: a layout change must not pass on empty dicts.
    assert len(strings["en"]) > 100
    _assert_same(strings["en"], strings["it"])


@pytest.mark.parametrize("what,pattern", [
    ("heading levels", r"^(#+) "),
    ("snake_case names (tools, parameters)", r"\b[a-z]+(?:_[a-z]+)+\b"),
])
def test_system_prompts_match(what, pattern):
    found = {lang: re.findall(pattern, _read(f"SYSTEM_PROMPT.{lang}.md"), re.M) for lang in ("en", "it")}
    if what != "heading levels":  # order and repetition of names may differ
        found = {lang: sorted(set(names)) for lang, names in found.items()}
    assert found["en"], f"no {what} found"
    assert found["en"] == found["it"], f"{what} differ between the two prompts"
