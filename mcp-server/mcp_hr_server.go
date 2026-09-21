package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Configuration
// ============================================================================

// Config holds the runtime settings of the tool server (all from env).
type Config struct {
	HRAPIURL          string        // base URL of the stateful hr-api REST service
	HRAPIToken        string        // HR_API_TOKEN: sent as X-Agent-Token on writes to hr-api
	SharedToken       string        // MCP_SHARED_TOKEN: when set, /execute_tool requires X-Agent-Token
	MaxSessions       int           // MAX_SESSIONS: cap on in-memory sessions (LRU eviction)
	SessionTTL        time.Duration // SESSION_TTL_MIN: idle sessions older than this are dropped
	MaxSessionResults int           // MAX_SESSION_RESULTS: cap on cached search/tender results per session
}

// getenvDefault returns the value of the environment variable named key,
// or fallback if the variable is unset or empty.
func getenvDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// getenvInt parses an integer env var, falling back on unset/invalid values.
func getenvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
		log.Printf("⚠️  %s=%q is not a positive integer, using default %d", key, v, fallback)
	}
	return fallback
}

// configFromEnv builds the Config from the process environment.
func configFromEnv() Config {
	return Config{
		HRAPIURL:          getenvDefault("HR_API_URL", "http://localhost:8080"),
		HRAPIToken:        os.Getenv("HR_API_TOKEN"),
		SharedToken:       os.Getenv("MCP_SHARED_TOKEN"),
		MaxSessions:       getenvInt("MAX_SESSIONS", 500),
		SessionTTL:        time.Duration(getenvInt("SESSION_TTL_MIN", 120)) * time.Minute,
		MaxSessionResults: getenvInt("MAX_SESSION_RESULTS", 50),
	}
}

// ============================================================================
// Tool contract (what /list_tools and /execute_tool exchange with Flask)
// ============================================================================

// Tool represents a tool definition exposed to the orchestrator.
type Tool struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Parameters  []Param `json:"parameters"`
	// Mutating marks tools that create or modify data. The Flask agent uses
	// this flag to require explicit human-in-the-loop confirmation before the
	// tool is executed.
	Mutating bool `json:"mutating,omitempty"`
}

// Param represents a tool parameter. Description/Enum/Format/Example are
// forwarded by the Flask schema converter so the model receives a rich JSON
// schema instead of a bare type.
type Param struct {
	Name        string      `json:"name"`
	Type        string      `json:"type"`
	Required    bool        `json:"required"`
	Description string      `json:"description,omitempty"`
	Enum        []string    `json:"enum,omitempty"`
	Format      string      `json:"format,omitempty"`
	Example     interface{} `json:"example,omitempty"`
	// Items optionally describes the JSON-Schema of each element for array
	// params. When set, the Flask tool converter forwards it verbatim so the
	// model receives the real element shape (e.g. array-of-objects) instead of
	// defaulting to array-of-strings.
	Items map[string]interface{} `json:"items,omitempty"`
}

// ToolRequest represents a tool execution request.
type ToolRequest struct {
	Tool   string                 `json:"tool"`
	Params map[string]interface{} `json:"params"`
}

// ToolResponse represents a tool execution response. Code is set on every
// failure to one of the Code* constants so callers can branch without
// parsing the error text.
type ToolResponse struct {
	Success bool        `json:"success"`
	Result  interface{} `json:"result,omitempty"`
	Error   string      `json:"error,omitempty"`
	Code    string      `json:"code,omitempty"`
}

// Error codes returned in ToolResponse.Code.
const (
	CodeValidation   = "validation_error"
	CodeNotFound     = "not_found"
	CodeUpstream     = "upstream_error"
	CodeUnauthorized = "unauthorized"
	CodeUnknownTool  = "unknown_tool"
	CodeInternal     = "internal"
)

func fail(code, msg string) ToolResponse {
	return ToolResponse{Success: false, Error: msg, Code: code}
}

func failf(code, format string, args ...interface{}) ToolResponse {
	return fail(code, fmt.Sprintf(format, args...))
}

func succeed(result interface{}) ToolResponse {
	return ToolResponse{Success: true, Result: result}
}

// ============================================================================
// Session memory
// ============================================================================

// Session is the per-conversation tool memory: defined projects plus the last
// tender list and the last employee search, so the orchestrator can resolve
// references such as "the third tender" across turns.
type Session struct {
	ID                 string                   `json:"id"`
	Projects           map[string]Project       `json:"projects"`
	LastQueriedTenders []map[string]interface{} `json:"last_queried_tenders"`
	LastSearchResults  []map[string]interface{} `json:"last_search_results"`
	CreatedAt          time.Time                `json:"created_at"`
	LastActivity       time.Time                `json:"last_activity"`
}

// Project represents a project/tender with required roles.
type Project struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Roles       []Role    `json:"roles"`
	CreatedAt   time.Time `json:"created_at"`
}

// Role represents a required role with skills and experience.
type Role struct {
	Title          string   `json:"title"`
	Seniority      string   `json:"seniority,omitempty"`
	Skills         []string `json:"skills"`
	YearsExp       int      `json:"years_exp,omitempty"`
	Certifications []string `json:"certifications,omitempty"`
}

// HRServer is the tool server: config, thread-safe session memory and the
// HTTP client used to reach hr-api.
type HRServer struct {
	cfg      Config
	mu       sync.RWMutex
	sessions map[string]*Session
	client   *http.Client
}

// NewHRServer initializes the tool server.
func NewHRServer(cfg Config) *HRServer {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 500
	}
	if cfg.MaxSessionResults <= 0 {
		cfg.MaxSessionResults = 50
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 120 * time.Minute
	}
	return &HRServer{
		cfg:      cfg,
		sessions: make(map[string]*Session),
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

// getOrCreateLocked returns the session, creating it (and evicting the
// least-recently-active one when the cap is reached). Caller holds s.mu.
func (s *HRServer) getOrCreateLocked(sessionID string) *Session {
	if sess, ok := s.sessions[sessionID]; ok {
		return sess
	}
	for len(s.sessions) >= s.cfg.MaxSessions {
		s.evictOldestLocked()
	}
	now := time.Now()
	sess := &Session{
		ID:                 sessionID,
		Projects:           make(map[string]Project),
		LastQueriedTenders: []map[string]interface{}{},
		LastSearchResults:  []map[string]interface{}{},
		CreatedAt:          now,
		LastActivity:       now,
	}
	s.sessions[sessionID] = sess
	return sess
}

// evictOldestLocked removes the least-recently-active session. Caller holds s.mu.
func (s *HRServer) evictOldestLocked() {
	var oldestID string
	var oldest time.Time
	for id, sess := range s.sessions {
		if oldestID == "" || sess.LastActivity.Before(oldest) {
			oldestID, oldest = id, sess.LastActivity
		}
	}
	if oldestID != "" {
		delete(s.sessions, oldestID)
		log.Printf("🧹 Session cap (%d) reached: evicted least-recently-active session %s", s.cfg.MaxSessions, oldestID)
	}
}

// updateSession runs fn on the session (creating it if needed) under the
// write lock and bumps its activity timestamp.
func (s *HRServer) updateSession(sessionID string, fn func(*Session)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.getOrCreateLocked(sessionID)
	fn(sess)
	sess.LastActivity = time.Now()
}

// sessionJSON returns the encoded session, or found=false when unknown.
func (s *HRServer) sessionJSON(sessionID string) ([]byte, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, false
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return nil, false
	}
	return raw, true
}

// sessionCount returns the number of live sessions.
func (s *HRServer) sessionCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// capList truncates a result list to the configured per-session cap.
func (s *HRServer) capList(items []map[string]interface{}) []map[string]interface{} {
	if len(items) > s.cfg.MaxSessionResults {
		return items[:s.cfg.MaxSessionResults]
	}
	return items
}

// saveSearchResults stores the last employee search in the session.
func (s *HRServer) saveSearchResults(sessionID string, results []map[string]interface{}) {
	capped := s.capList(results)
	s.updateSession(sessionID, func(sess *Session) { sess.LastSearchResults = capped })
	log.Printf("💾 Saved %d/%d search results to session %s", len(capped), len(results), sessionID)
}

// saveTenders stores the last tender list in the session.
func (s *HRServer) saveTenders(sessionID string, tenders []map[string]interface{}) {
	capped := s.capList(tenders)
	s.updateSession(sessionID, func(sess *Session) { sess.LastQueriedTenders = capped })
	log.Printf("💾 Saved %d/%d gare to session %s", len(capped), len(tenders), sessionID)
}

// cleanupIdleSessions drops sessions idle for longer than the TTL and
// returns how many were removed.
func (s *HRServer) cleanupIdleSessions(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted := 0
	for id, sess := range s.sessions {
		if now.Sub(sess.LastActivity) > s.cfg.SessionTTL {
			delete(s.sessions, id)
			deleted++
		}
	}
	return deleted
}

// startSessionCleanup starts a background goroutine that periodically drops
// sessions idle for longer than SESSION_TTL_MIN.
func (s *HRServer) startSessionCleanup() {
	interval := s.cfg.SessionTTL / 4
	if interval < time.Minute {
		interval = time.Minute
	}
	if interval > 30*time.Minute {
		interval = 30 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			if deleted := s.cleanupIdleSessions(time.Now()); deleted > 0 {
				log.Printf("🧹 Session cleanup: deleted %d idle sessions, %d remaining", deleted, s.sessionCount())
			}
		}
	}()
}

// ============================================================================
// HTTP handlers
// ============================================================================

// routes builds the HTTP mux (shared by main and tests).
func (s *HRServer) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/context", s.handleContext)
	mux.HandleFunc("/context/", s.handleContext)
	mux.HandleFunc("/list_tools", s.handleListTools)
	mux.HandleFunc("/execute_tool", s.handleToolExecution)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, body interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// handleHealth reports liveness plus the tool and session counts.
func (s *HRServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "ok",
		"tools_count": len(toolDefinitions()),
		"sessions":    s.sessionCount(),
	})
}

// handleContext returns one session's memory (?session_id= or
// /context/session/<id>) or an overview of all sessions. Unknown sessions
// are NOT created here: reads return 404 {"error":"unknown session"}.
func (s *HRServer) handleContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	// Session context caches employee data (names, roles, availability) and, with
	// no session id, the list of live session ids. It is as sensitive as a tool
	// result, so it needs the same token.
	if !s.authorized(r) {
		log.Printf("🔒 Rejected /context call without a valid X-Agent-Token")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or invalid X-Agent-Token"})
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" && strings.HasPrefix(r.URL.Path, "/context/session/") {
		sessionID = strings.TrimPrefix(r.URL.Path, "/context/session/")
	}

	if sessionID != "" {
		raw, found := s.sessionJSON(sessionID)
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown session"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}

	s.mu.RLock()
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	sort.Strings(ids)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total_sessions": len(ids),
		"sessions":       ids,
	})
}

// handleListTools implements tool discovery.
func (s *HRServer) handleListTools(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{"tools": toolDefinitions()})
}

// authorized checks the shared secret. When MCP_SHARED_TOKEN is unset every
// caller is accepted (local dev); otherwise X-Agent-Token must match.
func (s *HRServer) authorized(r *http.Request) bool {
	if s.cfg.SharedToken == "" {
		return true
	}
	got := r.Header.Get("X-Agent-Token")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.SharedToken)) == 1
}

// handleToolExecution routes tool requests to the appropriate handler.
// Tool-level failures are always HTTP 200 with success:false + code (the
// Flask client expects 200); only a missing/invalid shared token is 401.
func (s *HRServer) handleToolExecution(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, fail(CodeValidation, "method not allowed"))
		return
	}
	if !s.authorized(r) {
		log.Printf("🔒 Rejected /execute_tool call without a valid X-Agent-Token")
		writeJSON(w, http.StatusUnauthorized, fail(CodeUnauthorized, "missing or invalid X-Agent-Token"))
		return
	}

	var req ToolRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, failf(CodeValidation, "invalid request body: %v", err))
		return
	}
	if req.Params == nil {
		req.Params = map[string]interface{}{}
	}

	log.Printf("📞 Tool execution request: %s params=%s", req.Tool, redactParams(req.Params))

	response := s.dispatch(req.Tool, req.Params)
	if !response.Success && response.Code == "" {
		response.Code = CodeInternal
	}

	if response.Success {
		log.Printf("✅ Tool '%s' executed successfully", req.Tool)
	} else {
		log.Printf("❌ Tool '%s' failed [%s]: %s", req.Tool, response.Code, response.Error)
	}
	writeJSON(w, http.StatusOK, response)
}

// dispatch maps a tool name to its handler.
func (s *HRServer) dispatch(tool string, params map[string]interface{}) ToolResponse {
	switch tool {
	case "define_project_requirements":
		return s.toolDefineProject(params)
	case "search_employees":
		return s.toolSearchEmployees(params)
	case "analyze_skill_gap":
		return s.toolAnalyzeSkillGap(params)
	case "get_course_recommendations":
		return s.toolGetCourseRecommendations(params)
	case "list_all_tenders":
		return s.toolListAllTenders(params)
	case "list_incomplete_tenders":
		return s.toolListIncompleteTenders(params)
	case "get_employee_by_name":
		return s.toolGetEmployeeByName(params)
	case "list_job_positions":
		return s.toolListJobPositions(params)
	case "get_job_position_details":
		return s.toolGetJobPositionDetails(params)
	case "list_job_applications":
		return s.toolListJobApplications(params)
	case "create_job_position":
		return s.toolCreateJobPosition(params)
	case "enroll_employees_in_course":
		return s.toolEnrollEmployeesInCourse(params)
	case "update_employee_availability":
		return s.toolUpdateEmployeeAvailability(params)
	case "create_tender":
		return s.toolCreateTender(params)
	case "submit_candidature":
		return s.toolSubmitCandidature(params)
	default:
		return failf(CodeUnknownTool, "Unknown tool: %s", tool)
	}
}

// redactedKeys are parameter names whose values are personal data and must
// not reach the logs.
var redactedKeys = map[string]bool{
	"nome": true, "cognome": true, "nome_completo": true, "email": true, "telefono": true,
}

// redactParams renders params for logging with personal fields masked.
func redactParams(params map[string]interface{}) string {
	safe := make(map[string]interface{}, len(params))
	for k, v := range params {
		if redactedKeys[k] {
			safe[k] = "[redacted]"
		} else {
			safe[k] = v
		}
	}
	raw, err := json.Marshal(safe)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// ============================================================================
// Tool definitions (the single source of truth for the tool contract)
// ============================================================================

var (
	enumUrgenza   = []string{"alta", "media", "bassa"}
	enumPriorita  = []string{"alta", "media", "bassa"}
	enumStatoJob  = []string{"aperta", "chiusa", "sospesa"}
	enumContratto = []string{"tempo_indeterminato", "tempo_determinato", "stage", "consulenza"}
)

// sessionParam is shared by every tool: the orchestrator injects it.
func sessionParam() Param {
	return Param{
		Name: "session_id", Type: "string", Required: true,
		Description: "Conversation session id. Injected automatically by the orchestrator; the model never sets it.",
		Example:     "c1f2a7e0-4b1d-4f3e-9a7c-2d3e4f5a6b7c",
	}
}

// toolDefinitions returns the 15 tools (10 read, 5 mutating) with their
// full parameter contract. Tool and parameter NAMES are part of the contract
// with Flask, the system prompts and the UI: do not rename them.
func toolDefinitions() []Tool {
	return []Tool{
		{
			Name: "define_project_requirements",
			Description: "Save a project's required roles and skills in the session memory so later turns can refer to them " +
				"(e.g. 'find people for this project'). Does not call the HR system and is not persisted beyond the session. " +
				"Returns the saved project with its parsed roles.",
			Parameters: []Param{
				sessionParam(),
				{Name: "project_name", Type: "string", Required: true,
					Description: "Short project name, used as the key in the session memory. Max 200 chars.",
					Example:     "Cloud Migration Q4"},
				{Name: "description", Type: "string", Required: false,
					Description: "Free-text description. If 'roles' is empty, technology keywords are extracted from it as skills. Max 2000 chars.",
					Example:     "Migrate the core banking platform to Azure with Kubernetes and Terraform"},
				{Name: "roles", Type: "array", Required: true,
					Description: "Required roles, each with title, seniority, skills and years of experience. Max 50 items.",
					Items: map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"title":     map[string]interface{}{"type": "string", "description": "Role title, e.g. 'Senior Backend Developer'"},
							"seniority": map[string]interface{}{"type": "string", "description": "Seniority level, same scale as the HR skill levels", "enum": []string{"junior", "intermedio", "esperto"}},
							"skills":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Required skills for the role"},
							"years_exp": map[string]interface{}{"type": "integer", "description": "Years of experience required"},
						},
						"required": []string{"title", "skills"},
					}},
			},
		},
		{
			Name: "search_employees",
			Description: "Search employees in the HR database by skills, availability and/or role. Use for questions like " +
				"'who knows Kubernetes' or 'available DevOps engineers'. With no filters it returns ALL employees. " +
				"Matching is case-insensitive and an employee matches when they hold ANY of the listed skills. " +
				"Returns the full employee records (id, name, role, skills with level, certifications, availability) " +
				"and saves a condensed copy in the session memory for later references.",
			Parameters: []Param{
				sessionParam(),
				{Name: "skills", Type: "array", Required: false,
					Description: "Skill names to match (ANY of them). Empty or omitted = no skill filter. Max 50 items.",
					Example:     []string{"Kubernetes", "Azure"}},
				{Name: "disponibile", Type: "boolean", Required: false,
					Description: "true = only employees currently available; false = only employees already assigned. Omit to get both.",
					Example:     true},
				{Name: "ruolo", Type: "string", Required: false,
					Description: "Exact role title as stored in HR (case-insensitive), e.g. 'DevOps Engineer' or 'Cloud Architect'.",
					Example:     "DevOps Engineer"},
			},
		},
		{
			Name: "analyze_skill_gap",
			Description: "Analyse the staffing coverage of one tender (gara): whether it is fully covered, which required skills " +
				"are missing, up to 10 internal employees ranked by how many required skills they hold, and training courses " +
				"for the first missing skill. Use for questions about gaps, coverage or staffing of a specific tender. " +
				"Requires the tender id: call list_all_tenders or list_incomplete_tenders first if you only know the name.",
			Parameters: []Param{
				sessionParam(),
				{Name: "tender_id", Type: "string", Required: true,
					Description: "Tender identifier in the format TENDER-YYYY-NNN.",
					Format:      "TENDER-YYYY-NNN", Example: "TENDER-2026-001"},
			},
		},
		{
			Name: "get_course_recommendations",
			Description: "Find training courses in the catalog that teach a given skill (substring match on the course's target " +
				"skill and name). Use for 'which course for X' or to plan upskilling. Returns the matching courses with " +
				"duration, cost, entry level, certification and upcoming sessions.",
			Parameters: []Param{
				sessionParam(),
				{Name: "competenza_mancante", Type: "string", Required: true,
					Description: "Skill to acquire, e.g. 'Kubernetes' or 'Azure'. Max 200 chars.",
					Example:     "Kubernetes"},
			},
		},
		{
			Name: "list_all_tenders",
			Description: "List every tender (gara) in the planning system regardless of state or coverage, with required skills, " +
				"assigned resources and coverage status. Use for overviews or when the user refers to tenders by position " +
				"('the second one'). The list is saved in the session memory for later references.",
			Parameters: []Param{sessionParam()},
		},
		{
			Name: "list_incomplete_tenders",
			Description: "List only the tenders whose coverage is incomplete (stato_copertura.coperto = false), i.e. those with " +
				"open staffing gaps. Use for prioritisation questions such as 'which tenders still need people'. " +
				"The list is saved in the session memory for later references.",
			Parameters: []Param{sessionParam()},
		},
		{
			Name: "get_employee_by_name",
			Description: "Look up employees by first name and/or last name (exact match, case-insensitive). Use when the user " +
				"names a person. Returns the full record(s): id, email, phone, role, skills, certifications, experience " +
				"and availability. At least one of 'nome' or 'cognome' is required.",
			Parameters: []Param{
				sessionParam(),
				{Name: "nome", Type: "string", Required: false,
					Description: "First name (exact, case-insensitive).", Example: "Mario"},
				{Name: "cognome", Type: "string", Required: false,
					Description: "Last name (exact, case-insensitive).", Example: "Rossi"},
			},
		},
		{
			Name: "list_job_positions",
			Description: "List job positions (recruiting openings), optionally filtered by state and urgency. Use for " +
				"'open positions', 'urgent hires'. Returns id, role, state, urgency, location, salary range and the " +
				"number of applications received.",
			Parameters: []Param{
				sessionParam(),
				{Name: "stato", Type: "string", Required: false,
					Description: "Filter by position state.", Enum: enumStatoJob, Example: "aperta"},
				{Name: "urgenza", Type: "string", Required: false,
					Description: "Filter by hiring urgency.", Enum: enumUrgenza, Example: "alta"},
			},
		},
		{
			Name: "get_job_position_details",
			Description: "Get the full record of one job position by id, including salary range, location, remote policy " +
				"and required skills. Use after list_job_positions when the user asks about a specific opening.",
			Parameters: []Param{
				sessionParam(),
				{Name: "id_job_position", Type: "string", Required: true,
					Description: "Job position identifier in the format JP-YYYY-NNN.",
					Format:      "JP-YYYY-NNN", Example: "JP-2026-003"},
			},
		},
		{
			Name: "list_job_applications",
			Description: "List the applications (candidature) received for one job position, each with match score, state " +
				"and years of experience. Use for 'who applied to' or 'best candidates for' a position.",
			Parameters: []Param{
				sessionParam(),
				{Name: "id_job_position", Type: "string", Required: true,
					Description: "Job position identifier in the format JP-YYYY-NNN.",
					Format:      "JP-YYYY-NNN", Example: "JP-2026-003"},
			},
		},
		// ---- Write tools (mutating, require human-in-the-loop confirmation) ----
		{
			Name: "create_job_position",
			Description: "Open a new job position (recruiting). Use after a skill-gap analysis when no internal employee " +
				"covers a required role. Requires human confirmation. The position is persisted and appears in later " +
				"listings; returns the created record with its new id.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "ruolo", Type: "string", Required: true,
					Description: "Role title of the opening. Max 2000 chars.", Example: "Kubernetes Engineer"},
				{Name: "required_skills", Type: "array", Required: false,
					Description: "Skill names required for the role. Max 50 items.", Example: []string{"Kubernetes", "Helm"}},
				{Name: "sede", Type: "string", Required: false,
					Description: "Office city.", Example: "Roma"},
				{Name: "urgenza", Type: "string", Required: false,
					Description: "Hiring urgency.", Enum: enumUrgenza, Example: "alta"},
				{Name: "contratto", Type: "string", Required: false,
					Description: "Contract type.", Enum: enumContratto, Example: "tempo_indeterminato"},
				{Name: "ral_min", Type: "number", Required: false,
					Description: "Minimum gross annual salary in EUR (0 - 10000000, must be <= ral_max).", Example: 45000},
				{Name: "ral_max", Type: "number", Required: false,
					Description: "Maximum gross annual salary in EUR (0 - 10000000, must be >= ral_min).", Example: 60000},
				{Name: "anni_esperienza_min", Type: "number", Required: false,
					Description: "Minimum years of experience required (0 - 60).", Example: 3},
				{Name: "tender_reference", Type: "string", Required: false,
					Description: "Id of the tender this hire serves, if any.", Format: "TENDER-YYYY-NNN", Example: "TENDER-2026-003"},
				{Name: "descrizione", Type: "string", Required: false,
					Description: "Free-text description of the position. Max 2000 chars.",
					Example:     "Platform engineer for the Kubernetes migration of the tender TENDER-2026-003"},
			},
		},
		{
			Name: "enroll_employees_in_course",
			Description: "Enroll one or more employees in a training course from the catalog. Use after a skill-gap analysis " +
				"to upskill internal people on a missing skill. Requires human confirmation. Returns the enrollment record.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "id_corso", Type: "string", Required: true,
					Description: "Course identifier from the catalog.", Format: "CORSO-<AREA>-NNN", Example: "CORSO-K8S-201"},
				{Name: "dipendenti", Type: "array", Required: true,
					Description: "Employee ids to enroll (1 - 50 items).", Example: []string{"EMP-12345", "EMP-23456"}},
				{Name: "data_inizio", Type: "string", Required: false,
					Description: "Start date of the session to enroll in.", Format: "YYYY-MM-DD", Example: "2026-11-02"},
			},
		},
		{
			Name: "update_employee_availability",
			Description: "Set an employee as assigned to a project (disponibile=false) or free again (disponibile=true), " +
				"optionally with the date they become available and the name of their current project. " +
				"Requires human confirmation. Returns the updated employee record.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "id_dipendente", Type: "string", Required: true,
					Description: "Employee identifier.", Format: "EMP-NNNNN", Example: "EMP-12345"},
				{Name: "disponibile", Type: "boolean", Required: true,
					Description: "true = available for new assignments; false = assigned/busy.", Example: false},
				{Name: "data_disponibilita", Type: "string", Required: false,
					Description: "Date from which the employee is (or will be) available.", Format: "YYYY-MM-DD", Example: "2027-01-15"},
				{Name: "progetto_corrente", Type: "string", Required: false,
					Description: "Name of the project the employee is assigned to. Max 2000 chars.", Example: "Cloud Migration Q4"},
			},
		},
		{
			Name: "create_tender",
			Description: "Register a new tender (gara) in the planning system with its expected date, priority and required " +
				"skills. It starts in state 'pianificata' with no assigned resources. Requires human confirmation. " +
				"Returns the created tender with its new id.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "tender_name", Type: "string", Required: true,
					Description: "Name of the tender. Max 2000 chars.", Example: "Cloud Migration Public Sector"},
				{Name: "data_prevista", Type: "string", Required: false,
					Description: "Expected start date.", Format: "YYYY-MM-DD", Example: "2027-03-01"},
				{Name: "priorita", Type: "string", Required: false,
					Description: "Business priority.", Enum: enumPriorita, Example: "alta"},
				{Name: "ambito", Type: "string", Required: false,
					Description: "Domain / scope of the tender. Max 2000 chars.", Example: "Cloud & DevOps"},
				{Name: "required_skills", Type: "array", Required: false,
					Description: "Skill names required by the tender. Max 50 items.", Example: []string{"Azure", "Terraform"}},
			},
		},
		{
			Name: "submit_candidature",
			Description: "Register an application (candidatura) from an external candidate for an existing job position. " +
				"Requires human confirmation. Returns the created application (initial state 'ricevuta').",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "id_job_position", Type: "string", Required: true,
					Description: "Job position the candidate applies to.", Format: "JP-YYYY-NNN", Example: "JP-2026-003"},
				{Name: "nome_completo", Type: "string", Required: true,
					Description: "Candidate's full name. Max 2000 chars.", Example: "Laura Verdi"},
				{Name: "email", Type: "string", Required: false,
					Description: "Candidate's e-mail address.", Format: "email", Example: "laura.verdi@example.com"},
				{Name: "match_score", Type: "number", Required: false,
					Description: "Estimated fit with the position (0 - 100).", Example: 85},
				{Name: "anni_esperienza", Type: "number", Required: false,
					Description: "Candidate's years of experience (0 - 60).", Example: 7},
			},
		},
	}
}

// ============================================================================
// hr-api client
// ============================================================================

// hrRequest performs an HTTP call to hr-api and decodes a JSON object body.
// idempotencyKey, when non-empty, is sent as the Idempotency-Key header so
// hr-api can replay a duplicate write instead of applying it twice.
func (s *HRServer) hrRequest(method, path string, body map[string]interface{}, idempotencyKey string) (map[string]interface{}, int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, s.cfg.HRAPIURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.HRAPIToken != "" {
		// hr-api requires this on mutating calls when HR_API_TOKEN is set, so a
		// write cannot reach the data layer without passing through this server
		// (and therefore through the human-in-the-loop confirmation gate).
		req.Header.Set("X-Agent-Token", s.cfg.HRAPIToken)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	log.Printf("🔗 hr-api %s %s", method, path)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var out map[string]interface{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, resp.StatusCode, fmt.Errorf("invalid hr-api response: %v", err)
		}
	}
	return out, resp.StatusCode, nil
}

// hrGet is a GET against hr-api.
func (s *HRServer) hrGet(path string) (map[string]interface{}, int, error) {
	return s.hrRequest(http.MethodGet, path, nil, "")
}

// hrErrorMessage extracts the error text hr-api puts in {"error": ...}.
func hrErrorMessage(body map[string]interface{}) string {
	if body != nil {
		if e, ok := body["error"].(string); ok && e != "" {
			return e
		}
	}
	return "unknown error"
}

// upstreamFailure maps an hr-api transport error or non-2xx status to a
// ToolResponse. notFoundMsg, when set, replaces hr-api's own 404 text.
func upstreamFailure(status int, body map[string]interface{}, err error, notFoundMsg string) ToolResponse {
	if err != nil {
		log.Printf("❌ hr-api call failed: %v", err)
		return failf(CodeUpstream, "hr-api call failed: %v", err)
	}
	msg := hrErrorMessage(body)
	log.Printf("⚠️  hr-api returned HTTP %d: %s", status, msg)
	switch {
	case status == http.StatusNotFound:
		if notFoundMsg != "" {
			return fail(CodeNotFound, notFoundMsg)
		}
		return failf(CodeNotFound, "hr-api: %s", msg)
	case status == http.StatusBadRequest:
		return failf(CodeValidation, "hr-api rejected the request (HTTP 400): %s", msg)
	default:
		return failf(CodeUpstream, "hr-api error (HTTP %d): %s", status, msg)
	}
}

// listOf extracts an array-of-objects field from an hr-api response.
func listOf(body map[string]interface{}, key string) ([]map[string]interface{}, bool) {
	raw, ok := body[key].([]interface{})
	if !ok {
		return nil, false
	}
	out := make([]map[string]interface{}, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]interface{}); ok {
			out = append(out, m)
		}
	}
	return out, true
}

// ============================================================================
// Read tools
// ============================================================================

// requireSession extracts the mandatory session_id.
func requireSession(params map[string]interface{}) (string, ToolResponse, bool) {
	sessionID, ok := params["session_id"].(string)
	if !ok || strings.TrimSpace(sessionID) == "" {
		return "", fail(CodeValidation, "session_id parameter required"), false
	}
	return sessionID, ToolResponse{}, true
}

// toolDefineProject saves project requirements to the session context.
func (s *HRServer) toolDefineProject(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	projectName, ok := params["project_name"].(string)
	if !ok || strings.TrimSpace(projectName) == "" {
		return fail(CodeValidation, "project_name parameter required")
	}
	if len(projectName) > 200 {
		return fail(CodeValidation, "project_name: max 200 characters")
	}
	description := getStringOrEmpty(params, "description")
	if len(description) > maxStringLen {
		return failf(CodeValidation, "description: max %d characters", maxStringLen)
	}

	roles := []Role{}
	if rolesData, ok := params["roles"].([]interface{}); ok && len(rolesData) > 0 {
		if len(rolesData) > maxArrayLen {
			return failf(CodeValidation, "roles: max %d items", maxArrayLen)
		}
		for _, roleData := range rolesData {
			roleMap, ok := roleData.(map[string]interface{})
			if !ok {
				continue
			}
			role := Role{
				Title:     getStringOrEmpty(roleMap, "title"),
				Seniority: getStringOrEmpty(roleMap, "seniority"),
			}
			if skillsData, ok := roleMap["skills"].([]interface{}); ok {
				for _, skill := range skillsData {
					if skillStr, ok := skill.(string); ok {
						role.Skills = append(role.Skills, skillStr)
					}
				}
			}
			if yearsExp, ok := roleMap["years_exp"].(float64); ok {
				role.YearsExp = int(yearsExp)
			}
			roles = append(roles, role)
		}
	} else if description != "" {
		// Fallback: extract skills from the description (keyword heuristic).
		if skills := extractSkillsFromText(description); len(skills) > 0 {
			roles = append(roles, Role{Title: "Role from Description", Skills: skills})
		}
	}

	if len(roles) == 0 {
		return fail(CodeValidation, "roles parameter required or description must contain skills")
	}

	project := Project{
		Name:        projectName,
		Description: description,
		Roles:       roles,
		CreatedAt:   time.Now(),
	}
	s.updateSession(sessionID, func(sess *Session) { sess.Projects[projectName] = project })

	totalSkills := 0
	for _, role := range roles {
		totalSkills += len(role.Skills)
	}
	log.Printf("✅ Project '%s' saved for session %s with %d role(s) and %d total skill(s)",
		projectName, sessionID, len(roles), totalSkills)

	return succeed(map[string]interface{}{
		"message":      fmt.Sprintf("Progetto '%s' salvato con successo", projectName),
		"project_name": projectName,
		"roles_count":  len(roles),
		"roles":        roles,
	})
}

// toolSearchEmployees searches employees via the hr-api employees endpoint.
func (s *HRServer) toolSearchEmployees(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}

	skills := []string{}
	if skillsData, ok := params["skills"].([]interface{}); ok {
		for _, skill := range skillsData {
			if skillStr, ok := skill.(string); ok && strings.TrimSpace(skillStr) != "" {
				skills = append(skills, skillStr)
			}
		}
	}

	query := url.Values{}
	if len(skills) > 0 {
		query.Set("competenze", strings.Join(skills, ","))
	}
	if disponibile, ok := params["disponibile"].(bool); ok {
		query.Set("disponibile", strconv.FormatBool(disponibile))
	}
	if ruolo, ok := params["ruolo"].(string); ok && ruolo != "" {
		query.Set("ruolo", ruolo)
	}
	path := "/api/dipendenti"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	body, status, err := s.hrGet(path)
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}

	// hr-api applies the competenze/disponibile/ruolo filters server-side, so
	// the returned list is already the matching set.
	employees, ok := listOf(body, "dipendenti")
	if !ok {
		return fail(CodeUpstream, "Invalid API response format (missing 'dipendenti')")
	}
	log.Printf("📦 hr-api returned %d employees matching criteria", len(employees))

	// Save a CONDENSED copy in the session (keeps the context small).
	s.saveSearchResults(sessionID, condenseEmployees(employees))

	return succeed(map[string]interface{}{
		"employees":        employees,
		"skills":           skills,
		"count":            len(employees),
		"total_unfiltered": len(employees),
	})
}

// toolGetEmployeeByName finds employees by first and/or last name.
func (s *HRServer) toolGetEmployeeByName(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	nome, hasNome := params["nome"].(string)
	cognome, hasCognome := params["cognome"].(string)
	hasNome = hasNome && strings.TrimSpace(nome) != ""
	hasCognome = hasCognome && strings.TrimSpace(cognome) != ""
	if !hasNome && !hasCognome {
		return fail(CodeValidation, "At least one of 'nome' or 'cognome' parameter required")
	}

	body, status, err := s.hrGet("/api/dipendenti")
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}
	employees, ok := listOf(body, "dipendenti")
	if !ok {
		return fail(CodeUpstream, "Could not extract employees from API response")
	}

	matched := []map[string]interface{}{}
	for _, emp := range employees {
		empNome, _ := emp["nome"].(string)
		empCognome, _ := emp["cognome"].(string)
		nameMatch := !hasNome || strings.EqualFold(strings.TrimSpace(empNome), strings.TrimSpace(nome))
		cognomeMatch := !hasCognome || strings.EqualFold(strings.TrimSpace(empCognome), strings.TrimSpace(cognome))
		if nameMatch && cognomeMatch {
			matched = append(matched, emp)
		}
	}
	log.Printf("✅ Found %d employees matching name criteria", len(matched))

	s.saveSearchResults(sessionID, condenseEmployees(matched))

	return succeed(map[string]interface{}{
		"employees": matched,
		"count":     len(matched),
		"query":     map[string]string{"nome": nome, "cognome": cognome},
	})
}

// fetchTenders returns the full tender list from hr-api.
func (s *HRServer) fetchTenders() ([]map[string]interface{}, map[string]interface{}, ToolResponse, bool) {
	body, status, err := s.hrGet("/api/gare")
	if err != nil || status != http.StatusOK {
		return nil, nil, upstreamFailure(status, body, err, ""), false
	}
	tenders, ok := listOf(body, "tenders")
	if !ok {
		return nil, nil, fail(CodeUpstream, "Invalid API response format (missing 'tenders')"), false
	}
	return tenders, body, ToolResponse{}, true
}

// toolAnalyzeSkillGap analyses the coverage of one tender.
func (s *HRServer) toolAnalyzeSkillGap(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	tenderID, ok := params["tender_id"].(string)
	if !ok || strings.TrimSpace(tenderID) == "" {
		return fail(CodeValidation, "tender_id parameter required")
	}
	log.Printf("🔍 Analyzing skill gap for tender: %s", tenderID)

	tenders, _, resp, ok := s.fetchTenders()
	if !ok {
		return resp
	}
	var target map[string]interface{}
	for _, t := range tenders {
		if tid, ok := t["tender_id"].(string); ok && strings.EqualFold(tid, tenderID) {
			target = t
			break
		}
	}
	if target == nil {
		return failf(CodeNotFound, "Tender %s not found. Check the ID and try again.", tenderID)
	}
	log.Printf("✅ Found gara: %v - %v", target["tender_id"], target["tender_name"])

	statoCopertura, ok := target["stato_copertura"].(map[string]interface{})
	if !ok {
		return fail(CodeUpstream, "Missing stato_copertura in tender data")
	}
	coperto, _ := statoCopertura["coperto"].(bool)
	gapTotali := 0
	if gt, ok := statoCopertura["gap_totali"].(float64); ok {
		gapTotali = int(gt)
	}

	requiredSkills := []string{}
	if compReq, ok := target["required_skills"].([]interface{}); ok {
		for _, c := range compReq {
			if skill, ok := c.(string); ok {
				requiredSkills = append(requiredSkills, skill)
			}
		}
	}
	missingSkills := []string{}
	if !coperto && gapTotali > 0 {
		missingSkills = append(missingSkills, requiredSkills...)
	}

	gapData := map[string]interface{}{
		"tender_id":           target["tender_id"],
		"tender_name":         target["tender_name"],
		"coperto":             coperto,
		"gap_totali":          gapTotali,
		"competenze_mancanti": missingSkills,
		"required_skills":     target["required_skills"],
		"risorse_assegnate":   target["risorse_assegnate"],
	}

	// Rank internal employees by how many of the required skills they hold,
	// with a minimum threshold so that "ANY skill" does not return everyone.
	matchingEmployees := []interface{}{}
	if len(requiredSkills) > 0 {
		log.Printf("🔍 Searching employees with ANY of required skills: %v", requiredSkills)
		employeesResp := s.toolSearchEmployees(map[string]interface{}{
			"session_id": sessionID,
			"skills":     requiredSkills,
		})
		if employeesResp.Success {
			if result, ok := employeesResp.Result.(map[string]interface{}); ok {
				if employees, ok := result["employees"].([]map[string]interface{}); ok && len(employees) > 0 {
					log.Printf("✅ Found %d employees matching any of the requested skills, applying score threshold", len(employees))
					matchingEmployees = rankEmployeesBySkills(employees, requiredSkills, 10)
					log.Printf("✅ Selected %d top employees for gap analysis", len(matchingEmployees))
				}
			}
		}
	}

	// Course recommendations for the first missing skill.
	courses := []interface{}{}
	if len(missingSkills) > 0 {
		coursesResp := s.toolGetCourseRecommendations(map[string]interface{}{
			"session_id":          sessionID,
			"competenza_mancante": missingSkills[0],
		})
		if coursesResp.Success {
			if result, ok := coursesResp.Result.(map[string]interface{}); ok {
				if c, ok := result["courses"]; ok {
					courses = append(courses, c)
				}
			}
		}
	}

	log.Printf("✅ Gap analysis completed for %s", tenderID)
	return succeed(map[string]interface{}{
		"tender_id":           tenderID,
		"gap_analysis":        gapData,
		"missing_skills":      missingSkills,
		"matching_employees":  matchingEmployees,
		"course_suggestions":  courses,
		"recommendation_type": "upskilling",
	})
}

// rankEmployeesBySkills scores each employee by the number of required
// skills they hold, applies a minimum threshold (2 when 3+ skills are
// required, else 1) and returns at most max employees, best first.
func rankEmployeesBySkills(employees []map[string]interface{}, requiredSkills []string, max int) []interface{} {
	type scoredEmployee struct {
		data  map[string]interface{}
		score int
	}
	var scored []scoredEmployee
	for _, emp := range employees {
		matched := 0
		if competenze, ok := emp["competenze"].([]interface{}); ok {
			for _, comp := range competenze {
				compMap, ok := comp.(map[string]interface{})
				if !ok {
					continue
				}
				compNome, _ := compMap["nome"].(string)
				for _, req := range requiredSkills {
					if strings.EqualFold(compNome, req) {
						matched++
						break
					}
				}
			}
		}
		if matched > 0 {
			scored = append(scored, scoredEmployee{data: emp, score: matched})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })

	minScore := 1
	if len(requiredSkills) >= 3 {
		minScore = 2
	}
	out := []interface{}{}
	for _, se := range scored {
		if se.score < minScore {
			continue
		}
		out = append(out, se.data)
		if len(out) >= max {
			break
		}
	}
	return out
}

// toolGetCourseRecommendations gets course recommendations from hr-api.
func (s *HRServer) toolGetCourseRecommendations(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	competenza, ok := params["competenza_mancante"].(string)
	if !ok || strings.TrimSpace(competenza) == "" {
		// Fallback accepted for robustness: some models use 'competenza_target'.
		competenza, ok = params["competenza_target"].(string)
		if !ok || strings.TrimSpace(competenza) == "" {
			return fail(CodeValidation, "competenza_mancante parameter required")
		}
		log.Printf("⚠️  Using 'competenza_target' parameter (should be 'competenza_mancante')")
	}
	if len(competenza) > 200 {
		return fail(CodeValidation, "competenza_mancante: max 200 characters")
	}

	body, status, err := s.hrGet("/api/corsi/raccomandazioni?competenza_mancante=" + url.QueryEscape(competenza))
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}
	log.Printf("✅ Found course recommendations for %s", competenza)

	return succeed(map[string]interface{}{
		"courses":             body,
		"competenza_mancante": competenza,
	})
}

// toolListAllTenders retrieves all planned gare without filters.
func (s *HRServer) toolListAllTenders(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	log.Printf("📋 Listing all gare for session: %s", sessionID)

	tenders, body, resp, ok := s.fetchTenders()
	if !ok {
		return resp
	}
	log.Printf("✅ Successfully retrieved %v gare", body["totale"])
	s.saveTenders(sessionID, tenders)
	return succeed(body)
}

// toolListIncompleteTenders retrieves only gare with coverage gaps.
func (s *HRServer) toolListIncompleteTenders(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	log.Printf("📋 Listing incomplete gare (with gaps) for session: %s", sessionID)

	tenders, _, resp, ok := s.fetchTenders()
	if !ok {
		return resp
	}
	incomplete := make([]map[string]interface{}, 0)
	for _, t := range tenders {
		if sc, ok := t["stato_copertura"].(map[string]interface{}); ok {
			if coperto, ok := sc["coperto"].(bool); ok && !coperto {
				incomplete = append(incomplete, t)
			}
		}
	}
	log.Printf("✅ Found %d incomplete gare out of %d total", len(incomplete), len(tenders))
	s.saveTenders(sessionID, incomplete)

	return succeed(map[string]interface{}{
		"tenders": incomplete,
		"totale":  len(incomplete),
	})
}

// toolListJobPositions lists job positions with optional stato/urgenza filters.
func (s *HRServer) toolListJobPositions(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	// Validate the filters too: an out-of-enum value would silently return an
	// empty list, which the model would read as "no positions".
	v := newValidator(params)
	stato, hasStato := v.optEnum("stato", enumStatoJob)
	urgenza, hasUrgenza := v.optEnum("urgenza", enumUrgenza)
	if resp, bad := v.result(); bad {
		return resp
	}
	query := url.Values{}
	if hasStato {
		query.Set("stato", stato)
	}
	if hasUrgenza {
		query.Set("urgenza", urgenza)
	}
	path := "/api/job-positions"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	body, status, err := s.hrGet(path)
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}
	log.Printf("✅ Job positions retrieved successfully")
	return succeed(body)
}

// toolGetJobPositionDetails retrieves one job position by id.
func (s *HRServer) toolGetJobPositionDetails(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	id, ok := params["id_job_position"].(string)
	if !ok || strings.TrimSpace(id) == "" {
		return fail(CodeValidation, "id_job_position is required")
	}
	body, status, err := s.hrGet("/api/job-positions/" + url.PathEscape(id))
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, fmt.Sprintf("Job position '%s' not found", id))
	}
	log.Printf("✅ Job position details retrieved: %s", id)
	return succeed(body)
}

// toolListJobApplications lists the applications for one job position.
func (s *HRServer) toolListJobApplications(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	id, ok := params["id_job_position"].(string)
	if !ok || strings.TrimSpace(id) == "" {
		return fail(CodeValidation, "id_job_position is required")
	}
	body, status, err := s.hrGet("/api/job-positions/" + url.PathEscape(id) + "/candidature")
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, fmt.Sprintf("Job position '%s' not found", id))
	}
	log.Printf("✅ Job applications retrieved for: %s", id)
	return succeed(body)
}

// ============================================================================
// Input validation (used by the mutating tools before any hr-api call)
// ============================================================================

const (
	maxStringLen    = 2000    // cap on free-text parameters
	maxArrayLen     = 50      // cap on array parameters
	maxRequestBytes = 1 << 20 // cap on the /execute_tool request body
)

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// validator accumulates field errors so the caller gets them all at once.
type validator struct {
	params map[string]interface{}
	errs   []string
}

func newValidator(params map[string]interface{}) *validator {
	return &validator{params: params}
}

func (v *validator) addf(format string, args ...interface{}) {
	v.errs = append(v.errs, fmt.Sprintf(format, args...))
}

// present reports whether the key is set to a non-null value.
func (v *validator) present(key string) bool {
	val, ok := v.params[key]
	return ok && val != nil
}

// requireString returns a mandatory non-empty string (trimmed), capped at maxLen.
func (v *validator) requireString(key string, maxLen int) string {
	if !v.present(key) {
		v.addf("%s: required", key)
		return ""
	}
	s, ok := v.params[key].(string)
	if !ok {
		v.addf("%s: must be a string", key)
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "" {
		v.addf("%s: required", key)
		return ""
	}
	if len(s) > maxLen {
		v.addf("%s: max %d characters", key, maxLen)
	}
	return s
}

// optString returns an optional string; ok is false when absent or empty.
func (v *validator) optString(key string, maxLen int) (string, bool) {
	if !v.present(key) {
		return "", false
	}
	s, ok := v.params[key].(string)
	if !ok {
		v.addf("%s: must be a string", key)
		return "", false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	if len(s) > maxLen {
		v.addf("%s: max %d characters", key, maxLen)
		return "", false
	}
	return s, true
}

// optEnum returns an optional string constrained to allowed (case-insensitive,
// normalised to lower case).
func (v *validator) optEnum(key string, allowed []string) (string, bool) {
	s, ok := v.optString(key, 100)
	if !ok {
		return "", false
	}
	s = strings.ToLower(s)
	for _, a := range allowed {
		if s == a {
			return s, true
		}
	}
	v.addf("%s: must be one of %s (got %q)", key, strings.Join(allowed, "|"), s)
	return "", false
}

// optDate returns an optional YYYY-MM-DD date string.
func (v *validator) optDate(key string) (string, bool) {
	s, ok := v.optString(key, 10)
	if !ok {
		return "", false
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		v.addf("%s: must be a date in the format YYYY-MM-DD (got %q)", key, s)
		return "", false
	}
	return s, true
}

// optEmail returns an optional e-mail address.
func (v *validator) optEmail(key string) (string, bool) {
	s, ok := v.optString(key, 320)
	if !ok {
		return "", false
	}
	if !emailRe.MatchString(s) {
		v.addf("%s: must be a valid e-mail address (got %q)", key, s)
		return "", false
	}
	return s, true
}

// toNumber coerces JSON numbers (and numeric strings) to float64.
func toNumber(val interface{}) (float64, bool) {
	switch n := val.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

// optNumber returns an optional number within [min, max].
func (v *validator) optNumber(key string, min, max float64) (float64, bool) {
	if !v.present(key) {
		return 0, false
	}
	n, ok := toNumber(v.params[key])
	if !ok {
		v.addf("%s: must be a number", key)
		return 0, false
	}
	if n < min || n > max {
		v.addf("%s: must be between %v and %v (got %v)", key, min, max, n)
		return 0, false
	}
	return n, true
}

// requireBool returns a mandatory boolean.
func (v *validator) requireBool(key string) bool {
	if !v.present(key) {
		v.addf("%s: required", key)
		return false
	}
	b, ok := v.params[key].(bool)
	if !ok {
		v.addf("%s: must be a boolean", key)
		return false
	}
	return b
}

// optStringArray returns an optional array of non-empty strings (max
// maxArrayLen items, each capped at maxStringLen).
func (v *validator) optStringArray(key string) ([]string, bool) {
	if !v.present(key) {
		return nil, false
	}
	raw, ok := v.params[key].([]interface{})
	if !ok {
		v.addf("%s: must be an array of strings", key)
		return nil, false
	}
	if len(raw) > maxArrayLen {
		v.addf("%s: max %d items", key, maxArrayLen)
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			v.addf("%s[%d]: must be a string", key, i)
			return nil, false
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if len(s) > maxStringLen {
			v.addf("%s[%d]: max %d characters", key, i, maxStringLen)
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// idRe is the accepted shape of an entity id (EMP-12345, TENDER-2026-001,
// JP-2026-003, CORSO-K8S-201...): letters, digits, '-', '_', '.'.
var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// requireID returns a mandatory entity id.
func (v *validator) requireID(key string) string {
	s := v.requireString(key, 100)
	if s != "" && !idRe.MatchString(s) {
		v.addf("%s: invalid identifier %q (expected e.g. EMP-12345, TENDER-2026-001, JP-2026-003)", key, s)
		return ""
	}
	return s
}

// optID returns an optional entity id.
func (v *validator) optID(key string) (string, bool) {
	s, ok := v.optString(key, 100)
	if !ok {
		return "", false
	}
	if !idRe.MatchString(s) {
		v.addf("%s: invalid identifier %q", key, s)
		return "", false
	}
	return s, true
}

// idempotencyKey reads the optional params.idempotency_key (sent by Flask
// for confirmed writes). It is never forwarded in the body.
func (v *validator) idempotencyKey() string {
	s, _ := v.optString("idempotency_key", 200)
	return s
}

// result returns the aggregated validation_error response, if any.
func (v *validator) result() (ToolResponse, bool) {
	if len(v.errs) == 0 {
		return ToolResponse{}, false
	}
	return fail(CodeValidation, "validation failed: "+strings.Join(v.errs, "; ")), true
}

// ============================================================================
// Write tools (mutating) — persist to the hr-api service
// ============================================================================

// auditWrite emits one structured log line per mutating call. It records
// field NAMES and ids, never personal values (names, e-mails).
func auditWrite(sessionID, tool, idempotencyKey string, status int, err error, body map[string]interface{}, ids map[string]interface{}) {
	fields := make([]string, 0, len(body))
	for k := range body {
		fields = append(fields, k)
	}
	sort.Strings(fields)
	outcome := "ok"
	if err != nil {
		outcome = "transport_error"
	} else if status >= 400 {
		outcome = "error"
	}
	entry := map[string]interface{}{
		"event":           "write_audit",
		"ts":              time.Now().UTC().Format(time.RFC3339),
		"session_id":      sessionID,
		"tool":            tool,
		"idempotency_key": idempotencyKey,
		"hr_api_status":   status,
		"outcome":         outcome,
		"fields":          fields,
		"ids":             ids,
	}
	raw, _ := json.Marshal(entry)
	log.Printf("AUDIT %s", raw)
}

// hrWriteResponse turns an hr-api write result into a ToolResponse.
func hrWriteResponse(action string, result map[string]interface{}, status int, err error) ToolResponse {
	if err != nil || status >= 400 {
		return upstreamFailure(status, result, err, "")
	}
	log.Printf("✍️  %s (HTTP %d)", action, status)
	return succeed(map[string]interface{}{
		"message": action,
		"record":  result,
	})
}

func (s *HRServer) toolCreateJobPosition(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	ruolo := v.requireString("ruolo", maxStringLen)
	body := map[string]interface{}{"ruolo": ruolo}
	if skills, ok := v.optStringArray("required_skills"); ok {
		body["required_skills"] = skills
	}
	if sede, ok := v.optString("sede", 200); ok {
		body["sede"] = sede
	}
	if urgenza, ok := v.optEnum("urgenza", enumUrgenza); ok {
		body["urgenza"] = urgenza
	}
	if contratto, ok := v.optEnum("contratto", enumContratto); ok {
		body["contratto"] = contratto
	}
	ralMin, hasMin := v.optNumber("ral_min", 0, 10_000_000)
	ralMax, hasMax := v.optNumber("ral_max", 0, 10_000_000)
	if hasMin {
		body["ral_min"] = ralMin
	}
	if hasMax {
		body["ral_max"] = ralMax
	}
	if hasMin && hasMax && ralMin > ralMax {
		v.addf("ral_min: must be <= ral_max (got %v > %v)", ralMin, ralMax)
	}
	if anni, ok := v.optNumber("anni_esperienza_min", 0, 60); ok {
		body["anni_esperienza_min"] = anni
	}
	if ref, ok := v.optID("tender_reference"); ok {
		body["tender_reference"] = ref
	}
	if desc, ok := v.optString("descrizione", maxStringLen); ok {
		body["descrizione"] = desc
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  create_job_position session=%s ruolo=%q", sessionID, ruolo)
	result, status, err := s.hrRequest(http.MethodPost, "/api/job-positions", body, idem)
	auditWrite(sessionID, "create_job_position", idem, status, err, body,
		map[string]interface{}{"tender_reference": body["tender_reference"], "id_job_position": idOf(result, "id_job_position")})
	return hrWriteResponse(fmt.Sprintf("Posizione '%s' creata", ruolo), result, status, err)
}

func (s *HRServer) toolEnrollEmployeesInCourse(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	idCorso := v.requireID("id_corso")
	body := map[string]interface{}{}
	dipendenti, ok := v.optStringArray("dipendenti")
	if !ok || len(dipendenti) == 0 {
		if v.present("dipendenti") && ok {
			v.addf("dipendenti: at least one employee id required")
		} else if !v.present("dipendenti") {
			v.addf("dipendenti: required")
		}
	} else {
		for i, d := range dipendenti {
			if !idRe.MatchString(d) {
				v.addf("dipendenti[%d]: invalid employee id %q", i, d)
			}
		}
		body["dipendenti"] = dipendenti
	}
	if d, ok := v.optDate("data_inizio"); ok {
		body["data_inizio"] = d
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  enroll_employees_in_course session=%s corso=%s n=%d", sessionID, idCorso, len(dipendenti))
	result, status, err := s.hrRequest(http.MethodPost, "/api/corsi/"+url.PathEscape(idCorso)+"/iscrizioni", body, idem)
	auditWrite(sessionID, "enroll_employees_in_course", idem, status, err, body,
		map[string]interface{}{"id_corso": idCorso, "dipendenti": dipendenti, "iscrizione_id": idOf(result, "iscrizione_id")})
	return hrWriteResponse("Iscrizione al corso registrata", result, status, err)
}

func (s *HRServer) toolUpdateEmployeeAvailability(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	id := v.requireID("id_dipendente")
	body := map[string]interface{}{}
	body["disponibile"] = v.requireBool("disponibile")
	if d, ok := v.optDate("data_disponibilita"); ok {
		body["data_disponibilita"] = d
	}
	if p, ok := v.optString("progetto_corrente", maxStringLen); ok {
		body["progetto_corrente"] = p
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  update_employee_availability session=%s id=%s disponibile=%v", sessionID, id, body["disponibile"])
	result, status, err := s.hrRequest(http.MethodPut, "/api/dipendenti/"+url.PathEscape(id)+"/disponibilita", body, idem)
	auditWrite(sessionID, "update_employee_availability", idem, status, err, body,
		map[string]interface{}{"id_dipendente": id})
	return hrWriteResponse("Disponibilità aggiornata", result, status, err)
}

func (s *HRServer) toolCreateTender(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	name := v.requireString("tender_name", maxStringLen)
	body := map[string]interface{}{"tender_name": name}
	if d, ok := v.optDate("data_prevista"); ok {
		body["data_prevista"] = d
	}
	if p, ok := v.optEnum("priorita", enumPriorita); ok {
		body["priorita"] = p
	}
	if a, ok := v.optString("ambito", maxStringLen); ok {
		body["ambito"] = a
	}
	if skills, ok := v.optStringArray("required_skills"); ok {
		body["required_skills"] = skills
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  create_tender session=%s name=%q", sessionID, name)
	result, status, err := s.hrRequest(http.MethodPost, "/api/gare", body, idem)
	auditWrite(sessionID, "create_tender", idem, status, err, body,
		map[string]interface{}{"tender_id": idOf(result, "tender_id")})
	return hrWriteResponse(fmt.Sprintf("Gara '%s' creata", name), result, status, err)
}

func (s *HRServer) toolSubmitCandidature(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	jobID := v.requireID("id_job_position")
	nome := v.requireString("nome_completo", maxStringLen)
	body := map[string]interface{}{"nome_completo": nome}
	if e, ok := v.optEmail("email"); ok {
		body["email"] = e
	}
	if score, ok := v.optNumber("match_score", 0, 100); ok {
		body["match_score"] = score
	}
	if anni, ok := v.optNumber("anni_esperienza", 0, 60); ok {
		body["anni_esperienza"] = anni
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  submit_candidature session=%s job=%s", sessionID, jobID)
	result, status, err := s.hrRequest(http.MethodPost, "/api/job-positions/"+url.PathEscape(jobID)+"/candidature", body, idem)
	auditWrite(sessionID, "submit_candidature", idem, status, err, body,
		map[string]interface{}{"id_job_position": jobID, "id_candidatura": idOf(result, "id_candidatura")})
	return hrWriteResponse("Candidatura registrata", result, status, err)
}

// idOf extracts a string id field from an hr-api response (nil when absent).
func idOf(result map[string]interface{}, key string) interface{} {
	if result == nil {
		return nil
	}
	if id, ok := result[key].(string); ok {
		return id
	}
	return nil
}

// ============================================================================
// Helpers
// ============================================================================

func getStringOrEmpty(m map[string]interface{}, key string) string {
	if val, ok := m[key].(string); ok {
		return val
	}
	return ""
}

// condenseEmployees reduces employee objects to the few fields needed to
// resolve later references ("the second one"), keeping the session small.
func condenseEmployees(employees []map[string]interface{}) []map[string]interface{} {
	condensed := make([]map[string]interface{}, 0, len(employees))
	for _, emp := range employees {
		c := map[string]interface{}{
			"nome":    emp["nome"],
			"cognome": emp["cognome"],
			"ruolo":   emp["ruolo"],
		}
		if id, ok := emp["id_dipendente"]; ok {
			c["id"] = id
		}
		if competenze, ok := emp["competenze"].([]interface{}); ok && len(competenze) > 0 {
			topSkills := make([]string, 0, 2)
			for i, comp := range competenze {
				if i >= 2 {
					break
				}
				if compMap, ok := comp.(map[string]interface{}); ok {
					if name, ok := compMap["nome"].(string); ok {
						topSkills = append(topSkills, name)
					}
				}
			}
			if len(topSkills) > 0 {
				c["top_skills"] = topSkills
			}
		}
		condensed = append(condensed, c)
	}
	return condensed
}

// extractSkillsFromText extracts technology skills from text using keyword matching.
func extractSkillsFromText(text string) []string {
	commonSkills := []string{
		// Cloud Providers
		"AWS", "Azure", "GCP", "Google Cloud", "Cloud Computing",
		// Containers & Orchestration
		"Kubernetes", "Docker", "Terraform", "Ansible", "Helm",
		// Programming Languages
		"Java", "Python", "Go", "Golang", "JavaScript", "TypeScript", "Node.js", "C#", ".NET",
		// Frontend Frameworks
		"React", "Angular", "Vue", "Spring", "Spring Boot",
		// Databases
		"PostgreSQL", "MySQL", "MongoDB", "Redis", "SQL", "NoSQL",
		// CI/CD & DevOps
		"Jenkins", "GitLab", "GitHub", "CI/CD", "DevOps",
		// Architecture
		"Microservices", "REST", "GraphQL", "API", "Solution Architect",
		// Messaging & Streaming
		"Kafka", "RabbitMQ", "Elasticsearch",
		// Operating Systems
		"Linux", "Unix", "Windows Server",
		// Methodologies
		"Agile", "Scrum", "Kanban",
		// Certifications (Azure)
		"Azure Solutions Architect", "Azure Administrator", "Azure Developer",
		"Azure Fundamentals", "Azure Security Engineer",
		// Certifications (AWS)
		"AWS Solutions Architect", "AWS Developer", "AWS SysOps", "AWS Certified",
		// Certifications (Google)
		"Google Cloud Architect", "Google Cloud Engineer",
		// Security
		"Security", "Cybersecurity", "Penetration Testing", "SIEM",
		// Other
		"ITIL", "COBIT", "PMP", "Machine Learning", "AI", "Data Science",
	}

	textLower := strings.ToLower(text)
	found := []string{}
	seen := make(map[string]bool)
	for _, skill := range commonSkills {
		if strings.Contains(textLower, strings.ToLower(skill)) && !seen[skill] {
			found = append(found, skill)
			seen[skill] = true
		}
	}
	return found
}

// ============================================================================
// Entry point
// ============================================================================

// runHRMCPServer starts the Crewline HR tool server.
func runHRMCPServer() {
	cfg := configFromEnv()
	server := NewHRServer(cfg)

	port := getenvDefault("MCP_PORT", "8083")
	if !strings.HasPrefix(port, ":") {
		port = ":" + port
	}
	log.Printf("🚀 Crewline HR tool server starting on %s", port)
	log.Printf("📋 Endpoints: /health, /context, /list_tools, /execute_tool (%d tools)", len(toolDefinitions()))
	log.Printf("🔗 hr-api URL: %s", cfg.HRAPIURL)
	if cfg.SharedToken != "" {
		log.Printf("🔒 X-Agent-Token required on /execute_tool")
	} else if strings.EqualFold(os.Getenv("ALLOW_INSECURE_TOOL_SERVER"), "true") {
		log.Printf("⚠️  MCP_SHARED_TOKEN unset and ALLOW_INSECURE_TOOL_SERVER=true: " +
			"/execute_tool accepts unauthenticated calls, so any local process or web page " +
			"can run a write tool without the confirmation gate")
	} else {
		log.Fatalf("❌ MCP_SHARED_TOKEN is not set. Without it /execute_tool would accept " +
			"unauthenticated calls and every write tool could bypass the human-in-the-loop " +
			"gate. Set MCP_SHARED_TOKEN (same value as the Flask agent), or set " +
			"ALLOW_INSECURE_TOOL_SERVER=true to start anyway.")
	}
	log.Printf("🧠 Sessions: max %d, TTL %s, max %d cached results each",
		cfg.MaxSessions, cfg.SessionTTL, cfg.MaxSessionResults)

	server.startSessionCleanup()
	log.Fatal(http.ListenAndServe(port, server.routes()))
}
