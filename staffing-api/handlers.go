package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// API wires the HTTP handlers to the store.
type API struct {
	store *Store
	// idemMu serialises requests that carry an Idempotency-Key so two
	// concurrent retries with the same key cannot both perform the write.
	idemMu sync.Mutex
	// createMu serialises "compute next id + insert" so two concurrent
	// creates cannot get the same sequential id.
	createMu sync.Mutex
}

func NewAPI(s *Store) *API { return &API{store: s} }

// Routes returns the full handler: the REST mux wrapped by the write guard and
// the idempotency middleware.
func (a *API) Routes() http.Handler {
	return a.writeGuard(a.idempotencyMiddleware(a.mux()))
}

// ---- write guard ------------------------------------------------------------

// staffingAPIToken is the shared secret callers must present as X-Agent-Token.
// It is read once at startup; when empty the guard only enforces the
// Content-Type rule, so a plain local run keeps working (the tool server
// behaves the same).
var staffingAPIToken = os.Getenv("STAFFING_API_TOKEN")

// writeGuard protects mutating requests. Reads stay open (the demo exposes them
// for smoke checks), but POST/PUT/PATCH/DELETE must:
//
//  1. carry a JSON Content-Type — this alone blocks cross-site form posts, which
//     can only send text/plain, multipart or urlencoded bodies and are not
//     preflighted;
//  2. present the shared secret in X-Agent-Token when STAFFING_API_TOKEN is set,
//     so a write cannot skip the tool server (and therefore the
//     human-in-the-loop confirmation gate) by calling this service directly.
func (a *API) writeGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}

		ct := r.Header.Get("Content-Type")
		if i := strings.IndexByte(ct, ';'); i >= 0 {
			ct = ct[:i]
		}
		if !strings.EqualFold(strings.TrimSpace(ct), "application/json") {
			writeErr(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}

		if staffingAPIToken != "" {
			got := r.Header.Get("X-Agent-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(staffingAPIToken)) != 1 {
				log.Printf("🔒 rejected %s %s: missing or invalid X-Agent-Token", r.Method, r.URL.Path)
				writeErr(w, http.StatusUnauthorized, "missing or invalid X-Agent-Token")
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// ---- idempotency ------------------------------------------------------------

// responseRecorder captures status + body so they can be stored for replay
// while still streaming them to the real client.
type responseRecorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *responseRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

// idempotencyMiddleware honours the Idempotency-Key header on POST/PUT: the
// first request with a given key is executed and its status+body stored; any
// later request with the same key replays that response without touching the
// data. Requests without the header behave exactly as before. Responses with
// status >= 500 are not stored, so a transient failure can be retried.
func (a *API) idempotencyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" || (r.Method != http.MethodPost && r.Method != http.MethodPut) {
			next.ServeHTTP(w, r)
			return
		}
		if len(key) > 200 {
			writeErr(w, http.StatusBadRequest, "Idempotency-Key too long (max 200 chars)")
			return
		}

		a.idemMu.Lock()
		defer a.idemMu.Unlock()

		if status, body, found, err := a.store.getIdempotent(key); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		} else if found {
			log.Printf("🔁 Idempotency-Key %s: replaying stored response (HTTP %d)", key, status)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Idempotent-Replayed", "true")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}

		rec := &responseRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		if rec.status < 500 {
			if err := a.store.putIdempotent(key, rec.status, rec.body.String()); err != nil {
				log.Printf("⚠️  could not store idempotency record %s: %v", key, err)
			}
		}
	})
}

func (a *API) mux() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", a.health)

	// Consultants
	mux.HandleFunc("GET /api/consultants", a.listConsultants)
	mux.HandleFunc("GET /api/consultants/{id}", a.getConsultant)
	mux.HandleFunc("POST /api/consultants", a.createConsultant)
	mux.HandleFunc("PUT /api/consultants/{id}/skills", a.updateConsultantSkills)
	mux.HandleFunc("PUT /api/consultants/{id}/availability", a.updateConsultantAvailability)

	// Engagements
	mux.HandleFunc("GET /api/engagements", a.listEngagements)
	mux.HandleFunc("GET /api/engagements/{id}", a.getEngagement)
	mux.HandleFunc("POST /api/engagements", a.createEngagement)
	mux.HandleFunc("PUT /api/engagements/{id}", a.updateEngagement)

	// Courses — literal /recommendations wins over /{id} in ServeMux
	mux.HandleFunc("GET /api/courses", a.listCourses)
	mux.HandleFunc("GET /api/courses/recommendations", a.courseRecommendations)
	mux.HandleFunc("GET /api/courses/{id}", a.getCourse)
	mux.HandleFunc("POST /api/courses/{id}/enrollments", a.enrollInCourse)

	// Staffing requests
	mux.HandleFunc("GET /api/staffing-requests", a.listStaffingRequests)
	mux.HandleFunc("GET /api/staffing-requests/{id}", a.getStaffingRequest)
	mux.HandleFunc("POST /api/staffing-requests", a.createStaffingRequest)
	mux.HandleFunc("GET /api/staffing-requests/{id}/proposals", a.listProposals)
	mux.HandleFunc("POST /api/staffing-requests/{id}/proposals", a.createProposal)

	return mux
}

// ---- helpers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, body interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]interface{}{"error": msg})
}

func readJSON(r *http.Request, dst *map[string]interface{}) error {
	return json.NewDecoder(r.Body).Decode(dst)
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func getStr(m map[string]interface{}, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func getNum(m map[string]interface{}, key string) float64 {
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

// idScheme describes how new ids of a table are generated: PREFIX-YYYY-NNN
// (yearly sequence, e.g. ENG-2026-016, SR-2026-016) or PREFIX-NNNNN
// (e.g. CON-10045), matching the formats used by the seed data.
type idScheme struct {
	prefix   string
	withYear bool
	width    int
}

var idSchemes = map[string]idScheme{
	"consultants":       {"CON", false, 5},
	"engagements":       {"ENG", true, 3},
	"staffing_requests": {"SR", true, 3},
	"proposals":         {"PROP", true, 3},
	"enrollments":       {"ENR", true, 3},
}

// nextID returns the next free sequential id for table: the highest numeric
// suffix already stored under the same base, plus one. Caller holds createMu.
func (a *API) nextID(table string, now time.Time) (string, error) {
	sc, ok := idSchemes[table]
	if !ok {
		return "", fmt.Errorf("no id scheme for table %s", table)
	}
	base := sc.prefix + "-"
	if sc.withYear {
		base += strconv.Itoa(now.Year()) + "-"
	}
	ids, err := a.store.ids(table)
	if err != nil {
		return "", err
	}
	max := 0
	for _, id := range ids {
		if !strings.HasPrefix(id, base) {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(id, base)); err == nil && n > max {
			max = n
		}
	}
	return fmt.Sprintf("%s%0*d", base, sc.width, max+1), nil
}

// create inserts a NEW entity: it assigns the next sequential id when the
// body carries none, and refuses (409) a client-supplied id that already
// exists, so a POST can never silently overwrite a record.
// It reports whether the entity was stored.
func (a *API) create(w http.ResponseWriter, table string, body map[string]interface{}) bool {
	a.createMu.Lock()
	defer a.createMu.Unlock()

	idField := entityIDField[table]
	if id := getStr(body, idField); id != "" {
		if _, found, err := a.store.get(table, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return false
		} else if found {
			writeErr(w, http.StatusConflict, fmt.Sprintf("%s %q already exists", table, id))
			return false
		}
	} else {
		id, err := a.nextID(table, time.Now())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return false
		}
		body[idField] = id
	}
	return a.putAndReturn(w, table, body, http.StatusCreated)
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "healthy",
		"service": "staffing-api",
		"version": "1.0.0",
	})
}

// ---- consultants ------------------------------------------------------------

// consultantHasAnySkill reports whether the consultant has any of the requested
// skills, optionally constrained to a given proficiency level.
func consultantHasAnySkill(c map[string]interface{}, skills []string, level string) bool {
	held, _ := c["skills"].([]interface{})
	for _, s := range held {
		sm, ok := s.(map[string]interface{})
		if !ok {
			continue
		}
		name := getStr(sm, "name")
		if level != "" && !strings.EqualFold(getStr(sm, "level"), level) {
			continue
		}
		for _, want := range skills {
			if strings.EqualFold(name, want) {
				return true
			}
		}
	}
	return false
}

func consultantHasAnyCert(c map[string]interface{}, certs []string) bool {
	held, _ := c["certifications"].([]interface{})
	for _, ct := range held {
		cm, ok := ct.(map[string]interface{})
		if !ok {
			continue
		}
		name := getStr(cm, "name")
		for _, want := range certs {
			if strings.EqualFold(name, want) || strings.Contains(strings.ToLower(name), strings.ToLower(want)) {
				return true
			}
		}
	}
	return false
}

func consultantAvailable(c map[string]interface{}) bool {
	if a, ok := c["availability"].(map[string]interface{}); ok {
		b, _ := a["available"].(bool)
		return b
	}
	return false
}

func (a *API) listConsultants(w http.ResponseWriter, r *http.Request) {
	consultants, err := a.store.list("consultants")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	skills := splitCSV(q.Get("skills"))
	certs := splitCSV(q.Get("certifications"))
	role := q.Get("role")
	level := q.Get("skill_level")
	minYears := -1
	if v := q.Get("min_years_experience"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			minYears = n
		}
	}
	var available *bool
	if v := q.Get("available"); v != "" {
		b := strings.EqualFold(v, "true")
		available = &b
	}

	out := make([]map[string]interface{}, 0, len(consultants))
	for _, c := range consultants {
		if len(skills) > 0 && !consultantHasAnySkill(c, skills, level) {
			continue
		}
		if len(certs) > 0 && !consultantHasAnyCert(c, certs) {
			continue
		}
		if role != "" && !strings.EqualFold(getStr(c, "role"), role) {
			continue
		}
		if minYears >= 0 && int(getNum(c, "total_years_experience")) < minYears {
			continue
		}
		if available != nil && consultantAvailable(c) != *available {
			continue
		}
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"consultants": out, "total": len(out)})
}

func (a *API) getConsultant(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "consultants", r.PathValue("id"))
}

func (a *API) createConsultant(w http.ResponseWriter, r *http.Request) {
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, ok := body["availability"]; !ok {
		body["availability"] = map[string]interface{}{"available": true}
	}
	a.create(w, "consultants", body)
}

func (a *API) updateConsultantSkills(w http.ResponseWriter, r *http.Request) {
	c, ok := a.mustGet(w, "consultants", r.PathValue("id"))
	if !ok {
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if v, ok := body["skills"]; ok {
		c["skills"] = v
	}
	if v, ok := body["certifications"]; ok {
		c["certifications"] = v
	}
	a.putAndReturn(w, "consultants", c, http.StatusOK)
}

func (a *API) updateConsultantAvailability(w http.ResponseWriter, r *http.Request) {
	c, ok := a.mustGet(w, "consultants", r.PathValue("id"))
	if !ok {
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	avail, _ := c["availability"].(map[string]interface{})
	if avail == nil {
		avail = map[string]interface{}{}
	}
	for _, k := range []string{"available", "available_from", "current_engagement"} {
		if v, ok := body[k]; ok {
			avail[k] = v
		}
	}
	c["availability"] = avail
	a.putAndReturn(w, "consultants", c, http.StatusOK)
}

// ---- engagements ------------------------------------------------------------

func (a *API) listEngagements(w http.ResponseWriter, r *http.Request) {
	engagements, err := a.store.list("engagements")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	priority := q.Get("priority")
	startFrom := q.Get("start_from")
	startTo := q.Get("start_to")
	var covered *bool
	if v := q.Get("covered"); v != "" {
		b := strings.EqualFold(v, "true")
		covered = &b
	}

	out := make([]map[string]interface{}, 0, len(engagements))
	for _, e := range engagements {
		if status != "" && !strings.EqualFold(getStr(e, "status"), status) {
			continue
		}
		if priority != "" && !strings.EqualFold(getStr(e, "priority"), priority) {
			continue
		}
		if es := getStr(e, "expected_start"); es != "" {
			if startFrom != "" && es < startFrom {
				continue
			}
			if startTo != "" && es > startTo {
				continue
			}
		}
		if covered != nil {
			sc, _ := e["staffing_coverage"].(map[string]interface{})
			b, _ := sc["covered"].(bool)
			if b != *covered {
				continue
			}
		}
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"engagements": out, "total": len(out)})
}

func (a *API) getEngagement(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "engagements", r.PathValue("id"))
}

func (a *API) createEngagement(w http.ResponseWriter, r *http.Request) {
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, ok := body["status"]; !ok {
		body["status"] = "planned"
	}
	// A new engagement starts with nobody assigned: without staffing_coverage
	// it would be invisible to the coverage-based listings and gap analysis.
	if _, ok := body["staffing_coverage"]; !ok {
		gap := 0
		if skills, ok := body["required_skills"].([]interface{}); ok {
			gap = len(skills)
		}
		body["staffing_coverage"] = map[string]interface{}{"covered": gap == 0, "gap_count": gap}
	}
	a.create(w, "engagements", body)
}

func (a *API) updateEngagement(w http.ResponseWriter, r *http.Request) {
	e, ok := a.mustGet(w, "engagements", r.PathValue("id"))
	if !ok {
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	for k, v := range body {
		if k == "engagement_id" {
			continue
		}
		e[k] = v
	}
	a.putAndReturn(w, "engagements", e, http.StatusOK)
}

// ---- courses ----------------------------------------------------------------

func (a *API) listCourses(w http.ResponseWriter, r *http.Request) {
	courses, err := a.store.list("courses")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	skill := q.Get("missing_skill")
	level := q.Get("required_starting_level")
	maxWeeks := -1
	if v := q.Get("max_duration_weeks"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			maxWeeks = n
		}
	}
	var withCert *bool
	if v := q.Get("final_certification"); v != "" {
		b := strings.EqualFold(v, "true")
		withCert = &b
	}

	out := make([]map[string]interface{}, 0, len(courses))
	for _, c := range courses {
		if skill != "" && !courseMatchesSkill(c, skill) {
			continue
		}
		if level != "" && !strings.EqualFold(getStr(c, "required_starting_level"), level) {
			continue
		}
		if maxWeeks >= 0 && int(getNum(c, "duration_weeks")) > maxWeeks {
			continue
		}
		if withCert != nil {
			fc, _ := c["final_certification"].(map[string]interface{})
			avail, _ := fc["available"].(bool)
			if avail != *withCert {
				continue
			}
		}
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"courses": out, "total": len(out)})
}

func courseMatchesSkill(c map[string]interface{}, skill string) bool {
	skill = strings.ToLower(skill)
	for _, f := range []string{"missing_skill", "target_skill", "name"} {
		if strings.Contains(strings.ToLower(getStr(c, f)), skill) {
			return true
		}
	}
	return false
}

func (a *API) getCourse(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "courses", r.PathValue("id"))
}

func (a *API) courseRecommendations(w http.ResponseWriter, r *http.Request) {
	skill := r.URL.Query().Get("missing_skill")
	if skill == "" {
		skill = r.URL.Query().Get("target_skill")
	}
	courses, err := a.store.list("courses")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	recs := make([]map[string]interface{}, 0)
	for _, c := range courses {
		if skill == "" || courseMatchesSkill(c, skill) {
			recs = append(recs, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"requested_skill": skill,
		"recommendations": recs,
		"total":           len(recs),
	})
}

func (a *API) enrollInCourse(w http.ResponseWriter, r *http.Request) {
	courseID := r.PathValue("id")
	course, found, err := a.store.get("courses", courseID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("course %q not found", courseID))
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	enrollment := map[string]interface{}{
		"course_id":   courseID,
		"course_name": getStr(course, "name"),
		"consultants": body["consultants"],
		"start_date":  body["start_date"],
		"status":      "confirmed",
		"created_at":  time.Now().Format(time.RFC3339),
	}
	a.create(w, "enrollments", enrollment)
}

// ---- staffing requests ------------------------------------------------------

func (a *API) listStaffingRequests(w http.ResponseWriter, r *http.Request) {
	requests, err := a.store.list("staffing_requests")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	urgency := q.Get("urgency")
	out := make([]map[string]interface{}, 0, len(requests))
	for _, sr := range requests {
		if status != "" && !strings.EqualFold(getStr(sr, "status"), status) {
			continue
		}
		if urgency != "" && !strings.EqualFold(getStr(sr, "urgency"), urgency) {
			continue
		}
		out = append(out, sr)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"staffing_requests": out, "total": len(out)})
}

func (a *API) getStaffingRequest(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "staffing_requests", r.PathValue("id"))
}

func (a *API) createStaffingRequest(w http.ResponseWriter, r *http.Request) {
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, ok := body["status"]; !ok {
		body["status"] = "open"
	}
	if _, ok := body["proposals_received"]; !ok {
		body["proposals_received"] = 0
	}
	if _, ok := body["opened_on"]; !ok {
		body["opened_on"] = time.Now().Format("2006-01-02")
	}
	a.create(w, "staffing_requests", body)
}

func (a *API) listProposals(w http.ResponseWriter, r *http.Request) {
	requestID := r.PathValue("id")
	proposals, err := a.store.list("proposals")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]map[string]interface{}, 0)
	for _, p := range proposals {
		if getStr(p, "staffing_request_id") == requestID {
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"proposals": out, "total": len(out)})
}

func (a *API) createProposal(w http.ResponseWriter, r *http.Request) {
	requestID := r.PathValue("id")
	request, found, err := a.store.get("staffing_requests", requestID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	} else if !found {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("staffing request %q not found", requestID))
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	body["staffing_request_id"] = requestID
	if _, ok := body["status"]; !ok {
		// Same initial state as the seeded proposals.
		body["status"] = "submitted"
	}
	if _, ok := body["proposed_at"]; !ok {
		body["proposed_at"] = time.Now().Format("2006-01-02")
	}
	if a.create(w, "proposals", body) {
		// Keep the request's counter in step with the stored proposal
		// (best effort: the proposal itself is already persisted).
		request["proposals_received"] = getNum(request, "proposals_received") + 1
		if _, err := a.store.put("staffing_requests", request); err != nil {
			log.Printf("⚠️  could not update proposals_received for %s: %v", requestID, err)
		}
	}
}

// ---- shared CRUD plumbing ---------------------------------------------------

func (a *API) getOne(w http.ResponseWriter, table, id string) {
	obj, found, err := a.store.get(table, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("%s %q not found", table, id))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

func (a *API) mustGet(w http.ResponseWriter, table, id string) (map[string]interface{}, bool) {
	obj, found, err := a.store.get(table, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if !found {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("%s %q not found", table, id))
		return nil, false
	}
	return obj, true
}

func (a *API) putAndReturn(w http.ResponseWriter, table string, obj map[string]interface{}, status int) bool {
	if _, err := a.store.put(table, obj); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return false
	}
	log.Printf("✅ %s upserted: %v", table, obj[entityIDField[table]])
	writeJSON(w, status, obj)
	return true
}
