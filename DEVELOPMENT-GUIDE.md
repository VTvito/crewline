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
- Azure OpenAI API Key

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

1. **Read copilot-instructions.md** (in `.github/`)
   - Understanding: Architecture, tools, critical fixes
   
2. **Review AUDIT-FINDINGS.md**
   - What was fixed in last audit
   - Code patterns to follow

3. **Check CHANGELOG.md**
   - Recent changes and their impact

4. **Run tests** to ensure baseline works
   ```bash
   .\test-fix-validation.ps1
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

**Create test scenario** in `test-fix-validation.ps1`:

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

**Update `.github/copilot-instructions.md`**:
- Add to tool list
- Provide code example
- Document parameters
- Show expected response

### Step 4: Submit

```bash
git add mcp-server/mcp_hr_server.go test-fix-validation.ps1 .github/copilot-instructions.md
git commit -m "feat(mcp): add new_tool_name - does X,Y,Z"
git push
```

---

## 🎨 Modifying System Prompt

### Where It Lives
**File**: `flask-agent/SYSTEM_PROMPT.md` (258 lines, 9 examples)

### How to Modify

1. **Edit the prompt** in `flask-agent/SYSTEM_PROMPT.md`
   - Keep it concise (< 300 lines)
   - Use clear examples
   - Document edge cases

2. **Test token impact**
   ```bash
   .\test-context-condensation.ps1
   ```
   - Should show token count metrics
   - Goal: < 5,000 tokens per conversation

3. **Run full flow test**
   ```bash
   .\test-full-flow.ps1
   ```
   - Verify AI still responds correctly

4. **Commit**
   ```bash
   git commit -m "docs(prompt): improve [section name] - reduces tokens by X%"
   ```

---

## 🧪 Running Tests

### Test Suite Overview

| Test | Purpose | Time | Command |
|------|---------|------|---------|
| `test-fix-validation.ps1` | Verify critical fixes | 2min | `.\test-fix-validation.ps1` |
| `test-context-retention.ps1` | Multi-turn conversations | 3min | `.\test-context-retention.ps1` |
| `test-context-condensation.ps1` | Token metrics | 1min | `.\test-context-condensation.ps1` |

### Expected Results
```
test-fix-validation.ps1 ......... 5/5 PASS (100%)
test-context-retention.ps1 ...... 6/6 PASS (100%)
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

**How to measure**:
```bash
.\test-context-condensation.ps1
# Look for: "Token reduction: X%"
```

### Response Time Optimization

**Baseline**: < 5s for skill gap analysis

**Bottlenecks** (in order of impact):
1. Azure OpenAI latency (~2s)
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
| `.github/copilot-instructions.md` | AI context | Adding features, updating architecture |
| `AUDIT-FINDINGS.md` | What was fixed | Reference for code patterns |
| `mcp-server/mcp_hr_server.go` | Business logic | Adding/modifying tools |
| `flask-agent/app.py` | API endpoints | Adding/modifying endpoints |
| `flask-agent/SYSTEM_PROMPT.md` | LLM instructions | Improving AI responses |
| `test-fix-validation.ps1` | Critical tests | Adding regression tests |

---

## ❓ Common Tasks

### "I want to add a new employee filter"
1. Edit `search_employees` tool in `mcp_hr_server.go`
2. Add filter logic
3. Test with `test-fix-validation.ps1`
4. Commit

### "I want to improve AI responses"
1. Edit `SYSTEM_PROMPT.md`
2. Run `test-context-condensation.ps1` to measure impact
3. Test conversationally
4. Commit

### "I want to debug a tool call"
1. Add logging in handler function
2. Run `.\start-demo.ps1`
3. Make request via browser
4. Check terminal output

### "I want to add a new test scenario"
1. Edit `test-fix-validation.ps1`
2. Add scenario (copy/paste existing pattern)
3. Run test
4. Commit

---

## 🎓 Learning Resources

**In this repo**:
- `.github/copilot-instructions.md` - Architecture & tools
- `README.md` - Quick start
- `docs/ARCHITETTURA-MEMORIE-E-FLUSSO.md` - Deep dive on sessions
- `docs/SYSTEM-PROMPT-EXPLAINED.md` - Prompt engineering

**External**:
- [MCP Specification](https://modelcontextprotocol.io) - Protocol details
- [Azure OpenAI Function Calling](https://learn.microsoft.com/en-us/azure/ai-services/openai/how-to/function-calling)
- [Go Concurrency](https://golang.org/ref/spec#Goroutines) - Goroutine patterns

---

## 📞 Support

- **Questions about architecture?** → Read `.github/copilot-instructions.md`
- **Questions about tools?** → Read tool comments in `mcp_hr_server.go`
- **Questions about testing?** → Read test file headers
- **Questions about deployment?** → Read this guide's "Deployment" section

---

**Happy coding! 🚀**
