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

// hrAPIToken is the shared secret callers must present as X-Agent-Token. It is
// read once at startup; when empty the guard only enforces the Content-Type
// rule, so a plain local run keeps working (the tool server behaves the same).
var hrAPIToken = os.Getenv("HR_API_TOKEN")

// writeGuard protects mutating requests. Reads stay open (the demo exposes them
// for smoke checks), but POST/PUT/PATCH/DELETE must:
//
//  1. carry a JSON Content-Type — this alone blocks cross-site form posts, which
//     can only send text/plain, multipart or urlencoded bodies and are not
//     preflighted;
//  2. present the shared secret in X-Agent-Token when HR_API_TOKEN is set, so a
//     write cannot skip the tool server (and therefore the human-in-the-loop
//     confirmation gate) by calling this service directly.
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

		if hrAPIToken != "" {
			got := r.Header.Get("X-Agent-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(hrAPIToken)) != 1 {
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

	// Employees
	mux.HandleFunc("GET /api/dipendenti", a.listEmployees)
	mux.HandleFunc("GET /api/dipendenti/{id}", a.getEmployee)
	mux.HandleFunc("POST /api/dipendenti", a.createEmployee)
	mux.HandleFunc("PUT /api/dipendenti/{id}/competenze", a.updateEmployeeSkills)
	mux.HandleFunc("PUT /api/dipendenti/{id}/disponibilita", a.updateEmployeeAvailability)

	// Tenders (gare)
	mux.HandleFunc("GET /api/gare", a.listTenders)
	mux.HandleFunc("GET /api/gare/{id}", a.getTender)
	mux.HandleFunc("POST /api/gare", a.createTender)
	mux.HandleFunc("PUT /api/gare/{id}", a.updateTender)

	// Courses (corsi) — literal /raccomandazioni wins over /{id} in ServeMux
	mux.HandleFunc("GET /api/corsi", a.listCourses)
	mux.HandleFunc("GET /api/corsi/raccomandazioni", a.courseRecommendations)
	mux.HandleFunc("GET /api/corsi/{id}", a.getCourse)
	mux.HandleFunc("POST /api/corsi/{id}/iscrizioni", a.enrollInCourse)

	// Job positions
	mux.HandleFunc("GET /api/job-positions", a.listJobPositions)
	mux.HandleFunc("GET /api/job-positions/{id}", a.getJobPosition)
	mux.HandleFunc("POST /api/job-positions", a.createJobPosition)
	mux.HandleFunc("GET /api/job-positions/{id}/candidature", a.listCandidatures)
	mux.HandleFunc("POST /api/job-positions/{id}/candidature", a.createCandidature)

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
// (yearly sequence, e.g. TENDER-2026-016, JP-2026-016) or PREFIX-NNNNN
// (e.g. EMP-12346), matching the formats used by the seed data.
type idScheme struct {
	prefix   string
	withYear bool
	width    int
}

var idSchemes = map[string]idScheme{
	"employees":     {"EMP", false, 5},
	"tenders":       {"TENDER", true, 3},
	"job_positions": {"JP", true, 3},
	"candidatures":  {"CAND", true, 3},
	"enrollments":   {"ISCR", true, 3},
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
		"service": "hr-api",
		"version": "1.0.0",
	})
}

// ---- employees --------------------------------------------------------------

// empHasAnySkill reports whether the employee has any of the requested skills,
// optionally constrained to a given proficiency level.
func empHasAnySkill(emp map[string]interface{}, skills []string, livello string) bool {
	comps, _ := emp["competenze"].([]interface{})
	for _, c := range comps {
		cm, ok := c.(map[string]interface{})
		if !ok {
			continue
		}
		nome := getStr(cm, "nome")
		if livello != "" && !strings.EqualFold(getStr(cm, "livello"), livello) {
			continue
		}
		for _, want := range skills {
			if strings.EqualFold(nome, want) {
				return true
			}
		}
	}
	return false
}

func empHasAnyCert(emp map[string]interface{}, certs []string) bool {
	cc, _ := emp["certificazioni"].([]interface{})
	for _, c := range cc {
		cm, ok := c.(map[string]interface{})
		if !ok {
			continue
		}
		nome := getStr(cm, "nome")
		for _, want := range certs {
			if strings.EqualFold(nome, want) || strings.Contains(strings.ToLower(nome), strings.ToLower(want)) {
				return true
			}
		}
	}
	return false
}

func empDisponibile(emp map[string]interface{}) bool {
	if d, ok := emp["disponibilita"].(map[string]interface{}); ok {
		b, _ := d["disponibile"].(bool)
		return b
	}
	return false
}

func (a *API) listEmployees(w http.ResponseWriter, r *http.Request) {
	emps, err := a.store.list("employees")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	skills := splitCSV(q.Get("competenze"))
	certs := splitCSV(q.Get("certificazioni"))
	ruolo := q.Get("ruolo")
	livello := q.Get("livello_competenza")
	anniMin := -1
	if v := q.Get("anni_esperienza_min"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			anniMin = n
		}
	}
	var disp *bool
	if v := q.Get("disponibile"); v != "" {
		b := strings.EqualFold(v, "true")
		disp = &b
	}

	out := make([]map[string]interface{}, 0, len(emps))
	for _, e := range emps {
		if len(skills) > 0 && !empHasAnySkill(e, skills, livello) {
			continue
		}
		if len(certs) > 0 && !empHasAnyCert(e, certs) {
			continue
		}
		if ruolo != "" && !strings.EqualFold(getStr(e, "ruolo"), ruolo) {
			continue
		}
		if anniMin >= 0 && int(getNum(e, "anni_esperienza_lavorativa_totale")) < anniMin {
			continue
		}
		if disp != nil && empDisponibile(e) != *disp {
			continue
		}
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"dipendenti": out, "totale": len(out)})
}

func (a *API) getEmployee(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "employees", r.PathValue("id"))
}

func (a *API) createEmployee(w http.ResponseWriter, r *http.Request) {
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, ok := body["disponibilita"]; !ok {
		body["disponibilita"] = map[string]interface{}{"disponibile": true}
	}
	a.create(w, "employees", body)
}

func (a *API) updateEmployeeSkills(w http.ResponseWriter, r *http.Request) {
	emp, ok := a.mustGet(w, "employees", r.PathValue("id"))
	if !ok {
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if v, ok := body["competenze"]; ok {
		emp["competenze"] = v
	}
	if v, ok := body["certificazioni"]; ok {
		emp["certificazioni"] = v
	}
	a.putAndReturn(w, "employees", emp, http.StatusOK)
}

func (a *API) updateEmployeeAvailability(w http.ResponseWriter, r *http.Request) {
	emp, ok := a.mustGet(w, "employees", r.PathValue("id"))
	if !ok {
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	disp, _ := emp["disponibilita"].(map[string]interface{})
	if disp == nil {
		disp = map[string]interface{}{}
	}
	for _, k := range []string{"disponibile", "data_disponibilita", "progetto_corrente"} {
		if v, ok := body[k]; ok {
			disp[k] = v
		}
	}
	emp["disponibilita"] = disp
	a.putAndReturn(w, "employees", emp, http.StatusOK)
}

// ---- tenders ----------------------------------------------------------------

func (a *API) listTenders(w http.ResponseWriter, r *http.Request) {
	tenders, err := a.store.list("tenders")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	stato := q.Get("stato")
	priorita := q.Get("priorita")
	dataDa := q.Get("data_da")
	dataA := q.Get("data_a")
	var coperto *bool
	if v := q.Get("coperto"); v != "" {
		b := strings.EqualFold(v, "true")
		coperto = &b
	}

	out := make([]map[string]interface{}, 0, len(tenders))
	for _, t := range tenders {
		if stato != "" && !strings.EqualFold(getStr(t, "stato"), stato) {
			continue
		}
		if priorita != "" && !strings.EqualFold(getStr(t, "priorita"), priorita) {
			continue
		}
		if dp := getStr(t, "data_prevista"); dp != "" {
			if dataDa != "" && dp < dataDa {
				continue
			}
			if dataA != "" && dp > dataA {
				continue
			}
		}
		if coperto != nil {
			sc, _ := t["stato_copertura"].(map[string]interface{})
			b, _ := sc["coperto"].(bool)
			if b != *coperto {
				continue
			}
		}
		out = append(out, t)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"tenders": out, "totale": len(out)})
}

func (a *API) getTender(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "tenders", r.PathValue("id"))
}

func (a *API) createTender(w http.ResponseWriter, r *http.Request) {
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, ok := body["stato"]; !ok {
		body["stato"] = "pianificata"
	}
	// A new gara starts with no assigned resources: without stato_copertura
	// it would be invisible to the coverage-based listings and gap analysis.
	if _, ok := body["stato_copertura"]; !ok {
		gap := 0
		if skills, ok := body["required_skills"].([]interface{}); ok {
			gap = len(skills)
		}
		body["stato_copertura"] = map[string]interface{}{"coperto": gap == 0, "gap_totali": gap}
	}
	a.create(w, "tenders", body)
}

func (a *API) updateTender(w http.ResponseWriter, r *http.Request) {
	t, ok := a.mustGet(w, "tenders", r.PathValue("id"))
	if !ok {
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	for k, v := range body {
		if k == "tender_id" {
			continue
		}
		t[k] = v
	}
	a.putAndReturn(w, "tenders", t, http.StatusOK)
}

// ---- courses ----------------------------------------------------------------

func (a *API) listCourses(w http.ResponseWriter, r *http.Request) {
	courses, err := a.store.list("courses")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	comp := q.Get("competenza_mancante")
	livello := q.Get("livello_partenza_richiesto")
	durataMax := -1
	if v := q.Get("durata_max_settimane"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			durataMax = n
		}
	}
	var conCert *bool
	if v := q.Get("certificazione_finale"); v != "" {
		b := strings.EqualFold(v, "true")
		conCert = &b
	}

	out := make([]map[string]interface{}, 0, len(courses))
	for _, c := range courses {
		if comp != "" && !courseMatchesSkill(c, comp) {
			continue
		}
		if livello != "" && !strings.EqualFold(getStr(c, "livello_partenza_richiesto"), livello) {
			continue
		}
		if durataMax >= 0 && int(getNum(c, "durata_settimane")) > durataMax {
			continue
		}
		if conCert != nil {
			cf, _ := c["certificazione_finale"].(map[string]interface{})
			disp, _ := cf["disponibile"].(bool)
			if disp != *conCert {
				continue
			}
		}
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"corsi": out, "totale": len(out)})
}

func courseMatchesSkill(c map[string]interface{}, skill string) bool {
	skill = strings.ToLower(skill)
	for _, f := range []string{"competenza_mancante", "competenza_target", "nome"} {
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
	comp := r.URL.Query().Get("competenza_mancante")
	if comp == "" {
		comp = r.URL.Query().Get("competenza_target")
	}
	courses, err := a.store.list("courses")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	recs := make([]map[string]interface{}, 0)
	for _, c := range courses {
		if comp == "" || courseMatchesSkill(c, comp) {
			recs = append(recs, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"competenza_richiesta": comp,
		"raccomandazioni":      recs,
		"totale":               len(recs),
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
		"id_corso":    courseID,
		"corso":       getStr(course, "nome"),
		"dipendenti":  body["dipendenti"],
		"data_inizio": body["data_inizio"],
		"stato":       "confermata",
		"created_at":  time.Now().Format(time.RFC3339),
	}
	a.create(w, "enrollments", enrollment)
}

// ---- job positions ----------------------------------------------------------

func (a *API) listJobPositions(w http.ResponseWriter, r *http.Request) {
	jobs, err := a.store.list("job_positions")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	stato := q.Get("stato")
	urgenza := q.Get("urgenza")
	out := make([]map[string]interface{}, 0, len(jobs))
	for _, j := range jobs {
		if stato != "" && !strings.EqualFold(getStr(j, "stato"), stato) {
			continue
		}
		if urgenza != "" && !strings.EqualFold(getStr(j, "urgenza"), urgenza) {
			continue
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"job_positions": out, "totale": len(out)})
}

func (a *API) getJobPosition(w http.ResponseWriter, r *http.Request) {
	a.getOne(w, "job_positions", r.PathValue("id"))
}

func (a *API) createJobPosition(w http.ResponseWriter, r *http.Request) {
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if _, ok := body["stato"]; !ok {
		body["stato"] = "aperta"
	}
	if _, ok := body["candidature_ricevute"]; !ok {
		body["candidature_ricevute"] = 0
	}
	if _, ok := body["data_pubblicazione"]; !ok {
		body["data_pubblicazione"] = time.Now().Format("2006-01-02")
	}
	a.create(w, "job_positions", body)
}

func (a *API) listCandidatures(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	cands, err := a.store.list("candidatures")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]map[string]interface{}, 0)
	for _, c := range cands {
		if getStr(c, "id_job_position") == jobID {
			out = append(out, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"candidature": out, "totale": len(out)})
}

func (a *API) createCandidature(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	job, found, err := a.store.get("job_positions", jobID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	} else if !found {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("job position %q not found", jobID))
		return
	}
	var body map[string]interface{}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	body["id_job_position"] = jobID
	if _, ok := body["stato"]; !ok {
		// Same initial state as the seeded candidature.
		body["stato"] = "ricevuta"
	}
	if _, ok := body["data_candidatura"]; !ok {
		body["data_candidatura"] = time.Now().Format("2006-01-02")
	}
	if a.create(w, "candidatures", body) {
		// Keep the position's counter in step with the stored candidature
		// (best effort: the candidature itself is already persisted).
		job["candidature_ricevute"] = getNum(job, "candidature_ricevute") + 1
		if _, err := a.store.put("job_positions", job); err != nil {
			log.Printf("⚠️  could not update candidature_ricevute for %s: %v", jobID, err)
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
