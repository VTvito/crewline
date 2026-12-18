#!/usr/bin/env python3
"""PostToolUse hook: run `go build` + `go vet` and check gofmt after a Go file in
one of the repo's Go modules (staffing-api/, mcp-server/) is edited, so the
breakages CI would reject surface immediately.

Reads the Claude Code hook payload from stdin (JSON with tool_input.file_path).
- Not a .go file inside a Go module of this repo -> exit 0 (no-op).
- Build/vet/gofmt OK                             -> exit 0 (short confirmation).
- Any of them fails                              -> exit 2 with the error on
                                                    stderr, which Claude Code
                                                    feeds back to the model.
"""
import json
import os
import subprocess
import sys


def find_module_dir(file_path: str) -> str | None:
    """Return the nearest directory holding a go.mod above the edited file,
    without leaving the project, or None."""
    root = os.path.abspath(os.environ.get("CLAUDE_PROJECT_DIR") or os.getcwd())
    current = os.path.dirname(os.path.abspath(file_path))
    try:
        if os.path.commonpath([root, current]) != root:
            return None  # edited file is outside the project
    except ValueError:
        return None  # different drive on Windows
    while True:
        if os.path.isfile(os.path.join(current, "go.mod")):
            return current
        parent = os.path.dirname(current)
        if current == root or parent == current:
            return None
        current = parent


def is_gofmt_clean(file_path: str) -> bool:
    """True when gofmt would not change the file (or gofmt is not available).
    CRLF is normalized first: with core.autocrlf a checkout is CRLF on disk but
    LF in the repository, and gofmt would flag every such file."""
    try:
        with open(file_path, "rb") as fh:
            source = fh.read().replace(b"\r\n", b"\n")
        res = subprocess.run(["gofmt"], input=source, capture_output=True)
    except OSError:
        return True
    return res.returncode == 0 and res.stdout == source


def main() -> int:
    try:
        payload = json.load(sys.stdin)
    except Exception:
        return 0  # malformed payload: never block the edit

    file_path = (payload.get("tool_input") or {}).get("file_path", "")
    if not file_path or not file_path.endswith(".go"):
        return 0

    module_dir = find_module_dir(file_path)
    if not module_dir:
        return 0
    module = os.path.basename(module_dir)

    for cmd in (["go", "build", "./..."], ["go", "vet", "./..."]):
        try:
            res = subprocess.run(cmd, cwd=module_dir, capture_output=True, text=True)
        except FileNotFoundError:
            return 0  # go not on PATH: don't block
        if res.returncode != 0:
            sys.stderr.write(
                f"`{' '.join(cmd)}` failed in {module}/ after editing "
                f"{os.path.basename(file_path)}:\n{res.stdout}{res.stderr}"
            )
            return 2

    if not is_gofmt_clean(file_path):
        sys.stderr.write(
            f"{os.path.basename(file_path)} is not gofmt-formatted (CI rejects it). "
            f'Run: gofmt -w "{file_path}"'
        )
        return 2

    print(f"go build, go vet & gofmt OK ({module}/)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
