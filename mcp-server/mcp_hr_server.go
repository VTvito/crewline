package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// getenvDefault returns the value of the environment variable named key,
// or fallback if the variable is unset or empty.
func getenvDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// Tool represents an MCP tool definition
type Tool struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Parameters  []Param `json:"parameters"`
	// Mutating marks tools that create or modify data. The Flask agent uses
	// this flag to require explicit human-in-the-loop confirmation before the
	// tool is executed.
	Mutating bool `json:"mutating,omitempty"`
}

// Param represents a tool parameter
type Param struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	// Items optionally describes the JSON-Schema of each element for array
	// params. When set, the Flask tool converter forwards it verbatim so the
	// model receives the real element shape (e.g. array-of-objects) instead of
	// defaulting to array-of-strings.
	Items map[string]interface{} `json:"items,omitempty"`
}

// ToolRequest represents a tool execution request
type ToolRequest struct {
	Tool   string                 `json:"tool"`
	Params map[string]interface{} `json:"params"`
}

// ToolResponse represents a tool execution response
type ToolResponse struct {
	Success bool        `json:"success"`
	Result  interface{} `json:"result,omitempty"`
	Error   string      `json:"error,omitempty"`
}

// HRContext holds the stateful context for HR MCP server
// This represents the centralized "memory" for all sessions
type HRContext struct {
	Sessions map[string]*Session
	mu       sync.RWMutex // Protects concurrent access to sessions
}

// Session represents a user session with projects and conversation history
type Session struct {
	ID                  string                   `json:"id"`
	Projects            map[string]Project       `json:"projects"`
	LastQueriedTenders  []map[string]interface{} `json:"last_queried_tenders"` // Store last gare results
	LastSearchResults   []map[string]interface{} `json:"last_search_results"`  // Store last employee search
	ConversationHistory []ConversationMessage    `json:"conversation_history"`
	CreatedAt           time.Time                `json:"created_at"`
	LastActivity        time.Time                `json:"last_activity"`
}

// Project represents a project/tender with required roles
type Project struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Roles       []Role    `json:"roles"`
	CreatedAt   time.Time `json:"created_at"`
}

// Role represents a required role with skills and experience
type Role struct {
	Title          string   `json:"title"`
	Seniority      string   `json:"seniority,omitempty"`
	Skills         []string `json:"skills"`
	YearsExp       int      `json:"years_exp,omitempty"`
	Certifications []string `json:"certifications,omitempty"`
}

// ConversationMessage represents a single conversation message
type ConversationMessage struct {
	Role      string    `json:"role"` // user, assistant, tool
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
}

// HRServer is our MCP server with thread-safe state
type HRServer struct {
	context  HRContext
	hrAPIURL string // base URL of the stateful hr-api REST service
}

// NewHRServer initializes the HR MCP server
func NewHRServer(hrAPIURL string) *HRServer {
	return &HRServer{
		context: HRContext{
			Sessions: make(map[string]*Session),
		},
		hrAPIURL: hrAPIURL,
	}
}

// getOrCreateSession gets an existing session or creates a new one
func (s *HRServer) getOrCreateSession(sessionID string) *Session {
	s.context.mu.Lock()
	defer s.context.mu.Unlock()

	if session, exists := s.context.Sessions[sessionID]; exists {
		session.LastActivity = time.Now()
		return session
	}

	// Create new session
	session := &Session{
		ID:                  sessionID,
		Projects:            make(map[string]Project),
		ConversationHistory: []ConversationMessage{},
		CreatedAt:           time.Now(),
		LastActivity:        time.Now(),
	}
	s.context.Sessions[sessionID] = session
	return session
}

// startSessionCleanup starts a background goroutine to clean up old sessions
// Sessions not accessed for more than MAX_SESSION_IDLE_TIME are deleted
func (s *HRServer) startSessionCleanup() {
	const MAX_SESSION_IDLE_TIME = 2 * time.Hour
	const CLEANUP_INTERVAL = 30 * time.Minute

	go func() {
		ticker := time.NewTicker(CLEANUP_INTERVAL)
		defer ticker.Stop()

		for range ticker.C {
			s.context.mu.Lock()

			now := time.Now()
			deleted := 0

			for sessionID, session := range s.context.Sessions {
				if now.Sub(session.LastActivity) > MAX_SESSION_IDLE_TIME {
					delete(s.context.Sessions, sessionID)
					deleted++
					log.Printf("🧹 Deleted idle session: %s (inactive for %v)", sessionID, now.Sub(session.LastActivity))
				}
			}

			remaining := len(s.context.Sessions)
			s.context.mu.Unlock()

			if deleted > 0 {
				log.Printf("🧹 Session cleanup: deleted %d old sessions, %d remaining", deleted, remaining)
			}
		}
	}()
}

// handleContext returns the current context (GET) or specific session context
func (s *HRServer) handleContext(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	log.Printf("📞 Context request received: %s", r.URL.Path)

	// Check if requesting specific session via query param
	sessionID := r.URL.Query().Get("session_id")
	if sessionID != "" {
		// Get or create session automatically (don't return 404)
		session := s.getOrCreateSession(sessionID)

		log.Printf("✅ Returning context for session: %s (existed: %v)", sessionID, session.ID != "")
		json.NewEncoder(w).Encode(session)
		return
	}

	// Check if requesting specific session via path
	path := r.URL.Path
	if strings.HasPrefix(path, "/context/session/") {
		sessionID := strings.TrimPrefix(path, "/context/session/")

		// Get or create session automatically (don't return 404)
		session := s.getOrCreateSession(sessionID)

		json.NewEncoder(w).Encode(session)
		return
	}

	// Return all sessions overview
	s.context.mu.RLock()
	defer s.context.mu.RUnlock()

	overview := map[string]interface{}{
		"total_sessions": len(s.context.Sessions),
		"sessions":       []string{},
	}

	for id := range s.context.Sessions {
		overview["sessions"] = append(overview["sessions"].([]string), id)
	}

	json.NewEncoder(w).Encode(overview)
}

// handleListTools implements MCP tool discovery
func (s *HRServer) handleListTools(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	tools := []Tool{
		{
			Name:        "define_project_requirements",
			Description: "Save a project's requirements into the session context for later reuse",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "project_name", Type: "string", Required: true},
				{Name: "description", Type: "string", Required: false},
				{Name: "roles", Type: "array", Required: true, Items: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"title":     map[string]interface{}{"type": "string", "description": "Role title, e.g. 'Senior Backend Developer'"},
						"seniority": map[string]interface{}{"type": "string", "description": "Seniority level, e.g. 'junior', 'mid', 'senior'"},
						"skills":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Required skills for the role"},
						"years_exp": map[string]interface{}{"type": "integer", "description": "Years of experience required"},
					},
					"required": []string{"title", "skills"},
				}},
			},
		},
		{
			Name:        "search_employees",
			Description: "Search available employees with specific skills. If 'skills' is empty, returns ALL employees (optionally filtered by availability via 'disponibile' or by role via 'ruolo').",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "skills", Type: "array", Required: false},
				{Name: "disponibile", Type: "boolean", Required: false},
				{Name: "ruolo", Type: "string", Required: false},
			},
		},
		{
			Name:        "analyze_skill_gap",
			Description: "Analyze the skill gap for a tender (by tender_id) and suggest training courses or recruiting",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "tender_id", Type: "string", Required: true},
			},
		},
		{
			Name:        "get_course_recommendations",
			Description: "Get training course recommendations for a missing skill (parameter 'competenza_mancante')",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "competenza_mancante", Type: "string", Required: true},
			},
		},
		{
			Name:        "list_all_tenders",
			Description: "List all planned tenders in the system, without filters",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
			},
		},
		{
			Name:        "list_incomplete_tenders",
			Description: "List only tenders that are not fully covered (with coverage gaps), for prioritization",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
			},
		},
		{
			Name:        "get_employee_by_name",
			Description: "Find a specific employee by first name ('nome') and/or last name ('cognome'). Returns full details (id, email, phone, skills, experience).",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "nome", Type: "string", Required: false},
				{Name: "cognome", Type: "string", Required: false},
			},
		},
		{
			Name:        "list_job_positions",
			Description: "List all open job positions, with optional filters by status ('stato') and urgency ('urgenza')",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "stato", Type: "string", Required: false},
				{Name: "urgenza", Type: "string", Required: false},
			},
		},
		{
			Name:        "get_job_position_details",
			Description: "Retrieve full details of a specific job position by ID (e.g. JP-2025-042)",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "id_job_position", Type: "string", Required: true},
			},
		},
		{
			Name:        "list_job_applications",
			Description: "List all applications received for a specific job position, sorted by match score",
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "id_job_position", Type: "string", Required: true},
			},
		},
		// ---- Write tools (mutating, require human-in-the-loop confirmation) ----
		{
			Name:        "create_job_position",
			Description: "Open a new job position (recruiting). Use after a skill-gap analysis to start hiring for a missing role. Persists the position so it appears in subsequent listings.",
			Mutating:    true,
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "ruolo", Type: "string", Required: true},
				{Name: "required_skills", Type: "array", Required: false},
				{Name: "sede", Type: "string", Required: false},
				{Name: "urgenza", Type: "string", Required: false},
				{Name: "contratto", Type: "string", Required: false},
				{Name: "ral_min", Type: "number", Required: false},
				{Name: "ral_max", Type: "number", Required: false},
				{Name: "anni_esperienza_min", Type: "number", Required: false},
				{Name: "tender_reference", Type: "string", Required: false},
				{Name: "descrizione", Type: "string", Required: false},
			},
		},
		{
			Name:        "enroll_employees_in_course",
			Description: "Enroll one or more employees in a training course (by id_corso). Use after a skill-gap analysis to upskill on a missing competency.",
			Mutating:    true,
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "id_corso", Type: "string", Required: true},
				{Name: "dipendenti", Type: "array", Required: true},
				{Name: "data_inizio", Type: "string", Required: false},
			},
		},
		{
			Name:        "update_employee_availability",
			Description: "Update an employee's availability (assign to a project or free them up). Set 'disponibile' and optionally a return date and current project.",
			Mutating:    true,
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "id_dipendente", Type: "string", Required: true},
				{Name: "disponibile", Type: "boolean", Required: true},
				{Name: "data_disponibilita", Type: "string", Required: false},
				{Name: "progetto_corrente", Type: "string", Required: false},
			},
		},
		{
			Name:        "create_tender",
			Description: "Create a new tender (gara) in the system with its required skills. Persists server-side so it appears in subsequent tender listings.",
			Mutating:    true,
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "tender_name", Type: "string", Required: true},
				{Name: "data_prevista", Type: "string", Required: false},
				{Name: "priorita", Type: "string", Required: false},
				{Name: "ambito", Type: "string", Required: false},
				{Name: "required_skills", Type: "array", Required: false},
			},
		},
		{
			Name:        "submit_candidature",
			Description: "Register a candidate application for a job position (by id_job_position).",
			Mutating:    true,
			Parameters: []Param{
				{Name: "session_id", Type: "string", Required: true},
				{Name: "id_job_position", Type: "string", Required: true},
				{Name: "nome_completo", Type: "string", Required: true},
				{Name: "email", Type: "string", Required: false},
				{Name: "match_score", Type: "number", Required: false},
				{Name: "anni_esperienza", Type: "number", Required: false},
			},
		},
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"tools": tools,
	})
} // handleToolExecution routes tool requests to the appropriate handler
func (s *HRServer) handleToolExecution(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req ToolRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Invalid request: %v", err),
		})
		return
	}

	log.Printf("📞 Tool execution request: %s with params: %v", req.Tool, req.Params)

	// Route to the appropriate tool handler
	var response ToolResponse
	switch req.Tool {
	case "define_project_requirements":
		response = s.toolDefineProject(req.Params)
	case "search_employees":
		response = s.toolSearchEmployees(req.Params)
	case "analyze_skill_gap":
		response = s.toolAnalyzeSkillGap(req.Params)
	case "get_course_recommendations":
		response = s.toolGetCourseRecommendations(req.Params)
	case "list_all_tenders":
		response = s.toolListAllTenders(req.Params)
	case "list_incomplete_tenders":
		response = s.toolListIncompleteTenders(req.Params)
	case "get_employee_by_name":
		response = s.toolGetEmployeeByName(req.Params)
	case "list_job_positions":
		response = s.toolListJobPositions(req.Params)
	case "get_job_position_details":
		response = s.toolGetJobPositionDetails(req.Params)
	case "list_job_applications":
		response = s.toolListJobApplications(req.Params)
	case "create_job_position":
		response = s.toolCreateJobPosition(req.Params)
	case "enroll_employees_in_course":
		response = s.toolEnrollEmployeesInCourse(req.Params)
	case "update_employee_availability":
		response = s.toolUpdateEmployeeAvailability(req.Params)
	case "create_tender":
		response = s.toolCreateTender(req.Params)
	case "submit_candidature":
		response = s.toolSubmitCandidature(req.Params)
	default:
		response = ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Unknown tool: %s", req.Tool),
		}
	}

	// Log result
	if response.Success {
		log.Printf("✅ Tool '%s' executed successfully", req.Tool)
	} else {
		log.Printf("❌ Tool '%s' failed: %s", req.Tool, response.Error)
	}

	json.NewEncoder(w).Encode(response)
}

// toolDefineProject saves project requirements to session context
func (s *HRServer) toolDefineProject(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter required"}
	}

	projectName, ok := params["project_name"].(string)
	if !ok || projectName == "" {
		return ToolResponse{Success: false, Error: "project_name parameter required"}
	}

	// Parse roles array (if provided)
	roles := []Role{}
	rolesData, hasRoles := params["roles"].([]interface{})

	if hasRoles && len(rolesData) > 0 {
		// Parse structured roles
		for _, roleData := range rolesData {
			roleMap, ok := roleData.(map[string]interface{})
			if !ok {
				continue
			}

			role := Role{
				Title:     getStringOrEmpty(roleMap, "title"),
				Seniority: getStringOrEmpty(roleMap, "seniority"),
			}

			// Parse skills
			if skillsData, ok := roleMap["skills"].([]interface{}); ok {
				for _, skill := range skillsData {
					if skillStr, ok := skill.(string); ok {
						role.Skills = append(role.Skills, skillStr)
					}
				}
			}

			// Parse years_exp
			if yearsExp, ok := roleMap["years_exp"].(float64); ok {
				role.YearsExp = int(yearsExp)
			}

			roles = append(roles, role)
		}
	} else {
		// Fallback: extract skills from description if roles not provided
		description := getStringOrEmpty(params, "description")
		if description != "" {
			// Extract potential skills from description (basic heuristic)
			// Look for common tech keywords
			skills := extractSkillsFromText(description)
			if len(skills) > 0 {
				roles = append(roles, Role{
					Title:  "Role from Description",
					Skills: skills,
				})
			}
		}
	}

	// Validate at least some roles were extracted
	if len(roles) == 0 {
		return ToolResponse{Success: false, Error: "roles parameter required or description must contain skills"}
	}

	// Get or create session
	session := s.getOrCreateSession(sessionID)

	// Save project
	project := Project{
		Name:        projectName,
		Description: getStringOrEmpty(params, "description"),
		Roles:       roles,
		CreatedAt:   time.Now(),
	}

	s.context.mu.Lock()
	session.Projects[projectName] = project
	s.context.mu.Unlock()

	// Log with skills details
	totalSkills := 0
	for _, role := range roles {
		totalSkills += len(role.Skills)
	}
	log.Printf("✅ Project '%s' saved for session %s with %d role(s) and %d total skill(s)",
		projectName, sessionID, len(roles), totalSkills)

	// Log skills for debugging
	if len(roles) > 0 && len(roles[0].Skills) > 0 {
		log.Printf("   📋 Skills: %v", roles[0].Skills)
	}

	return ToolResponse{
		Success: true,
		Result: map[string]interface{}{
			"message":      fmt.Sprintf("Progetto '%s' salvato con successo", projectName),
			"project_name": projectName,
			"roles_count":  len(roles),
			"roles":        roles,
		},
	}
}

// toolSearchEmployees searches for employees via hr-api HR Employees API
func (s *HRServer) toolSearchEmployees(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter required"}
	}

	// Skills parameter is now OPTIONAL
	skills := []string{}
	if skillsData, ok := params["skills"].([]interface{}); ok && len(skillsData) > 0 {
		// Convert skills to string array
		for _, skill := range skillsData {
			if skillStr, ok := skill.(string); ok {
				skills = append(skills, skillStr)
			}
		}
	}
	// If no skills provided, search ALL employees (filtered by disponibile/ruolo if present)

	// Build hr-api URL
	baseURL := fmt.Sprintf("%s/api/dipendenti", s.hrAPIURL)

	// Build query params with URL encoding
	queryParams := ""
	if len(skills) > 0 {
		skillsParam := url.QueryEscape(strings.Join(skills, ","))
		queryParams = fmt.Sprintf("?competenze=%s", skillsParam)
	}

	if disponibile, ok := params["disponibile"].(bool); ok {
		if queryParams == "" {
			queryParams = fmt.Sprintf("?disponibile=%t", disponibile)
		} else {
			queryParams += fmt.Sprintf("&disponibile=%t", disponibile)
		}
	}

	if ruolo, ok := params["ruolo"].(string); ok && ruolo != "" {
		if queryParams == "" {
			queryParams = fmt.Sprintf("?ruolo=%s", url.QueryEscape(ruolo))
		} else {
			queryParams += fmt.Sprintf("&ruolo=%s", url.QueryEscape(ruolo))
		}
	}

	fullURL := baseURL + queryParams
	log.Printf("🔍 Calling hr-api HR Employees API: %s", fullURL)

	// Call hr-api
	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error creating request: %v", err)}
	}

	req.Header.Set("X-Scenario", "success")
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("❌ hr-api API call failed: %v", err)
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error calling hr-api: %v", err)}
	}
	defer resp.Body.Close()

	// Check status code
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Printf("⚠️  hr-api returned non-OK status: %d, body: %s", resp.StatusCode, string(body))
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("hr-api API error: status %d", resp.StatusCode),
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("❌ Error reading response: %v", err)
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error reading response: %v", err)}
	}

	// Parse response
	var apiResponse map[string]interface{}
	if err := json.Unmarshal(body, &apiResponse); err != nil {
		log.Printf("❌ Error parsing JSON response: %v, body: %s", err, string(body))
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error parsing response: %v", err)}
	}

	// Extract employees array
	dipendentiArray, ok := apiResponse["dipendenti"].([]interface{})
	if !ok {
		log.Printf("⚠️  Could not extract employees from response (key 'dipendenti' not found)")
		return ToolResponse{Success: false, Error: "Invalid API response format"}
	}

	// hr-api applies the competenze/disponibile/ruolo filters server-side
	// (passed above as query params), so the returned list is already the
	// matching set — no client-side filtering needed.
	filteredEmployees := make([]map[string]interface{}, 0, len(dipendentiArray))
	for _, emp := range dipendentiArray {
		if empMap, ok := emp.(map[string]interface{}); ok {
			filteredEmployees = append(filteredEmployees, empMap)
		}
	}

	log.Printf("📦 hr-api returned %d employees matching criteria", len(filteredEmployees))

	// CONDENSE employees before saving to session context (reduce token overhead)
	condensedEmployees := condenseEmployees(filteredEmployees)

	// Save CONDENSED filtered results to session context
	s.context.mu.Lock()
	session, exists := s.context.Sessions[sessionID]
	if !exists {
		session = &Session{
			ID:                 sessionID,
			Projects:           make(map[string]Project),
			LastQueriedTenders: []map[string]interface{}{},
			LastSearchResults:  []map[string]interface{}{},
			CreatedAt:          time.Now(),
		}
		s.context.Sessions[sessionID] = session
	}

	// Store CONDENSED employees (not full objects!)
	session.LastSearchResults = condensedEmployees
	session.LastActivity = time.Now()
	s.context.mu.Unlock()

	log.Printf("💾 Saved %d filtered employees to session context (condensed format)", len(condensedEmployees))

	return ToolResponse{
		Success: true,
		Result: map[string]interface{}{
			"employees":        filteredEmployees, // Return FILTERED results only
			"skills":           skills,
			"count":            len(filteredEmployees),
			"total_unfiltered": len(dipendentiArray), // For debugging
		},
	}
}

// toolGetEmployeeByName searches for a specific employee by name and/or surname
func (s *HRServer) toolGetEmployeeByName(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter required"}
	}

	nome, hasNome := params["nome"].(string)
	cognome, hasCognome := params["cognome"].(string)

	if !hasNome && !hasCognome {
		return ToolResponse{Success: false, Error: "At least one of 'nome' or 'cognome' parameter required"}
	}

	// Build hr-api URL - fetch all employees (no filter)
	baseURL := fmt.Sprintf("%s/api/dipendenti", s.hrAPIURL)
	log.Printf("🔍 Calling hr-api HR Employees API to search by name: %s", baseURL)

	// Call hr-api
	req, err := http.NewRequest("GET", baseURL, nil)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error creating request: %v", err)}
	}

	req.Header.Set("X-Scenario", "success")
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("❌ hr-api API call failed: %v", err)
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error calling hr-api: %v", err)}
	}
	defer resp.Body.Close()

	// Check status code
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Printf("⚠️  hr-api returned non-OK status: %d, body: %s", resp.StatusCode, string(body))
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("hr-api API error: status %d", resp.StatusCode),
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("❌ Error reading response: %v", err)
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error reading response: %v", err)}
	}

	// Parse response
	var apiResponse map[string]interface{}
	if err := json.Unmarshal(body, &apiResponse); err != nil {
		log.Printf("❌ Error parsing JSON response: %v, body: %s", err, string(body))
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error parsing response: %v", err)}
	}

	// Filter employees by name/cognome
	dipendentiArray, ok := apiResponse["dipendenti"].([]interface{})
	if !ok {
		return ToolResponse{Success: false, Error: "Could not extract employees from API response"}
	}

	matchedEmployees := []map[string]interface{}{}
	for _, emp := range dipendentiArray {
		empMap, ok := emp.(map[string]interface{})
		if !ok {
			continue
		}

		empNome, _ := empMap["nome"].(string)
		empCognome, _ := empMap["cognome"].(string)

		// Match by name and/or surname (case-insensitive)
		nameMatch := !hasNome || strings.EqualFold(empNome, nome)
		cognomeMatch := !hasCognome || strings.EqualFold(empCognome, cognome)

		if nameMatch && cognomeMatch {
			matchedEmployees = append(matchedEmployees, empMap)
		}
	}

	log.Printf("✅ Found %d employees matching name criteria", len(matchedEmployees))

	// Save search results to session context
	s.context.mu.Lock()
	session, exists := s.context.Sessions[sessionID]
	if !exists {
		session = &Session{
			ID:                 sessionID,
			Projects:           make(map[string]Project),
			LastQueriedTenders: []map[string]interface{}{},
			LastSearchResults:  []map[string]interface{}{},
			CreatedAt:          time.Now(),
		}
		s.context.Sessions[sessionID] = session
	}

	// Store matched employees
	session.LastSearchResults = matchedEmployees
	session.LastActivity = time.Now()
	s.context.mu.Unlock()

	return ToolResponse{
		Success: true,
		Result: map[string]interface{}{
			"employees": matchedEmployees,
			"count":     len(matchedEmployees),
			"query":     map[string]string{"nome": nome, "cognome": cognome},
		},
	}
}

// toolAnalyzeSkillGap analyzes skill gap for a tender
func (s *HRServer) toolAnalyzeSkillGap(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter required"}
	}

	tenderID, ok := params["tender_id"].(string)
	if !ok || tenderID == "" {
		return ToolResponse{Success: false, Error: "tender_id parameter required"}
	}

	log.Printf("🔍 Analyzing skill gap for tender: %s", tenderID)

	// Fetch the full tender list and find the target tender by id client-side.
	// Original endpoint: /gare/{tender_id}/gap (doesn't work with the Groovy dispatcher).
	// Alternative: GET /gare and filter by ID locally.
	url := fmt.Sprintf("%s/api/gare", s.hrAPIURL)
	log.Printf("📊 Calling hr-api tenders API (client-side filtering for %s): %s", tenderID, url)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error creating request: %v", err)}
	}

	req.Header.Set("X-Scenario", "success")
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error calling hr-api: %v", err)}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error reading response: %v", err)}
	}

	// Handle HTTP error status codes
	if resp.StatusCode != http.StatusOK {
		log.Printf("❌ Gap Analysis API returned status %d: %s", resp.StatusCode, string(body))

		switch resp.StatusCode {
		case http.StatusNotFound:
			return ToolResponse{
				Success: false,
				Error:   fmt.Sprintf("Tender %s not found. Check the ID and try again.", tenderID),
			}
		case http.StatusUnauthorized:
			return ToolResponse{Success: false, Error: "Not authorized to access the API"}
		case http.StatusInternalServerError:
			return ToolResponse{Success: false, Error: "Internal error in the tender planning system"}
		default:
			return ToolResponse{
				Success: false,
				Error:   fmt.Sprintf("API error (HTTP %d): %s", resp.StatusCode, string(body)),
			}
		}
	}

	// Parse response (expecting list of gare)
	var responseData map[string]interface{}
	if err := json.Unmarshal(body, &responseData); err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error parsing response: %v", err)}
	}

	// Find the requested gara by ID
	tendersArray, ok := responseData["tenders"].([]interface{})
	if !ok {
		return ToolResponse{Success: false, Error: "Invalid API response format"}
	}

	var targetTender map[string]interface{}
	for _, gara := range tendersArray {
		tenderMap, ok := gara.(map[string]interface{})
		if !ok {
			continue
		}

		if tid, ok := tenderMap["tender_id"].(string); ok && tid == tenderID {
			targetTender = tenderMap
			break
		}
	}

	if targetTender == nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Tender %s not found. Check the ID and try again.", tenderID),
		}
	}

	log.Printf("✅ Found gara: %s - %s", targetTender["tender_id"], targetTender["tender_name"])

	// Extract gap information from stato_copertura
	statoCopertura, ok := targetTender["stato_copertura"].(map[string]interface{})
	if !ok {
		return ToolResponse{Success: false, Error: "Missing stato_copertura in tender data"}
	}

	coperto, _ := statoCopertura["coperto"].(bool)
	gapTotali := 0
	if gt, ok := statoCopertura["gap_totali"].(float64); ok {
		gapTotali = int(gt)
	}

	// Extract missing skills from required_skills
	missingSkills := []string{}
	if !coperto && gapTotali > 0 {
		if competenzeRichieste, ok := targetTender["required_skills"].([]interface{}); ok {
			for _, comp := range competenzeRichieste {
				if compStr, ok := comp.(string); ok {
					missingSkills = append(missingSkills, compStr)
				}
			}
		}
	}

	// Build gap analysis result
	gapData := map[string]interface{}{
		"tender_id":           targetTender["tender_id"],
		"tender_name":         targetTender["tender_name"],
		"coperto":             coperto,
		"gap_totali":          gapTotali,
		"competenze_mancanti": missingSkills,
		"required_skills":     targetTender["required_skills"],
		"risorse_assegnate":   targetTender["risorse_assegnate"],
	}

	// Search for employees with relevant skills (even partial matches)
	// Usa TUTTE le competenze richieste, ma poi applica una soglia minima
	// di match per evitare che "ANY skill" porti a 44/44 dipendenti.
	matchingEmployees := []interface{}{}
	requiredSkills := []string{}
	if compReq, ok := targetTender["required_skills"].([]interface{}); ok {
		for _, c := range compReq {
			if skill, ok := c.(string); ok {
				requiredSkills = append(requiredSkills, skill)
			}
		}
	}
	if len(requiredSkills) > 0 {
		log.Printf("🔍 Searching employees with ANY of required skills: %v", requiredSkills)
		employeesResp := s.toolSearchEmployees(map[string]interface{}{
			"session_id": sessionID,
			"skills":     requiredSkills, // ALL skills (not just missing)
		})
		log.Printf("DEBUG: employeesResp.Success=%v, Result type=%T", employeesResp.Success, employeesResp.Result)
		if employeesResp.Success {
			if result, ok := employeesResp.Result.(map[string]interface{}); ok {
				log.Printf("DEBUG: result is map, has 'employees' key=%v", result["employees"] != nil)
				log.Printf("DEBUG: result['employees'] type=%T", result["employees"])

				// CRITICAL FIX: result["employees"] is []map[string]interface{}, NOT []interface{}
				// toolSearchEmployees returns filteredEmployees which is []map[string]interface{}
				var employeesData []map[string]interface{}

				// Try direct type ([]map[string]interface{})
				if data, ok := result["employees"].([]map[string]interface{}); ok {
					employeesData = data
					log.Printf("✅ Type assertion SUCCESS: found %d employees ([]map[string]interface{})", len(employeesData))
				} else if dataInterface, ok := result["employees"].([]interface{}); ok {
					// Fallback: convert []interface{} to []map[string]interface{}
					for _, item := range dataInterface {
						if empMap, ok := item.(map[string]interface{}); ok {
							employeesData = append(employeesData, empMap)
						}
					}
					log.Printf("✅ Type assertion SUCCESS (converted): found %d employees ([]interface{} → []map)", len(employeesData))
				} else {
					log.Printf("⚠️  Type assertion FAILED: result['employees'] is %T (expected []map[string]interface{} or []interface{})", result["employees"])
				}

				if len(employeesData) > 0 {
					log.Printf("✅ Found %d employees with ANY skill match, applying score threshold", len(employeesData))

					// Calcola punteggio per ogni dipendente: quante skill richieste matcha
					type scoredEmployee struct {
						data  map[string]interface{}
						score int
					}

					var scored []scoredEmployee
					for _, empMap := range employeesData {

						// Conta quante competenze richieste sono presenti nelle competenze del dipendente
						matchedSkills := 0
						if empCompetenze, ok := empMap["competenze"].([]interface{}); ok {
							for _, comp := range empCompetenze {
								compMap, ok := comp.(map[string]interface{})
								if !ok {
									continue
								}
								compNome, _ := compMap["nome"].(string)
								for _, req := range requiredSkills {
									if strings.EqualFold(compNome, req) {
										matchedSkills++
										break
									}
								}
							}
						}

						if matchedSkills > 0 { // considera solo chi ha almeno 1 competenza rilevante
							scored = append(scored, scoredEmployee{data: empMap, score: matchedSkills})
						}
					}

					// Ordina per numero di competenze matchate (desc)
					sort.Slice(scored, func(i, j int) bool {
						return scored[i].score > scored[j].score
					})

					// Applica soglia minima: almeno 2 skill su N (se N>=3), altrimenti >=1
					minScore := 1
					if len(requiredSkills) >= 3 {
						minScore = 2
					}

					maxCandidates := 10
					for _, se := range scored {
						if se.score < minScore {
							continue
						}
						matchingEmployees = append(matchingEmployees, se.data)
						if len(matchingEmployees) >= maxCandidates {
							break
						}
					}

					log.Printf("✅ Selected %d top employees (minScore=%d, max=%d) for gap analysis", len(matchingEmployees), minScore, maxCandidates)
				}
			} else {
				log.Printf("⚠️ Could not extract employees from API response")
			}
		}
	}

	// Get course recommendations for missing skills
	courses := []interface{}{}
	if len(missingSkills) > 0 {
		coursesResp := s.toolGetCourseRecommendations(map[string]interface{}{
			"session_id":          sessionID,
			"competenza_mancante": missingSkills[0], // Get recommendations for first missing skill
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

	return ToolResponse{
		Success: true,
		Result: map[string]interface{}{
			"tender_id":           tenderID,
			"gap_analysis":        gapData,
			"missing_skills":      missingSkills,
			"matching_employees":  matchingEmployees,
			"course_suggestions":  courses,
			"recommendation_type": "upskilling",
		},
	}
}

// toolGetCourseRecommendations gets course recommendations from hr-api
func (s *HRServer) toolGetCourseRecommendations(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter required"}
	}

	// Try both parameter names for compatibility (AI might use either)
	competenzaMancante, ok := params["competenza_mancante"].(string)
	if !ok || competenzaMancante == "" {
		// Fallback: try "competenza_target" (alternative name some AIs use)
		competenzaMancante, ok = params["competenza_target"].(string)
		if !ok || competenzaMancante == "" {
			return ToolResponse{Success: false, Error: "competenza_mancante or competenza_target parameter required"}
		}
		log.Printf("⚠️  Using 'competenza_target' parameter (should be 'competenza_mancante')")
	}

	// Call hr-api Course Recommendations API
	// Note: API uses "competenza_mancante" parameter name
	url := fmt.Sprintf("%s/api/corsi/raccomandazioni?competenza_mancante=%s",
		s.hrAPIURL, url.QueryEscape(competenzaMancante))
	log.Printf("📚 Calling hr-api Course Recommendations API: %s", url)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error creating request: %v", err)}
	}

	req.Header.Set("X-Scenario", "success")
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error calling hr-api: %v", err)}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error reading response: %v", err)}
	}

	// Check HTTP status code BEFORE parsing JSON
	if resp.StatusCode != http.StatusOK {
		log.Printf("❌ hr-api Course API error: Status %d, Body: %s", resp.StatusCode, string(body))
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("hr-api API error (HTTP %d): %s", resp.StatusCode, string(body)),
		}
	}

	// Parse response
	var coursesData interface{}
	if err := json.Unmarshal(body, &coursesData); err != nil {
		log.Printf("❌ JSON parse error for competenza '%s': %v, body: %s", competenzaMancante, err, string(body))
		return ToolResponse{Success: false, Error: fmt.Sprintf("Error parsing response: %v", err)}
	}

	log.Printf("✅ Found course recommendations for %s", competenzaMancante)

	return ToolResponse{
		Success: true,
		Result: map[string]interface{}{
			"courses":             coursesData,
			"competenza_mancante": competenzaMancante,
		},
	}
}

// Helper functions

func getStringOrEmpty(m map[string]interface{}, key string) string {
	if val, ok := m[key].(string); ok {
		return val
	}
	return ""
}

// Helper function: contains checks if a string slice contains a specific item
// Currently unused but kept as utility for future enhancements
func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// condenseEmployees reduces employee objects to minimal fields for session context
// This dramatically reduces token overhead in Flask system prompt
func condenseEmployees(employees []map[string]interface{}) []map[string]interface{} {
	condensed := make([]map[string]interface{}, 0, len(employees))

	for _, emp := range employees {
		// Extract only essential fields (not full details)
		condensedEmp := map[string]interface{}{
			"nome":    emp["nome"],
			"cognome": emp["cognome"],
			"ruolo":   emp["ruolo"],
		}

		// Add ID if present
		if id, ok := emp["id_dipendente"]; ok {
			condensedEmp["id"] = id
		}

		// Add top 2 skills only (not full competenze array)
		if competenze, ok := emp["competenze"].([]interface{}); ok && len(competenze) > 0 {
			topSkills := make([]string, 0, 2)
			for i, comp := range competenze {
				if i >= 2 {
					break // Max 2 skills
				}
				if compMap, ok := comp.(map[string]interface{}); ok {
					if skillName, ok := compMap["nome"].(string); ok {
						topSkills = append(topSkills, skillName)
					}
				}
			}
			if len(topSkills) > 0 {
				condensedEmp["top_skills"] = topSkills
			}
		}

		condensed = append(condensed, condensedEmp)
	}

	return condensed
}

// extractSkillsFromText extracts technology skills from text using keyword matching
func extractSkillsFromText(text string) []string {
	// Common tech skills to look for (case-insensitive)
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
	foundMap := make(map[string]bool) // Avoid duplicates

	for _, skill := range commonSkills {
		skillLower := strings.ToLower(skill)
		if strings.Contains(textLower, skillLower) {
			// Add original casing
			if !foundMap[skill] {
				found = append(found, skill)
				foundMap[skill] = true
			}
		}
	}

	return found
}

// toolListAllTenders retrieves all planned gare without filters
func (s *HRServer) toolListAllTenders(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter is required"}
	}

	log.Printf("📋 Listing all gare for session: %s", sessionID)

	// Call hr-api API
	url := fmt.Sprintf("%s/api/gare", s.hrAPIURL)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Failed to create request: %v", err)}
	}

	req.Header.Set("X-Scenario", "success")
	log.Printf("🔍 Calling hr-api Gare API: %s", url)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Failed to call hr-api: %v", err)}
	}
	defer resp.Body.Close()

	// Validate status code
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		log.Printf("❌ hr-api API error: Status %d, Body: %s", resp.StatusCode, string(bodyBytes))
		return ToolResponse{Success: false, Error: fmt.Sprintf("hr-api returned status %d", resp.StatusCode)}
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Failed to parse response: %v", err)}
	}

	log.Printf("✅ Successfully retrieved %v gare", result["totale"])

	// Save gare list to session context for future reference
	s.context.mu.Lock()
	session, exists := s.context.Sessions[sessionID]
	if !exists {
		session = &Session{
			ID:                 sessionID,
			Projects:           make(map[string]Project),
			LastQueriedTenders: []map[string]interface{}{},
			CreatedAt:          time.Now(),
		}
		s.context.Sessions[sessionID] = session
	}

	// Store gare list (extract from result)
	if tendersData, ok := result["tenders"].([]interface{}); ok {
		session.LastQueriedTenders = make([]map[string]interface{}, 0)
		for _, gara := range tendersData {
			if tenderMap, ok := gara.(map[string]interface{}); ok {
				session.LastQueriedTenders = append(session.LastQueriedTenders, tenderMap)
			}
		}
		log.Printf("💾 Saved %d gare to session context", len(session.LastQueriedTenders))
	} else {
		log.Printf("⚠️  Could not extract gare from response (key 'gare' not found or not array)")
	}
	session.LastActivity = time.Now()
	s.context.mu.Unlock()

	return ToolResponse{
		Success: true,
		Result:  result,
	}
}

// toolListIncompleteTenders retrieves only gare with coverage gaps (coperto=false)
func (s *HRServer) toolListIncompleteTenders(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{Success: false, Error: "session_id parameter is required"}
	}

	log.Printf("📋 Listing incomplete gare (with gaps) for session: %s", sessionID)

	// Call hr-api API (same endpoint, will filter in code)
	url := fmt.Sprintf("%s/api/gare", s.hrAPIURL)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Failed to create request: %v", err)}
	}

	req.Header.Set("X-Scenario", "success")
	log.Printf("🔍 Calling hr-api Gare API: %s", url)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Failed to call hr-api: %v", err)}
	}
	defer resp.Body.Close()

	// Validate status code
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		log.Printf("❌ hr-api API error: Status %d, Body: %s", resp.StatusCode, string(bodyBytes))
		return ToolResponse{Success: false, Error: fmt.Sprintf("hr-api returned status %d", resp.StatusCode)}
	}

	var apiResult map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&apiResult); err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("Failed to parse response: %v", err)}
	}

	// Filter only incomplete gare (coperto=false)
	gare, ok := apiResult["tenders"].([]interface{})
	if !ok {
		return ToolResponse{Success: false, Error: "Invalid response format from API"}
	}

	incompleteTenders := []interface{}{}
	for _, gara := range gare {
		tenderMap, ok := gara.(map[string]interface{})
		if !ok {
			continue
		}

		// Check stato_copertura.coperto field
		if statoCopertura, ok := tenderMap["stato_copertura"].(map[string]interface{}); ok {
			if coperto, ok := statoCopertura["coperto"].(bool); ok && !coperto {
				incompleteTenders = append(incompleteTenders, gara)
			}
		}
	}

	log.Printf("✅ Found %d incomplete gare out of %d total", len(incompleteTenders), len(gare))

	// Save incomplete gare to session context (get session first, then lock)
	session := s.getOrCreateSession(sessionID)
	s.context.mu.Lock()
	session.LastQueriedTenders = make([]map[string]interface{}, 0)
	for _, gara := range incompleteTenders {
		if tenderMap, ok := gara.(map[string]interface{}); ok {
			session.LastQueriedTenders = append(session.LastQueriedTenders, tenderMap)
		}
	}
	session.LastActivity = time.Now()
	s.context.mu.Unlock()
	log.Printf("💾 Saved %d incomplete gare to session context", len(session.LastQueriedTenders))

	result := map[string]interface{}{
		"tenders": incompleteTenders,
		"totale":  len(incompleteTenders),
	}

	return ToolResponse{
		Success: true,
		Result:  result,
	}
}

// toolListJobPositions lista tutte le job positions aperte
func (s *HRServer) toolListJobPositions(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{
			Success: false,
			Error:   "session_id is required",
		}
	}

	// Costruisco URL con parametri opzionali
	baseURL := fmt.Sprintf("%s/api/job-positions", s.hrAPIURL)
	queryParams := url.Values{}

	if stato, ok := params["stato"].(string); ok && stato != "" {
		queryParams.Add("stato", stato)
	}
	if urgenza, ok := params["urgenza"].(string); ok && urgenza != "" {
		queryParams.Add("urgenza", urgenza)
	}

	fullURL := baseURL
	if len(queryParams) > 0 {
		fullURL = fmt.Sprintf("%s?%s", baseURL, queryParams.Encode())
	}

	log.Printf("🔍 Calling hr-api Job Positions API: %s", fullURL)

	resp, err := http.Get(fullURL)
	if err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to call hr-api API: %v", err),
		}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to read response: %v", err),
		}
	}

	if resp.StatusCode != http.StatusOK {
		log.Printf("⚠️  hr-api returned non-OK status: %d, body: %s", resp.StatusCode, string(body))
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("hr-api API error: status %d", resp.StatusCode),
		}
	}

	var result interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse JSON: %v", err),
		}
	}

	log.Printf("✅ Job positions retrieved successfully")
	return ToolResponse{
		Success: true,
		Result:  result,
	}
}

// toolGetJobPositionDetails recupera i dettagli di una job position specifica
func (s *HRServer) toolGetJobPositionDetails(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{
			Success: false,
			Error:   "session_id is required",
		}
	}

	idJobPosition, ok := params["id_job_position"].(string)
	if !ok || idJobPosition == "" {
		return ToolResponse{
			Success: false,
			Error:   "id_job_position is required",
		}
	}

	// URL con ID nella path
	fullURL := fmt.Sprintf("%s/api/job-positions/%s", s.hrAPIURL, url.PathEscape(idJobPosition))
	log.Printf("🔍 Calling hr-api Job Position Detail API: %s", fullURL)

	resp, err := http.Get(fullURL)
	if err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to call hr-api API: %v", err),
		}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to read response: %v", err),
		}
	}

	if resp.StatusCode == http.StatusNotFound {
		log.Printf("⚠️  Job position not found: %s", idJobPosition)
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Job position '%s' not found", idJobPosition),
		}
	}

	if resp.StatusCode != http.StatusOK {
		log.Printf("⚠️  hr-api returned non-OK status: %d, body: %s", resp.StatusCode, string(body))
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("hr-api API error: status %d", resp.StatusCode),
		}
	}

	var result interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse JSON: %v", err),
		}
	}

	log.Printf("✅ Job position details retrieved: %s", idJobPosition)
	return ToolResponse{
		Success: true,
		Result:  result,
	}
}

// toolListJobApplications lista le candidature per una job position
func (s *HRServer) toolListJobApplications(params map[string]interface{}) ToolResponse {
	sessionID, ok := params["session_id"].(string)
	if !ok || sessionID == "" {
		return ToolResponse{
			Success: false,
			Error:   "session_id is required",
		}
	}

	idJobPosition, ok := params["id_job_position"].(string)
	if !ok || idJobPosition == "" {
		return ToolResponse{
			Success: false,
			Error:   "id_job_position is required",
		}
	}

	// URL con ID nella path + /candidature
	fullURL := fmt.Sprintf("%s/api/job-positions/%s/candidature", s.hrAPIURL, url.PathEscape(idJobPosition))
	log.Printf("🔍 Calling hr-api Job Applications API: %s", fullURL)

	resp, err := http.Get(fullURL)
	if err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to call hr-api API: %v", err),
		}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to read response: %v", err),
		}
	}

	if resp.StatusCode == http.StatusNotFound {
		log.Printf("⚠️  Job position not found: %s", idJobPosition)
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Job position '%s' not found", idJobPosition),
		}
	}

	if resp.StatusCode != http.StatusOK {
		log.Printf("⚠️  hr-api returned non-OK status: %d, body: %s", resp.StatusCode, string(body))
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("hr-api API error: status %d", resp.StatusCode),
		}
	}

	var result interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return ToolResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse JSON: %v", err),
		}
	}

	log.Printf("✅ Job applications retrieved for: %s", idJobPosition)
	return ToolResponse{
		Success: true,
		Result:  result,
	}
}

// ============================================================================
// Write tools (mutating) — persist to the hr-api service.
// ============================================================================

// callHRAPI sends a JSON body to the hr-api service and decodes the response.
// Returns the parsed body, the HTTP status code, and any transport error.
func (s *HRServer) callHRAPI(method, path string, body map[string]interface{}) (map[string]interface{}, int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, s.hrAPIURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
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

// copyOptional copies any present keys from src into dst.
func copyOptional(dst, src map[string]interface{}, keys ...string) {
	for _, k := range keys {
		if v, ok := src[k]; ok {
			dst[k] = v
		}
	}
}

// hrWriteResponse turns an hr-api write result into a ToolResponse.
func hrWriteResponse(action string, result map[string]interface{}, status int, err error) ToolResponse {
	if err != nil {
		return ToolResponse{Success: false, Error: fmt.Sprintf("hr-api call failed: %v", err)}
	}
	if status >= 400 {
		errMsg := "unknown error"
		if result != nil {
			if e, ok := result["error"].(string); ok {
				errMsg = e
			}
		}
		return ToolResponse{Success: false, Error: fmt.Sprintf("hr-api error (HTTP %d): %s", status, errMsg)}
	}
	log.Printf("✍️  %s (HTTP %d)", action, status)
	return ToolResponse{
		Success: true,
		Result: map[string]interface{}{
			"message": action,
			"record":  result,
		},
	}
}

func (s *HRServer) toolCreateJobPosition(params map[string]interface{}) ToolResponse {
	ruolo, ok := params["ruolo"].(string)
	if !ok || ruolo == "" {
		return ToolResponse{Success: false, Error: "ruolo parameter required"}
	}
	body := map[string]interface{}{"ruolo": ruolo}
	copyOptional(body, params, "sede", "urgenza", "contratto", "tender_reference",
		"descrizione", "ral_min", "ral_max", "anni_esperienza_min", "required_skills")
	result, status, err := s.callHRAPI("POST", "/api/job-positions", body)
	return hrWriteResponse(fmt.Sprintf("Posizione '%s' creata", ruolo), result, status, err)
}

func (s *HRServer) toolEnrollEmployeesInCourse(params map[string]interface{}) ToolResponse {
	idCorso, ok := params["id_corso"].(string)
	if !ok || idCorso == "" {
		return ToolResponse{Success: false, Error: "id_corso parameter required"}
	}
	body := map[string]interface{}{}
	copyOptional(body, params, "dipendenti", "data_inizio")
	result, status, err := s.callHRAPI("POST", "/api/corsi/"+url.PathEscape(idCorso)+"/iscrizioni", body)
	return hrWriteResponse("Iscrizione al corso registrata", result, status, err)
}

func (s *HRServer) toolUpdateEmployeeAvailability(params map[string]interface{}) ToolResponse {
	id, ok := params["id_dipendente"].(string)
	if !ok || id == "" {
		return ToolResponse{Success: false, Error: "id_dipendente parameter required"}
	}
	body := map[string]interface{}{}
	if v, ok := params["disponibile"].(bool); ok {
		body["disponibile"] = v
	}
	copyOptional(body, params, "data_disponibilita", "progetto_corrente")
	result, status, err := s.callHRAPI("PUT", "/api/dipendenti/"+url.PathEscape(id)+"/disponibilita", body)
	return hrWriteResponse("Disponibilità aggiornata", result, status, err)
}

func (s *HRServer) toolCreateTender(params map[string]interface{}) ToolResponse {
	name, ok := params["tender_name"].(string)
	if !ok || name == "" {
		return ToolResponse{Success: false, Error: "tender_name parameter required"}
	}
	body := map[string]interface{}{"tender_name": name}
	copyOptional(body, params, "data_prevista", "priorita", "ambito", "required_skills")
	result, status, err := s.callHRAPI("POST", "/api/gare", body)
	return hrWriteResponse(fmt.Sprintf("Gara '%s' creata", name), result, status, err)
}

func (s *HRServer) toolSubmitCandidature(params map[string]interface{}) ToolResponse {
	jobID, ok := params["id_job_position"].(string)
	if !ok || jobID == "" {
		return ToolResponse{Success: false, Error: "id_job_position parameter required"}
	}
	nome, ok := params["nome_completo"].(string)
	if !ok || nome == "" {
		return ToolResponse{Success: false, Error: "nome_completo parameter required"}
	}
	body := map[string]interface{}{"nome_completo": nome}
	copyOptional(body, params, "email", "match_score", "anni_esperienza")
	result, status, err := s.callHRAPI("POST", "/api/job-positions/"+url.PathEscape(jobID)+"/candidature", body)
	return hrWriteResponse("Candidatura registrata", result, status, err)
}

// runHRMCPServer starts the HR MCP server
func runHRMCPServer() {
	hrAPIURL := getenvDefault("HR_API_URL", "http://localhost:8080")
	server := NewHRServer(hrAPIURL)

	// Create a new ServeMux to avoid conflicts with default mux
	mux := http.NewServeMux()

	// Health check endpoint (simple test)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		log.Println("📞 Health check request received")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		response := map[string]string{
			"status":  "healthy",
			"server":  "HR-MCP-Server",
			"version": "1.0.0",
		}
		json.NewEncoder(w).Encode(response)
		log.Println("✅ Health check response sent")
	})

	// MCP endpoints
	mux.HandleFunc("/context", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("📞 Context request received: %s", r.URL.Path)
		server.handleContext(w, r)
	})

	mux.HandleFunc("/list_tools", func(w http.ResponseWriter, r *http.Request) {
		log.Println("📞 List tools request received")
		server.handleListTools(w, r)
	})

	mux.HandleFunc("/execute_tool", func(w http.ResponseWriter, r *http.Request) {
		log.Println("📞 Execute tool request received")
		server.handleToolExecution(w, r)
	})

	port := getenvDefault("MCP_PORT", "8083")
	if !strings.HasPrefix(port, ":") {
		port = ":" + port
	}
	log.Printf("🚀 HR MCP Server starting on %s", port)
	log.Printf("📋 Endpoints: /context, /list_tools, /execute_tool, /health")
	log.Printf("🔗 hr-api URL: %s", hrAPIURL)

	// Start background session cleanup (every 30 minutes)
	server.startSessionCleanup()
	log.Printf("🧹 Session cleanup started (removes idle sessions after 2 hours)")

	log.Fatal(http.ListenAndServe(port, mux))
}
