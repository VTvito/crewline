#!/usr/bin/env python3
"""PostToolUse hook: run `go build` + `go vet` after a Go file under mcp-server/
is edited, so compile/vet breakages surface immediately.

Reads the Claude Code hook payload from stdin (JSON with tool_input.file_path).
- Not a .go file under mcp-server/  -> exit 0 (no-op).
- Build/vet OK                      -> exit 0 (short confirmation).
- Build/vet fails                   -> exit 2 with the error on stderr, which
                                        Claude Code feeds back to the model.
"""
import json
import os
import subprocess
import sys


def find_mcp_dir(file_path: str) -> str | None:
    """Return the mcp-server directory that contains the edited file, or None."""
    parts = os.path.normpath(file_path).split(os.sep)
    if "mcp-server" in parts:
        idx = len(parts) - 1 - parts[::-1].index("mcp-server")
        candidate = os.sep.join(parts[: idx + 1])
    else:
        root = os.environ.get("CLAUDE_PROJECT_DIR", "")
        candidate = os.path.join(root, "mcp-server") if root else ""
    return candidate if candidate and os.path.isfile(os.path.join(candidate, "go.mod")) else None


def main() -> int:
    try:
        payload = json.load(sys.stdin)
    except Exception:
        return 0  # malformed payload: never block the edit

    file_path = (payload.get("tool_input") or {}).get("file_path", "")
    if not file_path or not file_path.endswith(".go"):
        return 0

    mcp_dir = find_mcp_dir(file_path)
    if not mcp_dir:
        return 0

    for cmd in (["go", "build", "./..."], ["go", "vet", "./..."]):
        try:
            res = subprocess.run(cmd, cwd=mcp_dir, capture_output=True, text=True)
        except FileNotFoundError:
            return 0  # go not on PATH: don't block
        if res.returncode != 0:
            sys.stderr.write(
                f"`{' '.join(cmd)}` failed in mcp-server/ after editing "
                f"{os.path.basename(file_path)}:\n{res.stdout}{res.stderr}"
            )
            return 2

    print("go build & go vet OK (mcp-server/)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
