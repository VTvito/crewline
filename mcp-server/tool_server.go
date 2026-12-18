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
	StaffingAPIURL    string        // STAFFING_API_URL: base URL of the stateful staffing-api REST service
	StaffingAPIToken  string        // STAFFING_API_TOKEN: sent as X-Agent-Token on writes to staffing-api
	SharedToken       string        // MCP_SHARED_TOKEN: when set, /execute_tool requires X-Agent-Token
	MaxSessions       int           // MAX_SESSIONS: cap on in-memory sessions (LRU eviction)
	SessionTTL        time.Duration // SESSION_TTL_MIN: idle sessions older than this are dropped
	MaxSessionResults int           // MAX_SESSION_RESULTS: cap on cached search/engagement results per session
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
		StaffingAPIURL:    getenvDefault("STAFFING_API_URL", "http://localhost:8080"),
		StaffingAPIToken:  os.Getenv("STAFFING_API_TOKEN"),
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
// engagement list and the last consultant search, so the orchestrator can
// resolve references such as "the third engagement" across turns.
type Session struct {
	ID                     string                   `json:"id"`
	Projects               map[string]Project       `json:"projects"`
	LastQueriedEngagements []map[string]interface{} `json:"last_queried_engagements"`
	LastSearchResults      []map[string]interface{} `json:"last_search_results"`
	CreatedAt              time.Time                `json:"created_at"`
	LastActivity           time.Time                `json:"last_activity"`
}

// Project represents a project with required roles.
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

// ToolServer is the tool server: config, thread-safe session memory and the
// HTTP client used to reach staffing-api.
type ToolServer struct {
	cfg      Config
	mu       sync.RWMutex
	sessions map[string]*Session
	client   *http.Client
}

// NewToolServer initializes the tool server.
func NewToolServer(cfg Config) *ToolServer {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 500
	}
	if cfg.MaxSessionResults <= 0 {
		cfg.MaxSessionResults = 50
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 120 * time.Minute
	}
	return &ToolServer{
		cfg:      cfg,
		sessions: make(map[string]*Session),
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

// getOrCreateLocked returns the session, creating it (and evicting the
// least-recently-active one when the cap is reached). Caller holds s.mu.
func (s *ToolServer) getOrCreateLocked(sessionID string) *Session {
	if sess, ok := s.sessions[sessionID]; ok {
		return sess
	}
	for len(s.sessions) >= s.cfg.MaxSessions {
		s.evictOldestLocked()
	}
	now := time.Now()
	sess := &Session{
		ID:                     sessionID,
		Projects:               make(map[string]Project),
		LastQueriedEngagements: []map[string]interface{}{},
		LastSearchResults:      []map[string]interface{}{},
		CreatedAt:              now,
		LastActivity:           now,
	}
	s.sessions[sessionID] = sess
	return sess
}

// evictOldestLocked removes the least-recently-active session. Caller holds s.mu.
func (s *ToolServer) evictOldestLocked() {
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
func (s *ToolServer) updateSession(sessionID string, fn func(*Session)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.getOrCreateLocked(sessionID)
	fn(sess)
	sess.LastActivity = time.Now()
}

// sessionJSON returns the encoded session, or found=false when unknown.
func (s *ToolServer) sessionJSON(sessionID string) ([]byte, bool) {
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
func (s *ToolServer) sessionCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// capList truncates a result list to the configured per-session cap.
func (s *ToolServer) capList(items []map[string]interface{}) []map[string]interface{} {
	if len(items) > s.cfg.MaxSessionResults {
		return items[:s.cfg.MaxSessionResults]
	}
	return items
}

// saveSearchResults stores the last consultant search in the session.
func (s *ToolServer) saveSearchResults(sessionID string, results []map[string]interface{}) {
	capped := s.capList(results)
	s.updateSession(sessionID, func(sess *Session) { sess.LastSearchResults = capped })
	log.Printf("💾 Saved %d/%d search results to session %s", len(capped), len(results), sessionID)
}

// saveEngagements stores the last engagement list in the session.
func (s *ToolServer) saveEngagements(sessionID string, engagements []map[string]interface{}) {
	capped := s.capList(engagements)
	s.updateSession(sessionID, func(sess *Session) { sess.LastQueriedEngagements = capped })
	log.Printf("💾 Saved %d/%d engagements to session %s", len(capped), len(engagements), sessionID)
}

// cleanupIdleSessions drops sessions idle for longer than the TTL and
// returns how many were removed.
func (s *ToolServer) cleanupIdleSessions(now time.Time) int {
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
func (s *ToolServer) startSessionCleanup() {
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
func (s *ToolServer) routes() *http.ServeMux {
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
func (s *ToolServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "ok",
		"tools_count": len(toolDefinitions()),
		"sessions":    s.sessionCount(),
	})
}

// handleContext returns one session's memory (?session_id= or
// /context/session/<id>) or an overview of all sessions. Unknown sessions
// are NOT created here: reads return 404 {"error":"unknown session"}.
func (s *ToolServer) handleContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	// Session context caches consultant data (names, roles, availability) and, with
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
func (s *ToolServer) handleListTools(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{"tools": toolDefinitions()})
}

// authorized checks the shared secret. When MCP_SHARED_TOKEN is unset every
// caller is accepted (local dev); otherwise X-Agent-Token must match.
func (s *ToolServer) authorized(r *http.Request) bool {
	if s.cfg.SharedToken == "" {
		return true
	}
	got := r.Header.Get("X-Agent-Token")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.SharedToken)) == 1
}

// handleToolExecution routes tool requests to the appropriate handler.
// Tool-level failures are always HTTP 200 with success:false + code (the
// Flask client expects 200); only a missing/invalid shared token is 401.
func (s *ToolServer) handleToolExecution(w http.ResponseWriter, r *http.Request) {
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
func (s *ToolServer) dispatch(tool string, params map[string]interface{}) ToolResponse {
	switch tool {
	case "define_project_requirements":
		return s.toolDefineProject(params)
	case "search_consultants":
		return s.toolSearchConsultants(params)
	case "analyze_skill_gap":
		return s.toolAnalyzeSkillGap(params)
	case "get_course_recommendations":
		return s.toolGetCourseRecommendations(params)
	case "list_all_engagements":
		return s.toolListAllEngagements(params)
	case "list_understaffed_engagements":
		return s.toolListUnderstaffedEngagements(params)
	case "get_consultant_by_name":
		return s.toolGetConsultantByName(params)
	case "list_staffing_requests":
		return s.toolListStaffingRequests(params)
	case "get_staffing_request_details":
		return s.toolGetStaffingRequestDetails(params)
	case "list_staffing_proposals":
		return s.toolListStaffingProposals(params)
	case "create_staffing_request":
		return s.toolCreateStaffingRequest(params)
	case "enroll_consultants_in_course":
		return s.toolEnrollConsultantsInCourse(params)
	case "update_consultant_availability":
		return s.toolUpdateConsultantAvailability(params)
	case "create_engagement":
		return s.toolCreateEngagement(params)
	case "submit_staffing_proposal":
		return s.toolSubmitStaffingProposal(params)
	default:
		return failf(CodeUnknownTool, "Unknown tool: %s", tool)
	}
}

// redactedKeys are parameter names whose values are personal data and must
// not reach the logs.
var redactedKeys = map[string]bool{
	"first_name": true, "last_name": true, "full_name": true, "email": true, "phone": true,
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
	enumUrgency       = []string{"high", "medium", "low"}
	enumPriority      = []string{"high", "medium", "low"}
	enumRequestStatus = []string{"open", "closed", "on_hold"}
	enumContractType  = []string{"internal", "fixed_term", "subcontractor", "contractor"}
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
				"(e.g. 'find people for this project'). Does not call the staffing system and is not persisted beyond the session. " +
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
							"seniority": map[string]interface{}{"type": "string", "description": "Seniority level, same scale as the consultant skill levels", "enum": []string{"junior", "intermediate", "expert"}},
							"skills":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Required skills for the role"},
							"years_exp": map[string]interface{}{"type": "integer", "description": "Years of experience required"},
						},
						"required": []string{"title", "skills"},
					}},
			},
		},
		{
			Name: "search_consultants",
			Description: "Search the firm's consultants by skills, availability and/or role. Use for questions like " +
				"'who knows Kubernetes' or 'available DevOps engineers'. With no filters it returns ALL consultants. " +
				"Matching is case-insensitive and a consultant matches when they hold ANY of the listed skills. " +
				"Returns the full consultant records (id, name, role, skills with level, certifications, availability) " +
				"and saves a condensed copy in the session memory for later references.",
			Parameters: []Param{
				sessionParam(),
				{Name: "skills", Type: "array", Required: false,
					Description: "Skill names to match (ANY of them). Empty or omitted = no skill filter. Max 50 items.",
					Example:     []string{"Kubernetes", "Azure"}},
				{Name: "available", Type: "boolean", Required: false,
					Description: "true = only consultants currently available; false = only consultants already staffed on an engagement. Omit to get both.",
					Example:     true},
				{Name: "role", Type: "string", Required: false,
					Description: "Exact role title as stored in the staffing system (case-insensitive), e.g. 'DevOps Engineer' or 'Cloud Architect'.",
					Example:     "DevOps Engineer"},
			},
		},
		{
			Name: "analyze_skill_gap",
			Description: "Analyse the staffing coverage of one client engagement: whether it is fully covered, which required skills " +
				"are missing, up to 10 consultants ranked by how many required skills they hold, and training courses " +
				"for the first missing skill. Use for questions about gaps, coverage or staffing of a specific engagement. " +
				"Requires the engagement id: call list_all_engagements or list_understaffed_engagements first if you only know the name.",
			Parameters: []Param{
				sessionParam(),
				{Name: "engagement_id", Type: "string", Required: true,
					Description: "Engagement identifier in the format ENG-YYYY-NNN.",
					Format:      "ENG-YYYY-NNN", Example: "ENG-2026-001"},
			},
		},
		{
			Name: "get_course_recommendations",
			Description: "Find training courses in the catalog that teach a given skill (substring match on the course's target " +
				"skill and name). Use for 'which course for X' or to plan upskilling. Returns the matching courses with " +
				"duration, cost, entry level, certification and upcoming sessions.",
			Parameters: []Param{
				sessionParam(),
				{Name: "missing_skill", Type: "string", Required: true,
					Description: "Skill to acquire, e.g. 'Kubernetes' or 'Azure'. Max 200 chars.",
					Example:     "Kubernetes"},
			},
		},
		{
			Name: "list_all_engagements",
			Description: "List every client engagement in the pipeline regardless of status or coverage, with client, practice area, " +
				"required skills and staffing coverage. Use for overviews or when the user refers to engagements by position " +
				"('the second one'). The list is saved in the session memory for later references.",
			Parameters: []Param{sessionParam()},
		},
		{
			Name: "list_understaffed_engagements",
			Description: "List only the engagements whose staffing is incomplete (staffing_coverage.covered = false), i.e. those with " +
				"open staffing gaps. Use for prioritisation questions such as 'which engagements still need people'. " +
				"The list is saved in the session memory for later references.",
			Parameters: []Param{sessionParam()},
		},
		{
			Name: "get_consultant_by_name",
			Description: "Look up consultants by first name and/or last name (exact match, case-insensitive). Use when the user " +
				"names a person. Returns the full record(s): id, email, phone, role, skills, certifications, experience " +
				"and availability. At least one of 'first_name' or 'last_name' is required.",
			Parameters: []Param{
				sessionParam(),
				{Name: "first_name", Type: "string", Required: false,
					Description: "First name (exact, case-insensitive).", Example: "Amara"},
				{Name: "last_name", Type: "string", Required: false,
					Description: "Last name (exact, case-insensitive).", Example: "Okafor"},
			},
		},
		{
			Name: "list_staffing_requests",
			Description: "List staffing requests (uncovered roles on an engagement), optionally filtered by status and urgency. " +
				"Use for 'open requests', 'urgent roles to fill'. Returns id, role, engagement reference, status, urgency, " +
				"office, daily rate range and the number of proposals received.",
			Parameters: []Param{
				sessionParam(),
				{Name: "status", Type: "string", Required: false,
					Description: "Filter by request status.", Enum: enumRequestStatus, Example: "open"},
				{Name: "urgency", Type: "string", Required: false,
					Description: "Filter by staffing urgency.", Enum: enumUrgency, Example: "high"},
			},
		},
		{
			Name: "get_staffing_request_details",
			Description: "Get the full record of one staffing request by id, including daily rate range, office, remote policy " +
				"and required skills. Use after list_staffing_requests when the user asks about a specific request.",
			Parameters: []Param{
				sessionParam(),
				{Name: "staffing_request_id", Type: "string", Required: true,
					Description: "Staffing request identifier in the format SR-YYYY-NNN.",
					Format:      "SR-YYYY-NNN", Example: "SR-2026-003"},
			},
		},
		{
			Name: "list_staffing_proposals",
			Description: "List the proposals received for one staffing request (people proposed for the role, internal consultants " +
				"or external profiles), each with match score, status and years of experience. Use for 'who was proposed for' " +
				"or 'best profiles for' a request.",
			Parameters: []Param{
				sessionParam(),
				{Name: "staffing_request_id", Type: "string", Required: true,
					Description: "Staffing request identifier in the format SR-YYYY-NNN.",
					Format:      "SR-YYYY-NNN", Example: "SR-2026-003"},
			},
		},
		// ---- Write tools (mutating, require human-in-the-loop confirmation) ----
		{
			Name: "create_staffing_request",
			Description: "Open a new staffing request for a role that is not covered. Use after a skill-gap analysis when no " +
				"available consultant covers a required role. Requires human confirmation. The request is persisted and appears " +
				"in later listings; returns the created record with its new id.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "role", Type: "string", Required: true,
					Description: "Role title to staff. Max 2000 chars.", Example: "Kubernetes Engineer"},
				{Name: "required_skills", Type: "array", Required: false,
					Description: "Skill names required for the role. If the user did not give any, ask for them before calling. Max 50 items.", Example: []string{"Kubernetes", "Helm"}},
				{Name: "office", Type: "string", Required: false,
					Description: "Office city.", Example: "London"},
				{Name: "urgency", Type: "string", Required: false,
					Description: "Staffing urgency.", Enum: enumUrgency, Example: "high"},
				{Name: "contract_type", Type: "string", Required: false,
					Description: "How the role is to be filled: an internal consultant, a fixed-term hire, a subcontractor or an independent contractor.",
					Enum:        enumContractType, Example: "internal"},
				{Name: "daily_rate_min", Type: "number", Required: false,
					Description: "Minimum daily rate in EUR (0 - 10000000, must be <= daily_rate_max).", Example: 650},
				{Name: "daily_rate_max", Type: "number", Required: false,
					Description: "Maximum daily rate in EUR (0 - 10000000, must be >= daily_rate_min).", Example: 850},
				{Name: "min_years_experience", Type: "number", Required: false,
					Description: "Minimum years of experience required (0 - 60).", Example: 3},
				{Name: "engagement_reference", Type: "string", Required: false,
					Description: "Id of the engagement this request serves, if any.", Format: "ENG-YYYY-NNN", Example: "ENG-2026-003"},
				{Name: "description", Type: "string", Required: false,
					Description: "Free-text description of the request. Max 2000 chars.",
					Example:     "Platform engineer for the Kubernetes migration of the engagement ENG-2026-003"},
			},
		},
		{
			Name: "enroll_consultants_in_course",
			Description: "Enroll one or more consultants in a training course from the catalog. Use after a skill-gap analysis " +
				"to upskill consultants on a missing skill. Requires human confirmation. Returns the enrollment record.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "course_id", Type: "string", Required: true,
					Description: "Course identifier, exactly as returned by the catalog.", Format: "COURSE-<TOPIC>-NNN", Example: "COURSE-K8S-201"},
				{Name: "consultants", Type: "array", Required: true,
					Description: "Consultant ids to enroll (1 - 50 items).", Example: []string{"CON-10003", "CON-10027"}},
				{Name: "start_date", Type: "string", Required: false,
					Description: "Start date of the session to enroll in.", Format: "YYYY-MM-DD", Example: "2026-11-20"},
			},
		},
		{
			Name: "update_consultant_availability",
			Description: "Set a consultant as staffed on an engagement (available=false) or free again (available=true), " +
				"optionally with the date they become available and the name of their current engagement. " +
				"Requires human confirmation. Returns the updated consultant record.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "consultant_id", Type: "string", Required: true,
					Description: "Consultant identifier.", Format: "CON-NNNNN", Example: "CON-10003"},
				{Name: "available", Type: "boolean", Required: true,
					Description: "true = available for new engagements; false = staffed/busy.", Example: false},
				{Name: "available_from", Type: "string", Required: false,
					Description: "Date from which the consultant is (or will be) available.", Format: "YYYY-MM-DD", Example: "2027-01-15"},
				{Name: "current_engagement", Type: "string", Required: false,
					Description: "Name of the engagement the consultant is staffed on. Max 2000 chars.", Example: "Cloud Migration Program"},
			},
		},
		{
			Name: "create_engagement",
			Description: "Register a new client engagement in the pipeline with its expected start date, priority, practice area " +
				"and required skills. It starts in status 'planned' with no consultants assigned. Requires human confirmation. " +
				"Returns the created engagement with its new id.",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "engagement_name", Type: "string", Required: true,
					Description: "Name of the engagement. Max 2000 chars.", Example: "Payments Platform Modernization"},
				{Name: "expected_start", Type: "string", Required: false,
					Description: "Expected start date.", Format: "YYYY-MM-DD", Example: "2027-03-15"},
				{Name: "priority", Type: "string", Required: false,
					Description: "Business priority.", Enum: enumPriority, Example: "high"},
				{Name: "practice_area", Type: "string", Required: false,
					Description: "Practice area that owns the engagement. Max 2000 chars.", Example: "Cloud & Infrastructure"},
				{Name: "required_skills", Type: "array", Required: false,
					Description: "Skill names required by the engagement. If the user did not give any, ask for them before calling. Max 50 items.", Example: []string{"Azure", "Terraform"}},
			},
		},
		{
			Name: "submit_staffing_proposal",
			Description: "Register a proposal: put a person forward for an existing staffing request. " +
				"Requires human confirmation. Returns the created proposal (initial status 'submitted').",
			Mutating: true,
			Parameters: []Param{
				sessionParam(),
				{Name: "staffing_request_id", Type: "string", Required: true,
					Description: "Staffing request the person is proposed for.", Format: "SR-YYYY-NNN", Example: "SR-2026-003"},
				{Name: "full_name", Type: "string", Required: true,
					Description: "Full name of the proposed person. Max 2000 chars.", Example: "Jane Doe"},
				{Name: "email", Type: "string", Required: false,
					Description: "E-mail address of the proposed person.", Format: "email", Example: "jane.doe@example.com"},
				{Name: "match_score", Type: "number", Required: false,
					Description: "Estimated fit with the request (0 - 100).", Example: 85},
				{Name: "years_experience", Type: "number", Required: false,
					Description: "Years of experience of the proposed person (0 - 60).", Example: 7},
			},
		},
	}
}

// ============================================================================
// staffing-api client
// ============================================================================

// apiRequest performs an HTTP call to staffing-api and decodes a JSON object body.
// idempotencyKey, when non-empty, is sent as the Idempotency-Key header so
// staffing-api can replay a duplicate write instead of applying it twice.
func (s *ToolServer) apiRequest(method, path string, body map[string]interface{}, idempotencyKey string) (map[string]interface{}, int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, s.cfg.StaffingAPIURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.StaffingAPIToken != "" {
		// staffing-api requires this on mutating calls when STAFFING_API_TOKEN is set, so a
		// write cannot reach the data layer without passing through this server
		// (and therefore through the human-in-the-loop confirmation gate).
		req.Header.Set("X-Agent-Token", s.cfg.StaffingAPIToken)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	log.Printf("🔗 staffing-api %s %s", method, path)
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
			return nil, resp.StatusCode, fmt.Errorf("invalid staffing-api response: %v", err)
		}
	}
	return out, resp.StatusCode, nil
}

// apiGet is a GET against staffing-api.
func (s *ToolServer) apiGet(path string) (map[string]interface{}, int, error) {
	return s.apiRequest(http.MethodGet, path, nil, "")
}

// apiErrorMessage extracts the error text staffing-api puts in {"error": ...}.
func apiErrorMessage(body map[string]interface{}) string {
	if body != nil {
		if e, ok := body["error"].(string); ok && e != "" {
			return e
		}
	}
	return "unknown error"
}

// upstreamFailure maps a staffing-api transport error or non-2xx status to a
// ToolResponse. notFoundMsg, when set, replaces staffing-api's own 404 text.
func upstreamFailure(status int, body map[string]interface{}, err error, notFoundMsg string) ToolResponse {
	if err != nil {
		log.Printf("❌ staffing-api call failed: %v", err)
		return failf(CodeUpstream, "staffing-api call failed: %v", err)
	}
	msg := apiErrorMessage(body)
	log.Printf("⚠️  staffing-api returned HTTP %d: %s", status, msg)
	switch {
	case status == http.StatusNotFound:
		if notFoundMsg != "" {
			return fail(CodeNotFound, notFoundMsg)
		}
		return failf(CodeNotFound, "staffing-api: %s", msg)
	case status == http.StatusBadRequest:
		return failf(CodeValidation, "staffing-api rejected the request (HTTP 400): %s", msg)
	default:
		return failf(CodeUpstream, "staffing-api error (HTTP %d): %s", status, msg)
	}
}

// listOf extracts an array-of-objects field from a staffing-api response.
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
func (s *ToolServer) toolDefineProject(params map[string]interface{}) ToolResponse {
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
		"message":      fmt.Sprintf("Project '%s' saved", projectName),
		"project_name": projectName,
		"roles_count":  len(roles),
		"roles":        roles,
	})
}

// toolSearchConsultants searches consultants via the staffing-api consultants endpoint.
func (s *ToolServer) toolSearchConsultants(params map[string]interface{}) ToolResponse {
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
		query.Set("skills", strings.Join(skills, ","))
	}
	if available, ok := params["available"].(bool); ok {
		query.Set("available", strconv.FormatBool(available))
	}
	if role, ok := params["role"].(string); ok && role != "" {
		query.Set("role", role)
	}
	path := "/api/consultants"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	body, status, err := s.apiGet(path)
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}

	// staffing-api applies the skills/available/role filters server-side, so
	// the returned list is already the matching set.
	consultants, ok := listOf(body, "consultants")
	if !ok {
		return fail(CodeUpstream, "Invalid API response format (missing 'consultants')")
	}
	log.Printf("📦 staffing-api returned %d consultants matching criteria", len(consultants))

	// Save a CONDENSED copy in the session (keeps the context small).
	s.saveSearchResults(sessionID, condenseConsultants(consultants))

	return succeed(map[string]interface{}{
		"consultants":      consultants,
		"skills":           skills,
		"count":            len(consultants),
		"total_unfiltered": len(consultants),
	})
}

// toolGetConsultantByName finds consultants by first and/or last name.
func (s *ToolServer) toolGetConsultantByName(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	firstName, hasFirst := params["first_name"].(string)
	lastName, hasLast := params["last_name"].(string)
	hasFirst = hasFirst && strings.TrimSpace(firstName) != ""
	hasLast = hasLast && strings.TrimSpace(lastName) != ""
	if !hasFirst && !hasLast {
		return fail(CodeValidation, "At least one of 'first_name' or 'last_name' parameter required")
	}

	body, status, err := s.apiGet("/api/consultants")
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}
	consultants, ok := listOf(body, "consultants")
	if !ok {
		return fail(CodeUpstream, "Could not extract consultants from API response")
	}

	matched := []map[string]interface{}{}
	for _, con := range consultants {
		conFirst, _ := con["first_name"].(string)
		conLast, _ := con["last_name"].(string)
		firstMatch := !hasFirst || strings.EqualFold(strings.TrimSpace(conFirst), strings.TrimSpace(firstName))
		lastMatch := !hasLast || strings.EqualFold(strings.TrimSpace(conLast), strings.TrimSpace(lastName))
		if firstMatch && lastMatch {
			matched = append(matched, con)
		}
	}
	log.Printf("✅ Found %d consultants matching name criteria", len(matched))

	s.saveSearchResults(sessionID, condenseConsultants(matched))

	return succeed(map[string]interface{}{
		"consultants": matched,
		"count":       len(matched),
		"query":       map[string]string{"first_name": firstName, "last_name": lastName},
	})
}

// fetchEngagements returns the full engagement list from staffing-api.
func (s *ToolServer) fetchEngagements() ([]map[string]interface{}, map[string]interface{}, ToolResponse, bool) {
	body, status, err := s.apiGet("/api/engagements")
	if err != nil || status != http.StatusOK {
		return nil, nil, upstreamFailure(status, body, err, ""), false
	}
	engagements, ok := listOf(body, "engagements")
	if !ok {
		return nil, nil, fail(CodeUpstream, "Invalid API response format (missing 'engagements')"), false
	}
	return engagements, body, ToolResponse{}, true
}

// toolAnalyzeSkillGap analyses the staffing coverage of one engagement.
func (s *ToolServer) toolAnalyzeSkillGap(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	engagementID, ok := params["engagement_id"].(string)
	if !ok || strings.TrimSpace(engagementID) == "" {
		return fail(CodeValidation, "engagement_id parameter required")
	}
	log.Printf("🔍 Analyzing skill gap for engagement: %s", engagementID)

	engagements, _, resp, ok := s.fetchEngagements()
	if !ok {
		return resp
	}
	var target map[string]interface{}
	for _, e := range engagements {
		if eid, ok := e["engagement_id"].(string); ok && strings.EqualFold(eid, engagementID) {
			target = e
			break
		}
	}
	if target == nil {
		return failf(CodeNotFound, "Engagement %s not found. Check the ID and try again.", engagementID)
	}
	log.Printf("✅ Found engagement: %v - %v", target["engagement_id"], target["engagement_name"])

	coverage, ok := target["staffing_coverage"].(map[string]interface{})
	if !ok {
		return fail(CodeUpstream, "Missing staffing_coverage in engagement data")
	}
	covered, _ := coverage["covered"].(bool)
	gapCount := 0
	if gc, ok := coverage["gap_count"].(float64); ok {
		gapCount = int(gc)
	}

	requiredSkills := []string{}
	if reqSkills, ok := target["required_skills"].([]interface{}); ok {
		for _, rs := range reqSkills {
			if skill, ok := rs.(string); ok {
				requiredSkills = append(requiredSkills, skill)
			}
		}
	}
	missingSkills := []string{}
	if !covered && gapCount > 0 {
		missingSkills = append(missingSkills, requiredSkills...)
	}

	gapData := map[string]interface{}{
		"engagement_id":        target["engagement_id"],
		"engagement_name":      target["engagement_name"],
		"covered":              covered,
		"gap_count":            gapCount,
		"missing_skills":       missingSkills,
		"required_skills":      target["required_skills"],
		"assigned_consultants": target["assigned_consultants"],
	}

	// Rank consultants by how many of the required skills they hold, with a
	// minimum threshold so that "ANY skill" does not return everyone.
	matchingConsultants := []interface{}{}
	if len(requiredSkills) > 0 {
		log.Printf("🔍 Searching consultants with ANY of required skills: %v", requiredSkills)
		consultantsResp := s.toolSearchConsultants(map[string]interface{}{
			"session_id": sessionID,
			"skills":     requiredSkills,
		})
		if consultantsResp.Success {
			if result, ok := consultantsResp.Result.(map[string]interface{}); ok {
				if consultants, ok := result["consultants"].([]map[string]interface{}); ok && len(consultants) > 0 {
					log.Printf("✅ Found %d consultants matching any of the requested skills, applying score threshold", len(consultants))
					matchingConsultants = rankConsultantsBySkills(consultants, requiredSkills, 10)
					log.Printf("✅ Selected %d top consultants for gap analysis", len(matchingConsultants))
				}
			}
		}
	}

	// Course recommendations for the first missing skill.
	courses := []interface{}{}
	if len(missingSkills) > 0 {
		coursesResp := s.toolGetCourseRecommendations(map[string]interface{}{
			"session_id":    sessionID,
			"missing_skill": missingSkills[0],
		})
		if coursesResp.Success {
			if result, ok := coursesResp.Result.(map[string]interface{}); ok {
				if c, ok := result["courses"]; ok {
					courses = append(courses, c)
				}
			}
		}
	}

	log.Printf("✅ Gap analysis completed for %s", engagementID)
	return succeed(map[string]interface{}{
		"engagement_id":        engagementID,
		"gap_analysis":         gapData,
		"missing_skills":       missingSkills,
		"matching_consultants": matchingConsultants,
		"course_suggestions":   courses,
		"recommendation_type":  "upskilling",
	})
}

// rankConsultantsBySkills scores each consultant by the number of required
// skills they hold, applies a minimum threshold (2 when 3+ skills are
// required, else 1) and returns at most max consultants, best first.
func rankConsultantsBySkills(consultants []map[string]interface{}, requiredSkills []string, max int) []interface{} {
	type scoredConsultant struct {
		data  map[string]interface{}
		score int
	}
	var scored []scoredConsultant
	for _, con := range consultants {
		matched := 0
		if conSkills, ok := con["skills"].([]interface{}); ok {
			for _, cs := range conSkills {
				skillMap, ok := cs.(map[string]interface{})
				if !ok {
					continue
				}
				skillName, _ := skillMap["name"].(string)
				for _, req := range requiredSkills {
					if strings.EqualFold(skillName, req) {
						matched++
						break
					}
				}
			}
		}
		if matched > 0 {
			scored = append(scored, scoredConsultant{data: con, score: matched})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })

	minScore := 1
	if len(requiredSkills) >= 3 {
		minScore = 2
	}
	out := []interface{}{}
	for _, sc := range scored {
		if sc.score < minScore {
			continue
		}
		out = append(out, sc.data)
		if len(out) >= max {
			break
		}
	}
	return out
}

// toolGetCourseRecommendations gets course recommendations from staffing-api.
func (s *ToolServer) toolGetCourseRecommendations(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	skill, ok := params["missing_skill"].(string)
	if !ok || strings.TrimSpace(skill) == "" {
		// Fallback accepted for robustness: some models use 'target_skill'.
		skill, ok = params["target_skill"].(string)
		if !ok || strings.TrimSpace(skill) == "" {
			return fail(CodeValidation, "missing_skill parameter required")
		}
		log.Printf("⚠️  Using 'target_skill' parameter (should be 'missing_skill')")
	}
	if len(skill) > 200 {
		return fail(CodeValidation, "missing_skill: max 200 characters")
	}

	body, status, err := s.apiGet("/api/courses/recommendations?missing_skill=" + url.QueryEscape(skill))
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}
	log.Printf("✅ Found course recommendations for %s", skill)

	return succeed(map[string]interface{}{
		"courses":       body,
		"missing_skill": skill,
	})
}

// toolListAllEngagements retrieves all engagements without filters.
func (s *ToolServer) toolListAllEngagements(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	log.Printf("📋 Listing all engagements for session: %s", sessionID)

	engagements, body, resp, ok := s.fetchEngagements()
	if !ok {
		return resp
	}
	log.Printf("✅ Successfully retrieved %v engagements", body["total"])
	s.saveEngagements(sessionID, engagements)
	return succeed(body)
}

// toolListUnderstaffedEngagements retrieves only engagements with staffing gaps.
func (s *ToolServer) toolListUnderstaffedEngagements(params map[string]interface{}) ToolResponse {
	sessionID, resp, ok := requireSession(params)
	if !ok {
		return resp
	}
	log.Printf("📋 Listing understaffed engagements (with gaps) for session: %s", sessionID)

	engagements, _, resp, ok := s.fetchEngagements()
	if !ok {
		return resp
	}
	understaffed := make([]map[string]interface{}, 0)
	for _, e := range engagements {
		if sc, ok := e["staffing_coverage"].(map[string]interface{}); ok {
			if covered, ok := sc["covered"].(bool); ok && !covered {
				understaffed = append(understaffed, e)
			}
		}
	}
	log.Printf("✅ Found %d understaffed engagements out of %d total", len(understaffed), len(engagements))
	s.saveEngagements(sessionID, understaffed)

	return succeed(map[string]interface{}{
		"engagements": understaffed,
		"total":       len(understaffed),
	})
}

// toolListStaffingRequests lists staffing requests with optional status/urgency filters.
func (s *ToolServer) toolListStaffingRequests(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	// Validate the filters too: an out-of-enum value would silently return an
	// empty list, which the model would read as "no requests".
	v := newValidator(params)
	reqStatus, hasStatus := v.optEnum("status", enumRequestStatus)
	urgency, hasUrgency := v.optEnum("urgency", enumUrgency)
	if resp, bad := v.result(); bad {
		return resp
	}
	query := url.Values{}
	if hasStatus {
		query.Set("status", reqStatus)
	}
	if hasUrgency {
		query.Set("urgency", urgency)
	}
	path := "/api/staffing-requests"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	body, status, err := s.apiGet(path)
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, "")
	}
	log.Printf("✅ Staffing requests retrieved successfully")
	return succeed(body)
}

// toolGetStaffingRequestDetails retrieves one staffing request by id.
func (s *ToolServer) toolGetStaffingRequestDetails(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	id, ok := params["staffing_request_id"].(string)
	if !ok || strings.TrimSpace(id) == "" {
		return fail(CodeValidation, "staffing_request_id is required")
	}
	body, status, err := s.apiGet("/api/staffing-requests/" + url.PathEscape(id))
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, fmt.Sprintf("Staffing request '%s' not found", id))
	}
	log.Printf("✅ Staffing request details retrieved: %s", id)
	return succeed(body)
}

// toolListStaffingProposals lists the proposals for one staffing request.
func (s *ToolServer) toolListStaffingProposals(params map[string]interface{}) ToolResponse {
	if _, resp, ok := requireSession(params); !ok {
		return resp
	}
	id, ok := params["staffing_request_id"].(string)
	if !ok || strings.TrimSpace(id) == "" {
		return fail(CodeValidation, "staffing_request_id is required")
	}
	body, status, err := s.apiGet("/api/staffing-requests/" + url.PathEscape(id) + "/proposals")
	if err != nil || status != http.StatusOK {
		return upstreamFailure(status, body, err, fmt.Sprintf("Staffing request '%s' not found", id))
	}
	log.Printf("✅ Staffing proposals retrieved for: %s", id)
	return succeed(body)
}

// ============================================================================
// Input validation (used by the mutating tools before any staffing-api call)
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

// idRe is the accepted shape of an entity id (CON-10001, ENG-2026-001,
// SR-2026-003, COURSE-K8S-201...): letters, digits, '-', '_', '.'.
var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// requireID returns a mandatory entity id.
func (v *validator) requireID(key string) string {
	s := v.requireString(key, 100)
	if s != "" && !idRe.MatchString(s) {
		v.addf("%s: invalid identifier %q (expected e.g. CON-10001, ENG-2026-001, SR-2026-003)", key, s)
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
// Write tools (mutating) — persist to the staffing-api service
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
		"event":               "write_audit",
		"ts":                  time.Now().UTC().Format(time.RFC3339),
		"session_id":          sessionID,
		"tool":                tool,
		"idempotency_key":     idempotencyKey,
		"staffing_api_status": status,
		"outcome":             outcome,
		"fields":              fields,
		"ids":                 ids,
	}
	raw, _ := json.Marshal(entry)
	log.Printf("AUDIT %s", raw)
}

// apiWriteResponse turns a staffing-api write result into a ToolResponse.
func apiWriteResponse(action string, result map[string]interface{}, status int, err error) ToolResponse {
	if err != nil || status >= 400 {
		return upstreamFailure(status, result, err, "")
	}
	log.Printf("✍️  %s (HTTP %d)", action, status)
	return succeed(map[string]interface{}{
		"message": action,
		"record":  result,
	})
}

func (s *ToolServer) toolCreateStaffingRequest(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	role := v.requireString("role", maxStringLen)
	body := map[string]interface{}{"role": role}
	if skills, ok := v.optStringArray("required_skills"); ok {
		body["required_skills"] = skills
	}
	if office, ok := v.optString("office", 200); ok {
		body["office"] = office
	}
	if urgency, ok := v.optEnum("urgency", enumUrgency); ok {
		body["urgency"] = urgency
	}
	if contract, ok := v.optEnum("contract_type", enumContractType); ok {
		body["contract_type"] = contract
	}
	rateMin, hasMin := v.optNumber("daily_rate_min", 0, 10_000_000)
	rateMax, hasMax := v.optNumber("daily_rate_max", 0, 10_000_000)
	if hasMin {
		body["daily_rate_min"] = rateMin
	}
	if hasMax {
		body["daily_rate_max"] = rateMax
	}
	if hasMin && hasMax && rateMin > rateMax {
		v.addf("daily_rate_min: must be <= daily_rate_max (got %v > %v)", rateMin, rateMax)
	}
	if years, ok := v.optNumber("min_years_experience", 0, 60); ok {
		body["min_years_experience"] = years
	}
	if ref, ok := v.optID("engagement_reference"); ok {
		body["engagement_reference"] = ref
	}
	if desc, ok := v.optString("description", maxStringLen); ok {
		body["description"] = desc
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  create_staffing_request session=%s role=%q", sessionID, role)
	result, status, err := s.apiRequest(http.MethodPost, "/api/staffing-requests", body, idem)
	auditWrite(sessionID, "create_staffing_request", idem, status, err, body,
		map[string]interface{}{"engagement_reference": body["engagement_reference"], "staffing_request_id": idOf(result, "staffing_request_id")})
	return apiWriteResponse(fmt.Sprintf("Staffing request '%s' created", role), result, status, err)
}

func (s *ToolServer) toolEnrollConsultantsInCourse(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	courseID := v.requireID("course_id")
	body := map[string]interface{}{}
	consultants, ok := v.optStringArray("consultants")
	if !ok || len(consultants) == 0 {
		if v.present("consultants") && ok {
			v.addf("consultants: at least one consultant id required")
		} else if !v.present("consultants") {
			v.addf("consultants: required")
		}
	} else {
		for i, c := range consultants {
			if !idRe.MatchString(c) {
				v.addf("consultants[%d]: invalid consultant id %q", i, c)
			}
		}
		body["consultants"] = consultants
	}
	if d, ok := v.optDate("start_date"); ok {
		body["start_date"] = d
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  enroll_consultants_in_course session=%s course=%s n=%d", sessionID, courseID, len(consultants))
	result, status, err := s.apiRequest(http.MethodPost, "/api/courses/"+url.PathEscape(courseID)+"/enrollments", body, idem)
	auditWrite(sessionID, "enroll_consultants_in_course", idem, status, err, body,
		map[string]interface{}{"course_id": courseID, "consultants": consultants, "enrollment_id": idOf(result, "enrollment_id")})
	return apiWriteResponse("Course enrollment registered", result, status, err)
}

func (s *ToolServer) toolUpdateConsultantAvailability(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	id := v.requireID("consultant_id")
	body := map[string]interface{}{}
	body["available"] = v.requireBool("available")
	if d, ok := v.optDate("available_from"); ok {
		body["available_from"] = d
	}
	if e, ok := v.optString("current_engagement", maxStringLen); ok {
		body["current_engagement"] = e
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  update_consultant_availability session=%s id=%s available=%v", sessionID, id, body["available"])
	result, status, err := s.apiRequest(http.MethodPut, "/api/consultants/"+url.PathEscape(id)+"/availability", body, idem)
	auditWrite(sessionID, "update_consultant_availability", idem, status, err, body,
		map[string]interface{}{"consultant_id": id})
	return apiWriteResponse("Availability updated", result, status, err)
}

func (s *ToolServer) toolCreateEngagement(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	name := v.requireString("engagement_name", maxStringLen)
	body := map[string]interface{}{"engagement_name": name}
	if d, ok := v.optDate("expected_start"); ok {
		body["expected_start"] = d
	}
	if p, ok := v.optEnum("priority", enumPriority); ok {
		body["priority"] = p
	}
	if a, ok := v.optString("practice_area", maxStringLen); ok {
		body["practice_area"] = a
	}
	if skills, ok := v.optStringArray("required_skills"); ok {
		body["required_skills"] = skills
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  create_engagement session=%s name=%q", sessionID, name)
	result, status, err := s.apiRequest(http.MethodPost, "/api/engagements", body, idem)
	auditWrite(sessionID, "create_engagement", idem, status, err, body,
		map[string]interface{}{"engagement_id": idOf(result, "engagement_id")})
	return apiWriteResponse(fmt.Sprintf("Engagement '%s' created", name), result, status, err)
}

func (s *ToolServer) toolSubmitStaffingProposal(params map[string]interface{}) ToolResponse {
	v := newValidator(params)
	sessionID := v.requireString("session_id", 200)
	requestID := v.requireID("staffing_request_id")
	fullName := v.requireString("full_name", maxStringLen)
	body := map[string]interface{}{"full_name": fullName}
	if e, ok := v.optEmail("email"); ok {
		body["email"] = e
	}
	if score, ok := v.optNumber("match_score", 0, 100); ok {
		body["match_score"] = score
	}
	if years, ok := v.optNumber("years_experience", 0, 60); ok {
		body["years_experience"] = years
	}
	idem := v.idempotencyKey()
	if resp, bad := v.result(); bad {
		return resp
	}

	log.Printf("✍️  submit_staffing_proposal session=%s request=%s", sessionID, requestID)
	result, status, err := s.apiRequest(http.MethodPost, "/api/staffing-requests/"+url.PathEscape(requestID)+"/proposals", body, idem)
	auditWrite(sessionID, "submit_staffing_proposal", idem, status, err, body,
		map[string]interface{}{"staffing_request_id": requestID, "proposal_id": idOf(result, "proposal_id")})
	return apiWriteResponse("Proposal registered", result, status, err)
}

// idOf extracts a string id field from a staffing-api response (nil when absent).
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

// condenseConsultants reduces consultant objects to the few fields needed to
// resolve later references ("the second one"), keeping the session small.
func condenseConsultants(consultants []map[string]interface{}) []map[string]interface{} {
	condensed := make([]map[string]interface{}, 0, len(consultants))
	for _, con := range consultants {
		c := map[string]interface{}{
			"first_name": con["first_name"],
			"last_name":  con["last_name"],
			"role":       con["role"],
		}
		if id, ok := con["consultant_id"]; ok {
			c["id"] = id
		}
		if conSkills, ok := con["skills"].([]interface{}); ok && len(conSkills) > 0 {
			topSkills := make([]string, 0, 2)
			for i, cs := range conSkills {
				if i >= 2 {
					break
				}
				if skillMap, ok := cs.(map[string]interface{}); ok {
					if name, ok := skillMap["name"].(string); ok {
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

// runToolServer starts the Crewline tool server.
func runToolServer() {
	cfg := configFromEnv()
	server := NewToolServer(cfg)

	port := getenvDefault("MCP_PORT", "8083")
	if !strings.HasPrefix(port, ":") {
		port = ":" + port
	}
	log.Printf("🚀 Crewline tool server starting on %s", port)
	log.Printf("📋 Endpoints: /health, /context, /list_tools, /execute_tool (%d tools)", len(toolDefinitions()))
	log.Printf("🔗 staffing-api URL: %s", cfg.StaffingAPIURL)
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
