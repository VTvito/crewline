# 🛠️ Development Guide - For Future Contributors & AI Agents

**Purpose**: How to add features, fix bugs, and extend the HR Skills Platform  
**Audience**: Developers, AI assistants, future contributors  
**Last Updated**: November 17, 2025

---

## 🚀 Getting Started

### Prerequisites
- Go 1.20+
- Python 3.8+
- Docker & Docker Compose
- An LLM API key — either OpenAI-compatible (`OPENAI_API_KEY`) or OpenRouter
  (`OPENROUTER_API_KEY`); select the provider via `LLM_PROVIDER`

### Quick Setup
```bash
git clone <repo>
cd skillmatch

# Setup Python
cd flask-agent
python -m venv venv
.\venv\Scripts\Activate.ps1
pip install -r requirements.txt

# Setup Go
cd ../mcp-server
go mod tidy

# Start services
cd ..
.\start-demo.ps1
```

---

## 📋 Development Workflow

### Before Starting Work

1. **Read `CLAUDE.md`** (repo root)
   - Architecture, tools, conventions, and gotchas

2. **Run tests** to ensure baseline works
   ```bash
   .\test-full-flow.ps1
   .\test-context-retention.ps1
   ```

---

## 🛠️ Adding a New MCP Tool

### Step 1: Define Tool in Go

**File**: `mcp-server/mcp_hr_server.go`

```go
// 1. Add to tool list (line ~300)
tools := []Tool{
    {
        Name:        "new_tool_name",
        Description: "What this tool does",
        Parameters: []Param{
            {Name: "param1", Type: "string", Required: true},
            {Name: "param2", Type: "number", Required: false},
        },
    },
    // ... existing tools
}

// 2. Add handler function (line ~700+)
func (ctx *HRContext) HandleNewTool(sessionID string, params map[string]interface{}) ToolResponse {
    // Input validation
    param1, ok := params["param1"].(string)
    if !ok {
        return ToolResponse{Success: false, Error: "param1 required and must be string"}
    }
    
    // Business logic
    result := performLogic(param1)
    
    // Return response
    return ToolResponse{
        Success: true,
        Result: map[string]interface{}{
            "data": result,
            "count": len(result),
        },
    }
}

// 3. Wire in main handler (line ~600)
case "new_tool_name":
    return ctx.HandleNewTool(sessionID, request.Params)
```

### Step 2: Test Tool

**Create a test scenario** (e.g. in `test-full-flow.ps1`):

```powershell
# 2️⃣ Test new tool
$response = Invoke-WebRequest -Uri "http://localhost:8083/tool" `
    -Method POST `
    -Body (ConvertTo-Json @{
        tool = "new_tool_name"
        params = @{ param1 = "test" }
    }) `
    -ContentType "application/json"

$result = $response.Content | ConvertFrom-Json
if ($result.success) {
    Write-Host "✅ New tool working" -ForegroundColor Green
} else {
    Write-Host "❌ Tool failed: $($result.error)" -ForegroundColor Red
}
```

### Step 3: Document Tool

**Update `CLAUDE.md`** (and any tool docs):
- Add to tool list
- Provide code example
- Document parameters
- Show expected response

### Step 4: Submit

```bash
git add mcp-server/mcp_hr_server.go CLAUDE.md
git commit -m "feat(mcp): add new_tool_name - does X,Y,Z"
git push
```

---

## 🎨 Modifying System Prompt

### Where It Lives
**File**: `flask-agent/SYSTEM_PROMPT.md` (404 lines, 9 examples)

### How to Modify

1. **Edit the prompt** in `flask-agent/SYSTEM_PROMPT.md`
   - Keep it concise (< 450 lines)
   - Use clear examples
   - Document edge cases

2. **Run full flow test**
   ```bash
   .\test-full-flow.ps1
   ```
   - Verify AI still responds correctly
   - Watch the Flask logs for token/context size (goal: < 5,000 tokens/conversation)

3. **Commit**
   ```bash
   git commit -m "docs(prompt): improve [section name] - reduces tokens by X%"
   ```

---

## 🧪 Running Tests

### Test Suite Overview

| Test | Purpose | Command |
|------|---------|---------|
| `test-full-flow.ps1` | End-to-end chat + tool flow | `.\test-full-flow.ps1` |
| `test-context-retention.ps1` | Multi-turn conversations | `.\test-context-retention.ps1` |
| `test-ui-behavior.ps1` | UI behaviour checks | `.\test-ui-behavior.ps1` |

### Expected Results
```
test-full-flow.ps1 .............. PASS
test-context-retention.ps1 ...... PASS
```

### If Tests Fail

1. **Check services running**
   ```bash
   curl http://localhost:5000/health
   curl http://localhost:8083/health
   curl http://localhost:8080/api/health
   ```

2. **Review error logs**
   - Flask: Check console output in terminal
   - Go: Check terminal for "ERROR" messages
   - Microcks: Check `http://localhost:8080` UI

3. **Restart services**
   ```bash
   .\stop-demo.ps1
   .\start-demo.ps1
   ```

---

## 🔧 Refactoring & Code Quality

### Python Code

1. **Format with Black**
   ```bash
   cd flask-agent
   python -m black .
   ```

2. **Lint with Pylint**
   ```bash
   python -m pylint *.py --exit-zero
   ```

3. **Type check with Mypy**
   ```bash
   python -m mypy . --ignore-missing-imports
   ```

### Go Code

1. **Format**
   ```bash
   cd mcp-server
   go fmt ./...
   ```

2. **Vet**
   ```bash
   go vet ./...
   ```

3. **Build**
   ```bash
   go build .
   ```

---

## 🐛 Debugging Tips

### Flask Agent Issues

**Check session persistence**:
```python
# In flask-agent/app.py, add logging
logger.info(f"Session ID: {session.get('mcp_session_id')}")
logger.info(f"History length: {len(session.get('conversation_history', []))}")
```

**Check MCP communication**:
```python
# In mcp_client.py
mcp_response = self.call_tool("tool_name", params)
print(f"MCP Response: {mcp_response}")
```

### MCP Server Issues

**Enable verbose logging**:
```bash
cd mcp-server
go run . hrserver 2>&1 | tee server.log
```

**Check session storage**:
- Add debug print in `handleChat()` function
- Verify sessions are being stored

### Frontend Issues

**Check DevTools**:
- Network tab: Monitor `/chat` requests
- Console: Look for JavaScript errors
- Application: Check session cookies

---

## 📊 Performance Optimization

### Token Optimization (Goal: -10% per update)

**Current baseline**: -10.3% achieved ✅

**Techniques**:
1. Client-side filtering (44 employees → 10)
2. Session condensation (4,572 → 492 tokens)
3. Prompt compression
4. Context window management

**How to measure**: run with debug logging and watch the Flask console — the
agent logs conversation/context sizes per request (look for the token/history
debug lines).

### Response Time Optimization

**Baseline**: < 5s for skill gap analysis

**Bottlenecks** (in order of impact):
1. LLM latency (~2s; varies by provider/model — OpenRouter routing adds a small hop)
2. MCP tool execution (~1-2s)
3. Flask routing (~100ms)
4. Frontend rendering (~200ms)

**Optimization tips**:
- Add request caching
- Batch tool calls
- Use streaming responses

---

## 🚀 Deployment

### Local Development
```bash
.\start-demo.ps1  # Starts all 3 services
```

### Production Checklist

- [ ] Set `SESSION_COOKIE_SECURE=True` (requires HTTPS)
- [ ] Generate random `FLASK_SECRET_KEY`
- [ ] Update `MCP_SERVER_URL` to production
- [ ] Use Azure Key Vault for API keys
- [ ] Enable HTTPS/TLS
- [ ] Setup monitoring & logging
- [ ] Configure auto-scaling (if cloud)

---

## 📝 Commit Message Format

```
type(scope): short description

Longer explanation if needed.
- Bullet point for details
- Another detail

Relates to: #123 (if applicable)
```

**Types**: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `chore`

**Examples**:
```
feat(mcp): add analyze_skill_gap tool - returns top 5 candidates
fix(session): prevent memory leak with cleanup goroutine (runs every 30min)
docs(readme): add quick start guide
perf(tokens): reduce context by 89% with session condensation (-10.3%)
```

---

## 🔗 Key Files to Know

| File | Purpose | When to Edit |
|------|---------|--------------|
| `CLAUDE.md` | AI context / architecture | Adding features, updating architecture |
| `mcp-server/mcp_hr_server.go` | Business logic | Adding/modifying tools |
| `flask-agent/app.py` | API endpoints | Adding/modifying endpoints |
| `flask-agent/SYSTEM_PROMPT.md` | LLM instructions | Improving AI responses |
| `test-full-flow.ps1` | End-to-end test | Adding regression tests |

---

## ❓ Common Tasks

### "I want to add a new employee filter"
1. Edit `search_employees` tool in `mcp_hr_server.go`
2. Add filter logic
3. Test with `test-full-flow.ps1`
4. Commit

### "I want to improve AI responses"
1. Edit `SYSTEM_PROMPT.md`
2. Run `test-full-flow.ps1` and check the Flask logs for token/context impact
3. Test conversationally
4. Commit

### "I want to debug a tool call"
1. Add logging in handler function
2. Run `.\start-demo.ps1`
3. Make request via browser
4. Check terminal output

### "I want to add a new test scenario"
1. Edit a test script (e.g. `test-full-flow.ps1`)
2. Add scenario (copy/paste existing pattern)
3. Run test
4. Commit

---

## 🎓 Learning Resources

**In this repo**:
- `CLAUDE.md` - Architecture, tools & conventions
- `README.md` - Quick start
- `docs/ARCHITETTURA-MEMORIE-E-FLUSSO.md` - Deep dive on sessions
- `docs/SYSTEM-PROMPT-EXPLAINED.md` - Prompt engineering

**External**:
- [MCP Specification](https://modelcontextprotocol.io) - Protocol details
- [OpenAI Function/Tool Calling](https://platform.openai.com/docs/guides/function-calling) - Tool-call format used here
- [OpenRouter Docs](https://openrouter.ai/docs) - Multi-model gateway, model ids, `/models` catalog
- [Go Concurrency](https://golang.org/ref/spec#Goroutines) - Goroutine patterns

---

## 📞 Support

- **Questions about architecture?** → Read `CLAUDE.md`
- **Questions about tools?** → Read tool comments in `mcp_hr_server.go`
- **Questions about testing?** → Read test file headers
- **Questions about deployment?** → Read this guide's "Deployment" section

---

**Happy coding! 🚀**
