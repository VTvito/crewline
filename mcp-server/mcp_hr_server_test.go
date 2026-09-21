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

// ---- fake hr-api -------------------------------------------------------------

type recordedReq struct {
	Method string
	Path   string
	Header http.Header
	Body   map[string]interface{}
}

// fakeHRAPI records every request and answers with canned data.
type fakeHRAPI struct {
	mu   sync.Mutex
	reqs []recordedReq
}

func (f *fakeHRAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]interface{}
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.reqs = append(f.reqs, recordedReq{r.Method, r.URL.RequestURI(), r.Header.Clone(), body})
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	tender := func(id string, coperto bool) map[string]interface{} {
		return map[string]interface{}{
			"tender_id": id, "tender_name": "Gara " + id, "required_skills": []string{"Azure"},
			"stato_copertura": map[string]interface{}{"coperto": coperto, "gap_totali": 1},
		}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/gare":
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"tenders": []interface{}{tender("TENDER-2026-001", false), tender("TENDER-2026-002", true), tender("TENDER-2026-003", false)},
			"totale":  3,
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/gare":
		body["tender_id"] = "TENDER-2026-016"
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(body)
	case r.Method == http.MethodGet && r.URL.Path == "/api/job-positions":
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"job_positions": []interface{}{}, "totale": 0})
	case strings.HasPrefix(r.URL.Path, "/api/dipendenti/EMP-404"):
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "employees \"EMP-404\" not found"})
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/dipendenti/"):
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"id_dipendente": "EMP-12345", "disponibilita": body})
	default:
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": "unexpected " + r.Method + " " + r.URL.Path})
	}
}

func (f *fakeHRAPI) requests() []recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedReq(nil), f.reqs...)
}

// newTestStack starts a fake hr-api and the tool server in front of it.
func newTestStack(t *testing.T, cfg Config) (*httptest.Server, *HRServer, *fakeHRAPI) {
	t.Helper()
	fake := &fakeHRAPI{}
	hr := httptest.NewServer(fake)
	t.Cleanup(hr.Close)
	cfg.HRAPIURL = hr.URL
	s := NewHRServer(cfg)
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
	wantMutating := map[string]bool{
		"create_job_position": true, "enroll_employees_in_course": true, "update_employee_availability": true,
		"create_tender": true, "submit_candidature": true,
	}
	idFormats := map[string]*regexp.Regexp{
		"TENDER-YYYY-NNN":  regexp.MustCompile(`^TENDER-2026-\d{3}$`),
		"JP-YYYY-NNN":      regexp.MustCompile(`^JP-2026-\d{3}$`),
		"EMP-NNNNN":        regexp.MustCompile(`^EMP-\d{5}$`),
		"CORSO-<AREA>-NNN": regexp.MustCompile(`^CORSO-[A-Z0-9]+-\d{3}$`),
		"YYYY-MM-DD":       regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`),
		"email":            regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`),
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
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The enums advertised to the model must cover every value in the hr-api seed.
func TestEnumsCoverSeedData(t *testing.T) {
	seedDir := filepath.Join("..", "hr-api", "seed")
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
	jobs := load("job_positions.json")
	check("job urgenza", enumUrgenza, jobs, "urgenza")
	check("job stato", enumStatoJob, jobs, "stato")
	check("tender priorita", enumPriorita, load("tenders.json"), "priorita")
}

// ---- /execute_tool: auth, codes ---------------------------------------------

func TestExecuteToolRequiresToken(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{SharedToken: "s3cret"})
	params := map[string]interface{}{"session_id": "s1"}

	for _, tok := range []string{"", "wrong"} {
		status, resp := execTool(t, srv, tok, "list_all_tenders", params)
		if status != http.StatusUnauthorized || resp.Success || resp.Code != CodeUnauthorized {
			t.Errorf("token %q: got %d %+v, want 401 unauthorized", tok, status, resp)
		}
	}
	if n := len(fake.requests()); n != 0 {
		t.Fatalf("unauthorized calls reached hr-api %d times", n)
	}
	status, resp := execTool(t, srv, "s3cret", "list_all_tenders", params)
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
	status, resp := execTool(t, srv, "", "list_all_tenders", map[string]interface{}{"session_id": "s1"})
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
	_, resp := execTool(t, srv, "", "update_employee_availability", map[string]interface{}{
		"session_id": "s1", "id_dipendente": "EMP-404", "disponibile": true,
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
		{"bad date", "create_tender", map[string]interface{}{"tender_name": "X", "data_prevista": "2026-13-01"}, "data_prevista"},
		{"not a date", "update_employee_availability", map[string]interface{}{"id_dipendente": "EMP-12345", "disponibile": true, "data_disponibilita": "15/01/2027"}, "data_disponibilita"},
		{"bad enum", "create_job_position", map[string]interface{}{"ruolo": "Dev", "urgenza": "urgentissima"}, "urgenza"},
		{"bad priorita", "create_tender", map[string]interface{}{"tender_name": "X", "priorita": "critica"}, "priorita"},
		{"ral_min > ral_max", "create_job_position", map[string]interface{}{"ruolo": "Dev", "ral_min": 60000, "ral_max": 40000}, "ral_min"},
		{"match_score > 100", "submit_candidature", map[string]interface{}{"id_job_position": "JP-2026-003", "nome_completo": "A B", "match_score": 101}, "match_score"},
		{"bad email", "submit_candidature", map[string]interface{}{"id_job_position": "JP-2026-003", "nome_completo": "A B", "email": "not-an-email"}, "email"},
		{"missing required", "create_tender", map[string]interface{}{}, "tender_name"},
		{"bool as string", "update_employee_availability", map[string]interface{}{"id_dipendente": "EMP-12345", "disponibile": "yes"}, "disponibile"},
		{"path traversal id", "update_employee_availability", map[string]interface{}{"id_dipendente": "../gare", "disponibile": true}, "id_dipendente"},
		{"empty dipendenti", "enroll_employees_in_course", map[string]interface{}{"id_corso": "CORSO-K8S-201", "dipendenti": []interface{}{}}, "dipendenti"},
		{"too long", "create_tender", map[string]interface{}{"tender_name": strings.Repeat("x", 2001)}, "tender_name"},
		{"too many items", "create_tender", map[string]interface{}{"tender_name": "X", "required_skills": make([]interface{}, 51)}, "required_skills"},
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
	for _, tool := range []string{"create_job_position", "enroll_employees_in_course", "update_employee_availability", "create_tender", "submit_candidature"} {
		_, resp := execTool(t, srv, "", tool, map[string]interface{}{})
		if resp.Code != CodeValidation || !strings.Contains(resp.Error, "session_id") {
			t.Errorf("%s without session_id: %+v", tool, resp)
		}
	}
	if n := len(fake.requests()); n != 0 {
		t.Fatalf("invalid calls reached hr-api %d times", n)
	}
}

func TestReadToolEnumValidation(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{})
	_, resp := execTool(t, srv, "", "list_job_positions", map[string]interface{}{"session_id": "s1", "urgenza": "subito"})
	if resp.Code != CodeValidation {
		t.Fatalf("bad urgenza: %+v", resp)
	}
	_, resp = execTool(t, srv, "", "list_job_positions", map[string]interface{}{"session_id": "s1", "urgenza": "ALTA"})
	if !resp.Success {
		t.Fatalf("valid urgenza: %+v", resp)
	}
	reqs := fake.requests()
	if len(reqs) != 1 || reqs[0].Path != "/api/job-positions?urgenza=alta" {
		t.Fatalf("hr-api requests: %+v", reqs)
	}
}

// ---- idempotency -------------------------------------------------------------

func TestIdempotencyKeyForwardedAndStripped(t *testing.T) {
	srv, _, fake := newTestStack(t, Config{})
	_, resp := execTool(t, srv, "", "create_tender", map[string]interface{}{
		"session_id":      "s1",
		"idempotency_key": "tok-123",
		"tender_name":     "Cloud Migration",
		"priorita":        "Alta",
		"data_prevista":   "2027-03-01",
		"required_skills": []interface{}{"Azure", "Terraform"},
	})
	if !resp.Success {
		t.Fatalf("create_tender: %+v", resp)
	}
	reqs := fake.requests()
	if len(reqs) != 1 {
		t.Fatalf("want 1 hr-api call, got %d", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodPost || r.Path != "/api/gare" {
		t.Errorf("hr-api call %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("Idempotency-Key"); got != "tok-123" {
		t.Errorf("Idempotency-Key header = %q", got)
	}
	for _, k := range []string{"idempotency_key", "session_id"} {
		if _, ok := r.Body[k]; ok {
			t.Errorf("%s leaked into the hr-api body: %v", k, r.Body)
		}
	}
	if r.Body["priorita"] != "alta" {
		t.Errorf("priorita not normalised: %v", r.Body["priorita"])
	}

	// Without a key no header is sent.
	execTool(t, srv, "", "update_employee_availability", map[string]interface{}{
		"session_id": "s1", "id_dipendente": "EMP-12345", "disponibile": false,
	})
	reqs = fake.requests()
	if last := reqs[len(reqs)-1]; last.Header.Get("Idempotency-Key") != "" || last.Method != http.MethodPut {
		t.Errorf("unexpected request without key: %s %v", last.Method, last.Header)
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

	execTool(t, srv, "", "list_all_tenders", map[string]interface{}{"session_id": "known"})
	status, body = getJSON(t, srv.URL+"/context?session_id=known")
	if status != http.StatusOK || body["id"] != "known" {
		t.Fatalf("known session: %d %v", status, body)
	}
	if _, ok := body["conversation_history"]; ok {
		t.Error("dead conversation_history field still exposed")
	}
}

func TestHealth(t *testing.T) {
	srv, _, _ := newTestStack(t, Config{})
	execTool(t, srv, "", "list_all_tenders", map[string]interface{}{"session_id": "a"})
	status, body := getJSON(t, srv.URL+"/health")
	if status != http.StatusOK || body["status"] != "ok" || body["tools_count"] != float64(15) || body["sessions"] != float64(1) {
		t.Fatalf("got %d %v", status, body)
	}
}

func TestSessionCapEvictsLeastRecentlyActive(t *testing.T) {
	srv, s, _ := newTestStack(t, Config{MaxSessions: 2})
	list := func(id string) {
		if _, resp := execTool(t, srv, "", "list_all_tenders", map[string]interface{}{"session_id": id}); !resp.Success {
			t.Fatalf("list_all_tenders(%s): %+v", id, resp)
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
	execTool(t, srv, "", "list_all_tenders", map[string]interface{}{"session_id": "s1"})
	_, body := getJSON(t, srv.URL+"/context?session_id=s1")
	tenders, ok := body["last_queried_tenders"].([]interface{})
	if !ok || len(tenders) != 2 {
		t.Fatalf("last_queried_tenders = %v, want 2 items (cap)", body["last_queried_tenders"])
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
	cfg := configFromEnv()
	if cfg.MaxSessions != 7 || cfg.SessionTTL != 3*time.Minute || cfg.MaxSessionResults != 50 || cfg.SharedToken != "tok" {
		t.Fatalf("unexpected config %+v", cfg)
	}
}

func TestRedactParams(t *testing.T) {
	out := redactParams(map[string]interface{}{"nome_completo": "Laura Verdi", "email": "l@v.it", "id_job_position": "JP-2026-003"})
	if strings.Contains(out, "Laura") || strings.Contains(out, "l@v.it") || !strings.Contains(out, "JP-2026-003") {
		t.Fatalf("redaction failed: %s", out)
	}
}
