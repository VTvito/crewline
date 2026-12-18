**What this changes**

**Why**

**Checks run** (CI runs all of these too)
- [ ] `go build ./... && go vet ./... && go test ./...` in `staffing-api/` and `mcp-server/`, `gofmt -l` clean
- [ ] `python -m pytest flask-agent/tests -q`
- [ ] `node tools/ui-eval/eval.mjs --mock` (only if the UI changed)
- [ ] `tools/scrub-check.ps1` exits 0
- [ ] Docs updated if behaviour or configuration changed

**Notes for the reviewer**
New or changed tool? Say whether it is `mutating` and what the confirmation card
shows. No API keys, no personal data in the diff.
