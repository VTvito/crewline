package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- fake staffing-api -------------------------------------------------------

type recordedReq struct {
	Method string
	Path   string
	Header http.Header
	Body   map[string]interface{}
}

// fakeStaffingAPI records every request and answers with canned data.
type fakeStaffingAPI struct {
	mu   sync.Mutex
	reqs []recordedReq
}

func (f *fakeStaffingAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]interface{}
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.reqs = append(f.reqs, recordedReq{r.Method, r.URL.RequestURI(), r.Header.Clone(), body})
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	engagement := func(id string, covered bool) map[string]interface{} {
		return map[string]interface{}{
			"engagement_id": id, "engagement_name": "Engagement " + id, "required_skills": []string{"Azure"},
			"staffing_coverage": map[string]interface{}{"covered": covered, "gap_count": 1},
		}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/engagements":
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"engagements": []interface{}{engagement("ENG-2026-001", false), engagement("ENG-2026-002", true), engagement("ENG-2026-003", false)},
			"total":       3,
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/engagements":
		body["engagement_id"] = "ENG-2026-016"
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == http.MethodGet && r.URL.Path == "/api/staffing-requests":
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"staffing_requests": []interface{}{}, "total": 0})
	case strings.HasPrefix(r.URL.Path, "/api/consultants/CON-404"):
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "consultants \"CON-404\" not found"})
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/consultants/"):
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"consultant_id": "CON-10003", "availability": body})
	default:
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "unexpected " + r.Method + " " + r.URL.Path})
	}
}

func (f *fakeStaffingAPI) requests() []recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedReq(nil), f.reqs...)
}

// newTestStack starts a fake staffing-api and the tool server in front of it.
func newTestStack(t *testing.T, cfg Config) (*httptest.Server, *ToolServer, *fakeStaffingAPI) {
	t.Helper()
	fake := &fakeStaffingAPI{}
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)
	cfg.StaffingAPIURL = api.URL
	s := NewToolServer(cfg)
	srv := httptest.NewServer(s.routes())
	t.Cleanup(srv.Close)
	return srv, s, fake
}

func execTool(t *testing.T, srv *httptest.Server, token, tool string, params map[string]interface{}) (int, ToolResponse) {
	t.Helper()
	raw, _ := json.Marshal(ToolRequest{Tool: tool, Params: params})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/execute_tool", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Agent-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out ToolResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.StatusCode, out
}

func getJSON(t *testing.T, url string) (int, map[string]interface{}) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// ---- /list_tools -------------------------------------------------------------

func TestListToolsShape(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{})
	resp, err := http.Get(srv.URL + "/list_tools")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Tools) != 15 {
		t.Fatalf("got %d tools, want 15", len(body.Tools))
	}
	wantTools := []string{
		"define_project_requirements", "search_consultants", "analyze_skill_gap", "get_course_recommendations",
		"list_all_engagements", "list_understaffed_engagements", "get_consultant_by_name", "list_staffing_requests",
		"get_staffing_request_details", "list_staffing_proposals", "create_staffing_request",
		"enroll_consultants_in_course", "update_consultant_availability", "create_engagement", "submit_staffing_proposal",
	}
	wantMutating := map[string]bool{
		"create_staffing_request": true, "enroll_consultants_in_course": true, "update_consultant_availability": true,
		"create_engagement": true, "submit_staffing_proposal": true,
	}
	idFormats := map[string]*regexp.Regexp{
		"ENG-YYYY-NNN":       regexp.MustCompile(`^ENG-2026-\d{3}$`),
		"SR-YYYY-NNN":        regexp.MustCompile(`^SR-2026-\d{3}$`),
		"CON-NNNNN":          regexp.MustCompile(`^CON-\d{5}$`),
		"COURSE-<TOPIC>-NNN": regexp.MustCompile(`^COURSE-[A-Z0-9]+-\d{3}$`),
		"YYYY-MM-DD":         regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`),
		"email":              regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`),
	}
	seen := map[string]bool{}
	for _, tool := range body.Tools {
		if seen[tool.Name] {
			t.Errorf("duplicate tool %s", tool.Name)
		}
		seen[tool.Name] = true
		if tool.Mutating != wantMutating[tool.Name] {
			t.Errorf("%s: mutating=%v", tool.Name, tool.Mutating)
		}
		if len(tool.Description) < 40 {
			t.Errorf("%s: description too short", tool.Name)
		}
		hasSession := false
		for _, p := range tool.Parameters {
			if p.Name == "session_id" {
				hasSession = true
			}
			if p.Description == "" || p.Type == "" {
				t.Errorf("%s.%s: missing description or type", tool.Name, p.Name)
			}
			if p.Name != "session_id" && p.Name != "roles" && p.Example == nil {
				t.Errorf("%s.%s: missing example", tool.Name, p.Name)
			}
			for _, e := range p.Enum {
				if p.Example != nil && p.Type == "string" {
					if ex, ok := p.Example.(string); ok && !contains(p.Enum, ex) {
						t.Errorf("%s.%s: example %q not in enum %v", tool.Name, p.Name, ex, p.Enum)
					}
				}
				if e != strings.ToLower(e) {
					t.Errorf("%s.%s: enum value %q is not lower case", tool.Name, p.Name, e)
				}
			}
			if p.Format != "" {
				re, ok := idFormats[p.Format]
				if !ok {
					t.Errorf("%s.%s: unexpected format %q", tool.Name, p.Name, p.Format)
					continue
				}
				if ex, ok := p.Example.(string); ok && !re.MatchString(ex) {
					t.Errorf("%s.%s: example %q does not match format %s", tool.Name, p.Name, ex, p.Format)
				}
			}
		}
		if !hasSession {
			t.Errorf("%s: no session_id parameter", tool.Name)
		}
	}
	for _, name := range wantTools {
		if !seen[name] {
			t.Errorf("tool %s is not exposed", name)
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The enums advertised to the model must cover every value in the staffing-api seed.
func TestEnumsCoverSeedData(t *testing.T) {
	seedDir := filepath.Join("..", "staffing-api", "seed")
	load := func(name string) []map[string]interface{} {
		raw, err := os.ReadFile(filepath.Join(seedDir, name))
		if err != nil {
			t.Skipf("seed not available: %v", err)
		}
		var out []map[string]interface{}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	check := func(what string, enum []string, recs []map[string]interface{}, field string) {
		for _, r := range recs {
			if v, ok := r[field].(string); ok && !contains(enum, v) {
				t.Errorf("%s: seed value %q missing from enum %v", what, v, enum)
			}
		}
	}
	requests := load("staffing_requests.json")
	check("staffing request urgency", enumUrgency, requests, "urgency")
	check("staffing request status", enumRequestStatus, requests, "status")
	check("engagement priority", enumPriority, load("engagements.json"), "priority")
}

// ---- /execute_tool: auth, codes ---------------------------------------------

func TestExecuteToolRequiresToken(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{SharedToken: "s3cret"})
	params := map[string]interface{}{"session_id": "s1"}

	for _, tok := range []string{"", "wrong"} {
		status, resp := execTool(t, srv, tok, "list_all_engagements", params)
		if status != http.StatusUnauthorized || resp.Success || resp.Code != CodeUnauthorized {
			t.Errorf("token %q: got %d %+v, want 401 unauthorized", tok, status, resp)
		}
	}
	if n := len(fake.requests()); n != 0 {
		t.Fatalf("unauthorized calls reached staffing-api %d times", n)
	}
	status, resp := execTool(t, srv, "s3cret", "list_all_engagements", params)
	if status != http.StatusOK || !resp.Success {
		t.Fatalf("valid token: %d %+v", status, resp)
	}

	// /list_tools and /health stay open.
	if st, _ := getJSON(t, srv.URL+"/health"); st != http.StatusOK {
		t.Errorf("/health: %d", st)
	}
}

func TestExecuteToolNoTokenConfigured(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{})
	status, resp := execTool(t, srv, "", "list_all_engagements", map[string]interface{}{"session_id": "s1"})
	if status != http.StatusOK || !resp.Success {
		t.Fatalf("dev mode without MCP_SHARED_TOKEN: %d %+v", status, resp)
	}
}

func TestUnknownTool(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{})
	status, resp := execTool(t, srv, "", "drop_database", map[string]interface{}{"session_id": "s1"})
	if status != http.StatusOK || resp.Success || resp.Code != CodeUnknownTool {
		t.Fatalf("got %d %+v, want 200 unknown_tool", status, resp)
	}
}

func TestUpstreamNotFound(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{})
	_, resp := execTool(t, srv, "", "update_consultant_availability", map[string]interface{}{
		"session_id": "s1", "consultant_id": "CON-404", "available": true,
	})
	if resp.Success || resp.Code != CodeNotFound {
		t.Fatalf("got %+v, want not_found", resp)
	}
}

// ---- validation --------------------------------------------------------------

func TestWriteToolValidation(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{})
	cases := []struct {
		name   string
		tool   string
		params map[string]interface{}
		field  string
	}{
		{"bad date", "create_engagement", map[string]interface{}{"engagement_name": "X", "expected_start": "2026-13-01"}, "expected_start"},
		{"not a date", "update_consultant_availability", map[string]interface{}{"consultant_id": "CON-10003", "available": true, "available_from": "15/01/2027"}, "available_from"},
		{"bad enum", "create_staffing_request", map[string]interface{}{"role": "Dev", "urgency": "immediate"}, "urgency"},
		{"bad priority", "create_engagement", map[string]interface{}{"engagement_name": "X", "priority": "critical"}, "priority"},
		{"daily_rate_min > daily_rate_max", "create_staffing_request", map[string]interface{}{"role": "Dev", "daily_rate_min": 900, "daily_rate_max": 600}, "daily_rate_min"},
		{"match_score > 100", "submit_staffing_proposal", map[string]interface{}{"staffing_request_id": "SR-2026-003", "full_name": "A B", "match_score": 101}, "match_score"},
		{"bad email", "submit_staffing_proposal", map[string]interface{}{"staffing_request_id": "SR-2026-003", "full_name": "A B", "email": "not-an-email"}, "email"},
		{"missing required", "create_engagement", map[string]interface{}{}, "engagement_name"},
		{"bool as string", "update_consultant_availability", map[string]interface{}{"consultant_id": "CON-10003", "available": "yes"}, "available"},
		{"path traversal id", "update_consultant_availability", map[string]interface{}{"consultant_id": "../engagements", "available": true}, "consultant_id"},
		{"empty consultants", "enroll_consultants_in_course", map[string]interface{}{"course_id": "COURSE-K8S-201", "consultants": []interface{}{}}, "consultants"},
		{"too long", "create_engagement", map[string]interface{}{"engagement_name": strings.Repeat("x", 2001)}, "engagement_name"},
		{"too many items", "create_engagement", map[string]interface{}{"engagement_name": "X", "required_skills": make([]interface{}, 51)}, "required_skills"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.params["session_id"] = "s1"
			status, resp := execTool(t, srv, "", tc.tool, tc.params)
			if status != http.StatusOK || resp.Success || resp.Code != CodeValidation {
				t.Fatalf("got %d %+v, want validation_error", status, resp)
			}
			if !strings.Contains(resp.Error, tc.field) {
				t.Errorf("error %q does not name the field %q", resp.Error, tc.field)
			}
		})
	}
	// Every write tool also requires session_id.
	for _, tool := range []string{"create_staffing_request", "enroll_consultants_in_course", "update_consultant_availability", "create_engagement", "submit_staffing_proposal"} {
		_, resp := execTool(t, srv, "", tool, map[string]interface{}{})
		if resp.Code != CodeValidation || !strings.Contains(resp.Error, "session_id") {
			t.Errorf("%s without session_id: %+v", tool, resp)
		}
	}
	if n := len(fake.requests()); n != 0 {
		t.Fatalf("invalid calls reached staffing-api %d times", n)
	}
}

func TestReadToolEnumValidation(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{})
	_, resp := execTool(t, srv, "", "list_staffing_requests", map[string]interface{}{"session_id": "s1", "urgency": "asap"})
	if resp.Code != CodeValidation {
		t.Fatalf("bad urgency: %+v", resp)
	}
	_, resp = execTool(t, srv, "", "list_staffing_requests", map[string]interface{}{"session_id": "s1", "urgency": "HIGH"})
	if !resp.Success {
		t.Fatalf("valid urgency: %+v", resp)
	}
	reqs := fake.requests()
	if len(reqs) != 1 || reqs[0].Path != "/api/staffing-requests?urgency=high" {
		t.Fatalf("staffing-api requests: %+v", reqs)
	}
}

// ---- idempotency -------------------------------------------------------------

func TestIdempotencyKeyForwardedAndStripped(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{})
	_, resp := execTool(t, srv, "", "create_engagement", map[string]interface{}{
		"session_id":      "s1",
		"idempotency_key": "tok-123",
		"engagement_name": "Cloud Migration",
		"priority":        "High",
		"expected_start":  "2027-03-01",
		"required_skills": []interface{}{"Azure", "Terraform"},
	})
	if !resp.Success {
		t.Fatalf("create_engagement: %+v", resp)
	}
	reqs := fake.requests()
	if len(reqs) != 1 {
		t.Fatalf("want 1 staffing-api call, got %d", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodPost || r.Path != "/api/engagements" {
		t.Errorf("staffing-api call %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("Idempotency-Key"); got != "tok-123" {
		t.Errorf("Idempotency-Key header = %q", got)
	}
	for _, k := range []string{"idempotency_key", "session_id"} {
		if _, ok := r.Body[k]; ok {
			t.Errorf("%s leaked into the staffing-api body: %v", k, r.Body)
		}
	}
	if r.Body["priority"] != "high" {
		t.Errorf("priority not normalised: %v", r.Body["priority"])
	}

	// Without a key no header is sent.
	execTool(t, srv, "", "update_consultant_availability", map[string]interface{}{
		"session_id": "s1", "consultant_id": "CON-10003", "available": false,
	})
	reqs = fake.requests()
	last := reqs[len(reqs)-1]
	if last.Header.Get("Idempotency-Key") != "" || last.Method != http.MethodPut {
		t.Errorf("unexpected request without key: %s %v", last.Method, last.Header)
	}
	if last.Path != "/api/consultants/CON-10003/availability" || last.Body["available"] != false {
		t.Errorf("unexpected availability call: %s %v", last.Path, last.Body)
	}
}

// ---- sessions ----------------------------------------------------------------

func TestContextUnknownSessionIs404(t *testing.T) {
	srv, s, _ := newTestStack(t, Config{})
	status, body := getJSON(t, srv.URL+"/context?session_id=nope")
	if status != http.StatusNotFound || body["error"] != "unknown session" {
		t.Fatalf("got %d %v", status, body)
	}
	if n := s.sessionCount(); n != 0 {
		t.Fatalf("GET /context created a session (count %d)", n)
	}

	execTool(t, srv, "", "list_all_engagements", map[string]interface{}{"session_id": "known"})
	status, body = getJSON(t, srv.URL+"/context?session_id=known")
	if status != http.StatusOK || body["id"] != "known" {
		t.Fatalf("known session: %d %v", status, body)
	}
	for _, k := range []string{"projects", "last_queried_engagements", "last_search_results"} {
		if _, ok := body[k]; !ok {
			t.Errorf("context key %q missing: %v", k, body)
		}
	}
	if _, ok := body["conversation_history"]; ok {
		t.Error("dead conversation_history field still exposed")
	}
}

func TestHealth(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{})
	execTool(t, srv, "", "list_all_engagements", map[string]interface{}{"session_id": "a"})
	status, body := getJSON(t, srv.URL+"/health")
	if status != http.StatusOK || body["status"] != "ok" || body["tools_count"] != float64(15) || body["sessions"] != float64(1) {
		t.Fatalf("got %d %v", status, body)
	}
}

func TestSessionCapEvictsLeastRecentlyActive(t *testing.T) {
	srv, s, _ := newTestStack(t, Config{MaxSessions: 2})
	list := func(id string) {
		if _, resp := execTool(t, srv, "", "list_all_engagements", map[string]interface{}{"session_id": id}); !resp.Success {
			t.Fatalf("list_all_engagements(%s): %+v", id, resp)
		}
	}
	list("s1")
	list("s2")
	// Make the ordering explicit (the clock may not advance between calls).
	s.mu.Lock()
	s.sessions["s1"].LastActivity = time.Now().Add(-2 * time.Minute)
	s.sessions["s2"].LastActivity = time.Now().Add(-1 * time.Minute)
	s.mu.Unlock()
	list("s1") // s1 becomes the most recent
	list("s3") // cap reached: s2 must go

	if n := s.sessionCount(); n != 2 {
		t.Fatalf("session count %d, want 2", n)
	}
	if st, _ := getJSON(t, srv.URL+"/context?session_id=s2"); st != http.StatusNotFound {
		t.Errorf("s2 should have been evicted (status %d)", st)
	}
	for _, id := range []string{"s1", "s3"} {
		if st, _ := getJSON(t, srv.URL+"/context?session_id="+id); st != http.StatusOK {
			t.Errorf("%s should still exist (status %d)", id, st)
		}
	}
}

func TestSessionResultsCapAndTTL(t *testing.T) {
	srv, s, _ := newTestStack(t, Config{MaxSessionResults: 2, SessionTTL: time.Minute})
	execTool(t, srv, "", "list_all_engagements", map[string]interface{}{"session_id": "s1"})
	_, body := getJSON(t, srv.URL+"/context?session_id=s1")
	engagements, ok := body["last_queried_engagements"].([]interface{})
	if !ok || len(engagements) != 2 {
		t.Fatalf("last_queried_engagements = %v, want 2 items (cap)", body["last_queried_engagements"])
	}
	if n := s.cleanupIdleSessions(time.Now()); n != 0 {
		t.Fatalf("fresh session cleaned up")
	}
	if n := s.cleanupIdleSessions(time.Now().Add(2 * time.Minute)); n != 1 || s.sessionCount() != 0 {
		t.Fatalf("idle session not dropped (deleted %d)", n)
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("MAX_SESSIONS", "7")
	t.Setenv("SESSION_TTL_MIN", "3")
	t.Setenv("MAX_SESSION_RESULTS", "not-a-number")
	t.Setenv("MCP_SHARED_TOKEN", "tok")
	t.Setenv("STAFFING_API_URL", "http://staffing-api:8080")
	t.Setenv("STAFFING_API_TOKEN", "api-tok")
	cfg := configFromEnv()
	if cfg.MaxSessions != 7 || cfg.SessionTTL != 3*time.Minute || cfg.MaxSessionResults != 50 || cfg.SharedToken != "tok" {
		t.Fatalf("unexpected config %+v", cfg)
	}
	if cfg.StaffingAPIURL != "http://staffing-api:8080" || cfg.StaffingAPIToken != "api-tok" {
		t.Fatalf("staffing-api settings not read from env: %+v", cfg)
	}
}

func TestRedactParams(t *testing.T) {
	out := redactParams(map[string]interface{}{
		"full_name": "Jane Doe", "first_name": "Amara", "last_name": "Okafor",
		"email": "jane.doe@example.com", "staffing_request_id": "SR-2026-003",
	})
	for _, leaked := range []string{"Jane", "Amara", "Okafor", "jane.doe@example.com"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("redaction failed (%q leaked): %s", leaked, out)
		}
	}
	if !strings.Contains(out, "SR-2026-003") {
		t.Fatalf("redaction removed a non-personal id: %s", out)
	}
}
