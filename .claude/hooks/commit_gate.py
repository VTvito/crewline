#!/usr/bin/env python3
"""PreToolUse hook: run the residue gate (tools/scrub-check.ps1) before a
`git commit` issued through the Bash or PowerShell tool, so a denylisted term is
caught before it enters the history rather than later in CI.

Reads the Claude Code hook payload from stdin (JSON with tool_input.command).
- Not a `git commit`                  -> exit 0 (no-op).
- Gate clean                          -> exit 0.
- Residues found                      -> exit 2: the commit is blocked and the
                                         offending lines go back to the model.
- Gate could not run (no PowerShell,
  timeout, missing denylist)          -> exit 1: the commit goes through with a
                                         warning; CI still runs the gate.

The gate scans the working tree, not the index: a term that is staged but
already removed from the file on disk is not seen here.
"""
import json
import os
import re
import shutil
import subprocess
import sys

# `git commit`, also with global options in between (`git -C dir commit`,
# `git -c k=v commit`), but not `git commit-tree` or `git log --grep commit`.
_ARG = r"""(?:"[^"]*"|'[^']*'|[^\s;&|]+)"""
GIT_COMMIT = re.compile(
    rf"""\bgit(?:\.exe)?["']?(?:\s+-[cC]\s+{_ARG}|\s+--?[\w-]+(?:={_ARG})?)*\s+commit(?![\w-])"""
)
TIMEOUT_S = 45
MAX_LINES = 40


def main() -> int:
    try:
        payload = json.load(sys.stdin)
    except Exception:
        return 0  # malformed payload: never block

    command = (payload.get("tool_input") or {}).get("command") or ""
    if not GIT_COMMIT.search(command):
        return 0

    root = os.environ.get("CLAUDE_PROJECT_DIR") or os.getcwd()
    script = os.path.join(root, "tools", "scrub-check.ps1")
    shell = shutil.which("pwsh") or shutil.which("powershell")
    if not shell or not os.path.isfile(script):
        sys.stderr.write("Residue gate skipped: PowerShell or tools/scrub-check.ps1 not found.\n")
        return 1

    try:
        res = subprocess.run(
            [shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script],
            cwd=root, capture_output=True, text=True, errors="replace", timeout=TIMEOUT_S,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        sys.stderr.write(f"Residue gate skipped: {type(exc).__name__}.\n")
        return 1

    if res.returncode == 0:
        return 0
    output = "\n".join((res.stdout + res.stderr).strip().splitlines()[:MAX_LINES])
    # The script prints FOUND only for real hits; PowerShell also exits 1 when it
    # fails to start, and that must not read as a residue.
    if res.returncode == 1 and "FOUND" in res.stdout:
        sys.stderr.write(f"Commit blocked by the residue gate (tools/scrub-check.ps1):\n{output}\n")
        return 2
    sys.stderr.write(f"Residue gate could not run (exit {res.returncode}):\n{output}\n")
    return 1


if __name__ == "__main__":
    sys.exit(main())
