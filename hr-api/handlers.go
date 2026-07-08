package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// API wires the HTTP handlers to the store.
type API struct{ store *Store }

func NewAPI(s *Store) *API { return &API{store: s} }

func (a *API) Routes() *http.ServeMux {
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

func genID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()/1e6)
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
	if getStr(body, "id_dipendente") == "" {
		body["id_dipendente"] = genID("EMP")
	}
	if _, ok := body["disponibilita"]; !ok {
		body["disponibilita"] = map[string]interface{}{"disponibile": true}
	}
	a.putAndReturn(w, "employees", body, http.StatusCreated)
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
	if getStr(body, "tender_id") == "" {
		body["tender_id"] = genID("TENDER")
	}
	if _, ok := body["stato"]; !ok {
		body["stato"] = "pianificata"
	}
	a.putAndReturn(w, "tenders", body, http.StatusCreated)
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
		"iscrizione_id": genID("ISCR"),
		"id_corso":      courseID,
		"corso":         getStr(course, "nome"),
		"dipendenti":    body["dipendenti"],
		"data_inizio":   body["data_inizio"],
		"stato":         "confermata",
		"created_at":    time.Now().Format(time.RFC3339),
	}
	a.putAndReturn(w, "enrollments", enrollment, http.StatusCreated)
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
	if getStr(body, "id_job_position") == "" {
		body["id_job_position"] = genID("JP")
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
	a.putAndReturn(w, "job_positions", body, http.StatusCreated)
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
	if _, found, err := a.store.get("job_positions", jobID); err != nil {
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
	if getStr(body, "id_candidatura") == "" {
		body["id_candidatura"] = genID("CAND")
	}
	body["id_job_position"] = jobID
	if _, ok := body["stato"]; !ok {
		body["stato"] = "da_valutare"
	}
	if _, ok := body["data_candidatura"]; !ok {
		body["data_candidatura"] = time.Now().Format("2006-01-02")
	}
	a.putAndReturn(w, "candidatures", body, http.StatusCreated)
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

func (a *API) putAndReturn(w http.ResponseWriter, table string, obj map[string]interface{}, status int) {
	if _, err := a.store.put(table, obj); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	log.Printf("✅ %s upserted: %s", table, obj[entityIDField[table]])
	writeJSON(w, status, obj)
}
